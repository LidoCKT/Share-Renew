package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/provider/gigafile"
	"github.com/LidoCKT/Share-Renew/internal/provider/transferit"
	"github.com/LidoCKT/Share-Renew/internal/store"
	"golang.org/x/term"
)

var version = "v1.0.0"

func main() {
	os.Exit(run(os.Args[1:]))
}

func buildRegistry() *provider.Registry {
	return provider.NewRegistry(gigafile.New(), transferit.New())
}

func run(rawArgs []string) int {
	if len(rawArgs) > 0 && rawArgs[0] == "account" {
		return runAccount(rawArgs[1:])
	}

	wantHelp := false
	preProxy := ""
	for i := 0; i < len(rawArgs); i++ {
		arg := rawArgs[i]
		switch {
		case arg == "-h" || arg == "--help":
			wantHelp = true
		case arg == "--proxy" && i+1 < len(rawArgs):
			preProxy = rawArgs[i+1]
			i++
		case strings.HasPrefix(arg, "--proxy="):
			preProxy = strings.TrimPrefix(arg, "--proxy=")
		}
	}

	var gfHelpLifetimes []int
	var gfHelpLive bool
	if wantHelp {
		gfHelpLifetimes, gfHelpLive = gigafile.FetchLifetimesForHelp(preProxy)
	}

	fs := flag.NewFlagSet("share-renew", flag.ContinueOnError)
	var (
		key          string
		proxyRaw     string
		timeoutSec   int
		tempDir      string
		noVerify     bool
		noProgress   bool
		keepTemp     bool
		showVer      bool
		lifetime     int
		multiMode    string
		chunkSizeRaw string
		workers      int
		tiTitle      string
		tiMessage    string
		tiNewPass    string
		tiExpire     int
		tiExpireSet  bool
		tiNoZip      bool
		useAccount   bool
		accEmail     string
		accPass      string
		accMFA       string
		saveAccPass  bool
	)

	fs.StringVar(&key, "k", "", "下载密码")
	fs.StringVar(&key, "key", "", "下载密码")
	fs.StringVar(&proxyRaw, "proxy", "", "代理地址")
	fs.IntVar(&timeoutSec, "timeout", httpclient.DefaultTimeout, "连接/响应头超时秒数")
	fs.StringVar(&tempDir, "temp-dir", "", "自定义临时下载目录")
	fs.BoolVar(&noVerify, "no-verify", false, "跳过上传后完整性校验")
	fs.BoolVar(&noProgress, "no-progress", false, "隐藏进度条")
	fs.BoolVar(&keepTemp, "keep-temp", false, "完成后保留临时文件")
	fs.BoolVar(&showVer, "version", false, "显示版本号并退出")

	// GigaFile options
	fs.IntVar(&lifetime, "lifetime", 0, "GigaFile 保存期限天数")
	fs.StringVar(&multiMode, "multi", "", "GigaFile 多文件输出: matomete | separate")
	fs.StringVar(&chunkSizeRaw, "chunk-size", "", "GigaFile 上传分块大小（默认 10MB，如 20MB/50MiB 或 20）")
	fs.IntVar(&workers, "workers", 0, "GigaFile 上传并发数（默认 8，范围 1-16）")

	// Transfer.it options
	fs.StringVar(&tiTitle, "title", "", "Transfer.it 新标题（默认保留原标题）")
	fs.StringVar(&tiMessage, "message", "", "Transfer.it 新留言（默认保留原留言）")
	fs.StringVar(&tiNewPass, "new-password", "", "Transfer.it 新链接密码（不自动继承旧密码）")
	fs.IntVar(&tiExpire, "expire", 90, "Transfer.it 保存天数（访客 7/30/90；账号可 180/365/0=服务端默认）")
	fs.BoolVar(&tiNoZip, "no-zip", false, "Transfer.it 禁用服务端预打包 ZIP 快速下载")
	fs.BoolVar(&useAccount, "account", false, "Transfer.it 使用已登录 MEGA 账号上传")
	fs.StringVar(&accEmail, "account-email", "", "MEGA 账号邮箱")
	fs.StringVar(&accPass, "account-password", "", "MEGA 账号密码")
	fs.StringVar(&accMFA, "account-mfa", "", "MEGA 二步验证（MFA）验证码")
	fs.BoolVar(&saveAccPass, "save-account-password", false, "明文保存 MEGA 密码到 config.json（谨慎）")

	fs.Usage = func() {
		out := os.Stdout
		gfNote := fmt.Sprintf("默认取最大值 %d 天（兜底参考: %s，未能实时获取）",
			httpclient.MaxInt(gfHelpLifetimes), httpclient.FormatInts(gfHelpLifetimes, "/"))
		if gfHelpLive {
			gfNote = fmt.Sprintf("默认取官网最大值 %d 天（当前官网支持: %s）",
				httpclient.MaxInt(gfHelpLifetimes), httpclient.FormatInts(gfHelpLifetimes, "/"))
		}
		fmt.Fprintf(out, "Share-Renew (%s) — gigafile.nu/.jp & transfer.it 统一链接续期工具\n\n", version)
		fmt.Fprintln(out, "用法:")
		fmt.Fprintln(out, "  share-renew <url> [选项]")
		fmt.Fprintln(out, "  share-renew [选项] <url>")
		fmt.Fprintln(out, "  share-renew account login|status|logout [选项]")
		fmt.Fprintln(out, "\n通用选项:")
		fmt.Fprintln(out, "  -k, --key string         下载密码（如原链接设了密码）")
		fmt.Fprintln(out, "  --proxy string           代理地址，支持 socks5h/socks5/socks4a/socks4/http/https（省略协议头默认 socks5h://）")
		fmt.Fprintf(out, "  --timeout int            连接/响应头超时秒数（默认 %d）\n", httpclient.DefaultTimeout)
		fmt.Fprintln(out, "  --temp-dir string        自定义临时下载目录")
		fmt.Fprintln(out, "  --no-verify              跳过上传后校验")
		fmt.Fprintln(out, "  --no-progress            隐藏进度条")
		fmt.Fprintln(out, "  --keep-temp              完成后保留临时下载文件")
		fmt.Fprintln(out, "  --version                显示版本号并退出")
		fmt.Fprintln(out, "  -h, --help               显示帮助信息")
		fmt.Fprintln(out, "\nGigaFile 选项:")
		fmt.Fprintf(out, "  --lifetime int           %s\n", gfNote)
		fmt.Fprintln(out, "  --multi string           多文件输出方式: matomete=打包单链接, separate=各自独立")
		fmt.Fprintln(out, "  --chunk-size string      上传分块大小（默认 10MB，范围 1MiB-512MiB，如 20MB/100MiB 或 20）")
		fmt.Fprintln(out, "  --workers int            上传并发数（默认 8，范围 1-16）")
		fmt.Fprintln(out, "\nTransfer.it 选项:")
		fmt.Fprintln(out, "  --title string           覆盖新链接标题（默认保留原标题）")
		fmt.Fprintln(out, "  --message string         覆盖新链接留言（默认保留原留言）")
		fmt.Fprintln(out, "  --new-password string    设置新链接密码（不自动继承旧密码）")
		fmt.Fprintln(out, "  --expire int             保存天数：访客 7/30/90（默认 90）；账号支持 180/365/0=服务端默认")
		fmt.Fprintln(out, "  --no-zip                 禁用服务端预打包 ZIP Range 快速下载")
		fmt.Fprintln(out, "  --account                使用 MEGA 账号上传（支持更长有效期）")
		fmt.Fprintln(out, "  --account-email string   MEGA 账号邮箱（隐含 --account）")
		fmt.Fprintln(out, "  --account-password str   MEGA 账号密码（隐含 --account）")
		fmt.Fprintln(out, "  --account-mfa string     MEGA 二步验证验证码（隐含 --account）")
		fmt.Fprintln(out, "  --save-account-password  保存 MEGA 明文密码到 config.json（谨慎使用）")
		fmt.Fprintln(out, "\n示例:")
		fmt.Fprintln(out, "  share-renew https://43.gigafile.nu/0728-610a4859b0c79df2ea7a0de11b1c9471")
		fmt.Fprintln(out, "  share-renew https://transfer.it/t/AbCdEfGhIjKl --expire 90 --new-password secret")
		fmt.Fprintln(out, "  share-renew account login --email me@example.com")
	}

	valueFlags := map[string]bool{
		"-k": true, "--key": true, "--proxy": true, "--timeout": true,
		"--temp-dir": true, "--lifetime": true, "--multi": true,
		"--chunk-size": true, "--workers": true,
		"--title": true, "--message": true, "--new-password": true,
		"--expire": true, "--account-email": true, "--account-password": true,
		"--account-mfa": true,
	}
	reordered := reorderArgs(rawArgs, valueFlags)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "expire" {
			tiExpireSet = true
		}
	})

	if showVer {
		fmt.Printf("Share-Renew %s\n", version)
		return 0
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "ERROR: 请提供唯一的 gigafile 或 transfer.it 下载链接（使用 --help 查看用法）")
		return 1
	}

	targetURL := strings.TrimSpace(fs.Arg(0))
	reg := buildRegistry()
	p := reg.Detect(targetURL)
	if p == nil {
		fmt.Fprintf(os.Stderr, "ERROR: 不支持的链接: %s（目前支持 gigafile.nu/.jp 和 transfer.it/t/...）\n", targetURL)
		return 1
	}
	if timeoutSec <= 0 {
		fmt.Fprintln(os.Stderr, "ERROR: --timeout 必须是正整数（大于 0）")
		return 1
	}
	const (
		minChunkSize int64 = 1 * 1024 * 1024
		maxChunkSize int64 = 512 * 1024 * 1024
	)
	var chunkSizeBytes int64
	if strings.TrimSpace(chunkSizeRaw) != "" {
		sz, err := httpclient.ParseSizeBytes(chunkSizeRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: 无效的 --chunk-size %q: %v\n", chunkSizeRaw, err)
			return 1
		}
		if sz < minChunkSize || sz > maxChunkSize {
			fmt.Fprintf(os.Stderr, "ERROR: --chunk-size 必须在 1 MiB 到 512 MiB 之间（当前: %s）\n", httpclient.BytesToSizeStr(sz))
			return 1
		}
		chunkSizeBytes = sz
	}
	if workers < 0 || workers > 16 {
		fmt.Fprintf(os.Stderr, "ERROR: --workers 必须在 0 到 16 之间（当前: %d；0 表示默认 8）\n", workers)
		return 1
	}
	proxyURL, err := httpclient.NormalizeProxyURL(proxyRaw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		return 1
	}
	client, err := httpclient.NewHTTPClient(proxyURL, time.Duration(timeoutSec)*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: 初始化网络客户端失败: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Printf("Share-Renew (%s) — 识别平台: %s\n", version, p.Name())
	fmt.Println(strings.Repeat("=", 60))
	fmt.Printf("原链接: %s\n", targetURL)
	if proxyURL != "" {
		fmt.Printf("代理: %s\n", proxyURL)
	}

	settings := store.LoadSettings()
	uploadOpts := provider.UploadOptions{
		NewPassword: tiNewPass,
		ChunkSize:   chunkSizeBytes,
		Workers:     workers,
	}

	if p.Name() == gigafile.PlatformName {
		if multiMode != "" && multiMode != "matomete" && multiMode != "separate" {
			fmt.Fprintf(os.Stderr, "ERROR: 不支持的 --multi 参数 %q（仅支持 matomete 或 separate）\n", multiMode)
			return 1
		}
		fmt.Println("\n=== 获取官网配置 ===")
		cfg := p.FetchConfig(ctx, client)
		srcNote := "实时获取"
		if !cfg.LifetimesLive {
			srcNote = "兜底参考，未能实时解析"
		}
		fmt.Printf("官网支持有效期: %s 天 (%s)\n", httpclient.FormatInts(cfg.Lifetimes, "/"), srcNote)
		if cfg.Server != "" {
			fmt.Printf("上传服务器: %s\n", cfg.Server)
		}
		chosen := httpclient.MaxInt(cfg.Lifetimes)
		if lifetime != 0 {
			if !httpclient.ContainsInt(cfg.Lifetimes, lifetime) {
				fmt.Fprintf(os.Stderr, "ERROR: 不支持的有效期 %d 天。当前官网支持: %s\n",
					lifetime, httpclient.FormatInts(cfg.Lifetimes, ", "))
				return 1
			}
			chosen = lifetime
		}
		uploadOpts.Server = cfg.Server
		uploadOpts.Lifetime = chosen
		fmt.Printf("本次有效期: %d 天\n", chosen)
	} else {
		// transfer.it account setup if requested
		if accEmail != "" || accPass != "" || accMFA != "" || saveAccPass {
			useAccount = true
		}
		if useAccount {
			sid, mk, email, err := ensureMegaSession(ctx, client, settings, accEmail, accPass, accMFA, saveAccPass)
			if err != nil {
				fmt.Fprintf(os.Stderr, "ERROR: MEGA 账号登录失败: %v\n", err)
				return 1
			}
			uploadOpts.UseAccount = true
			uploadOpts.MegaEmail = email
			uploadOpts.MegaSession = sid
			uploadOpts.MegaMaster = mk
			fmt.Printf("上传身份: MEGA 账号 (%s)\n", email)
		} else {
			fmt.Println("上传身份: 匿名访客")
		}
		allowed := transferit.GuestLifetimes
		if useAccount {
			allowed = transferit.AccountLifetimes
		}
		chosen := 90
		if tiExpireSet {
			if !httpclient.ContainsInt(allowed, tiExpire) {
				fmt.Fprintf(os.Stderr, "ERROR: 不支持的 --expire %d 天。当前身份支持: %s\n",
					tiExpire, httpclient.FormatInts(allowed, ", "))
				return 1
			}
			chosen = tiExpire
		}
		uploadOpts.Lifetime = chosen
		if chosen == 0 {
			fmt.Println("本次有效期: 服务端默认 / 不限制")
		} else {
			fmt.Printf("本次有效期: %d 天\n", chosen)
		}
	}

	fmt.Println("\n=== 解析原链接 ===")
	src, err := p.Peek(ctx, client, targetURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		return 1
	}

	if p.Name() == transferit.PlatformName {
		if src.Title != "" {
			fmt.Printf("原标题: %s\n", src.Title)
		}
		if src.Message != "" {
			fmt.Printf("原留言: %s\n", src.Message)
		}
		if src.HasPassword && strings.TrimSpace(key) == "" {
			pw, err := promptSecret("原链接已设密码，请输入下载密码: ")
			if err != nil {
				fmt.Fprintf(os.Stderr, "ERROR: 读取密码失败: %v\n", err)
				return 1
			}
			key = pw
		}
		if tiTitle != "" {
			uploadOpts.Title = tiTitle
		} else {
			uploadOpts.Title = src.Title
		}
		if tiMessage != "" {
			uploadOpts.Message = tiMessage
		} else {
			uploadOpts.Message = src.Message
		}
	}

	src, err = p.ListFiles(ctx, client, src, key, func(msg string) { fmt.Println(msg) })
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		return 1
	}
	fmt.Printf("找到 %d 个文件", len(src.Files))
	if len(src.Folders) > 0 {
		fmt.Printf("，%d 个文件夹", len(src.Folders))
	}
	fmt.Println(":")
	for i, f := range src.Files {
		if i >= 20 {
			fmt.Printf("  ... 其余 %d 个文件已省略\n", len(src.Files)-i)
			break
		}
		fmt.Printf("  %d. %s  (%s)\n", i+1, f.RelPath, f.SizeStr)
	}

	if p.Name() == gigafile.PlatformName {
		mode := "matomete"
		if len(src.Files) > 1 {
			if multiMode != "" {
				mode = multiMode
			} else {
				mode = promptMultiMode()
			}
			if mode == "matomete" {
				fmt.Println("输出方式: 打包成单链接")
			} else {
				fmt.Println("输出方式: 各自独立链接")
			}
		}
		uploadOpts.MultiMode = mode
	}

	prog := &engine.TerminalProgress{Enabled: !noProgress}
	outcome, _, err := engine.Run(ctx, engine.Options{
		Client:        client,
		SrcProvider:   p,
		DstProvider:   p,
		Source:        src,
		Password:      key,
		UseZipFast:    !tiNoZip,
		UploadOptions: uploadOpts,
		Verify:        !noVerify,
		KeepTemp:      keepTemp,
		TempBase:      strings.TrimSpace(tempDir),
		SaveHistory:   false,
		Log: func(msg string) {
			prog.Finish()
			fmt.Println(msg)
		},
		OnProgress: prog.Update,
	})
	prog.Finish()

	if err != nil {
		fmt.Fprintf(os.Stderr, "\nERROR: 续期失败: %v\n", err)
		return 1
	}

	fmt.Println("\n" + strings.Repeat("=", 60))
	if outcome.Lifetime == 0 {
		fmt.Println("续期完成!（有效期: 服务端默认）")
	} else {
		fmt.Printf("续期完成!（有效期 %d 天）\n", outcome.Lifetime)
	}
	fmt.Println(strings.Repeat("=", 60))
	fmt.Printf("原链接: %s\n\n", targetURL)
	for i, r := range outcome.Items {
		sizePart := ""
		if r.Size != "" {
			sizePart = fmt.Sprintf("  (%s)", r.Size)
		}
		fmt.Printf("结果 %d: %s%s\n", i+1, r.Name, sizePart)
		fmt.Printf("  新链接: %s\n", r.URL)
		if r.DelKey != "" {
			fmt.Printf("  删除码: %s\n", r.DelKey)
		}
		fmt.Println()
	}
	return 0
}

func runAccount(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: share-renew account login|status|logout")
		return 1
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "status":
		s := store.LoadSettings()
		if s.MegaSession == "" || s.MegaEmail == "" {
			fmt.Println("当前未登录 MEGA 账号（默认使用匿名访客会话）。")
			return 0
		}
		fmt.Printf("已登录 MEGA 账号: %s\n", s.MegaEmail)
		fmt.Printf("已保存密码: %v\n", s.MegaSavePassword && s.MegaPassword != "")
		return 0
	case "logout":
		s := store.LoadSettings()
		s.MegaEmail = ""
		s.MegaSession = ""
		s.MegaMasterKey = ""
		s.MegaPassword = ""
		s.MegaSavePassword = false
		if err := store.SaveSettings(s); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: 清除登录信息失败: %v\n", err)
			return 1
		}
		fmt.Println("已退出 MEGA 账号并清除本地会话与已保存密码。")
		return 0
	case "login":
		fs := flag.NewFlagSet("account login", flag.ContinueOnError)
		var email, password, mfa, proxyRaw string
		var savePass bool
		fs.StringVar(&email, "email", "", "MEGA 账号邮箱")
		fs.StringVar(&password, "password", "", "MEGA 账号密码")
		fs.StringVar(&mfa, "mfa", "", "二步验证（MFA）验证码")
		fs.StringVar(&proxyRaw, "proxy", "", "代理地址")
		fs.BoolVar(&savePass, "save-password", false, "明文保存密码到 config.json（谨慎）")
		if err := fs.Parse(rest); err != nil {
			return 1
		}
		proxyURL, err := httpclient.NormalizeProxyURL(proxyRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		client, err := httpclient.NewHTTPClient(proxyURL, httpclient.DefaultTimeout*time.Second)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		if email == "" {
			fmt.Print("MEGA 邮箱: ")
			reader := bufio.NewReader(os.Stdin)
			email, _ = reader.ReadString('\n')
			email = strings.TrimSpace(email)
		}
		if password == "" {
			password, err = promptSecret("MEGA 密码: ")
			if err != nil {
				fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
				return 1
			}
		}
		ctx := context.Background()
		sid, mk, err := transferit.LoginAccount(ctx, client, email, password, mfa)
		if errors.Is(err, transferit.ErrMFARequired) && mfa == "" {
			fmt.Print("请输入二步验证（MFA）验证码: ")
			reader := bufio.NewReader(os.Stdin)
			mfa, _ = reader.ReadString('\n')
			sid, mk, err = transferit.LoginAccount(ctx, client, email, password, strings.TrimSpace(mfa))
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: 登录失败: %v\n", err)
			return 1
		}
		s := store.LoadSettings()
		s.MegaEmail = email
		s.MegaSession = sid
		s.MegaMasterKey = base64.RawURLEncoding.EncodeToString(mk)
		s.MegaSavePassword = savePass
		if savePass {
			s.MegaPassword = password
			fmt.Fprintln(os.Stderr, "警告: 密码将以明文保存至本机 config.json（权限 0600），请妥善保管。")
		} else {
			s.MegaPassword = ""
		}
		if err := store.SaveSettings(s); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: 保存会话失败: %v\n", err)
			return 1
		}
		fmt.Printf("登录成功: %s（会话已保存）\n", email)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "ERROR: 未知子命令 account %s\n", sub)
		return 1
	}
}

func ensureMegaSession(ctx context.Context, client *http.Client, s store.Settings, email, pass, mfa string, savePass bool) (string, []byte, string, error) {
	if email == "" && pass == "" && mfa == "" && s.MegaSession != "" && s.MegaEmail != "" {
		mk, _ := base64.RawURLEncoding.DecodeString(s.MegaMasterKey)
		return s.MegaSession, mk, s.MegaEmail, nil
	}
	if email == "" {
		email = s.MegaEmail
	}
	if pass == "" && s.MegaSavePassword {
		pass = s.MegaPassword
	}
	if email == "" {
		fmt.Print("MEGA 邮箱: ")
		reader := bufio.NewReader(os.Stdin)
		email, _ = reader.ReadString('\n')
		email = strings.TrimSpace(email)
	}
	if pass == "" {
		var err error
		pass, err = promptSecret("MEGA 密码: ")
		if err != nil {
			return "", nil, "", err
		}
	}
	sid, mk, err := transferit.LoginAccount(ctx, client, email, pass, mfa)
	if errors.Is(err, transferit.ErrMFARequired) && mfa == "" {
		fmt.Print("请输入二步验证（MFA）验证码: ")
		reader := bufio.NewReader(os.Stdin)
		mfa, _ = reader.ReadString('\n')
		sid, mk, err = transferit.LoginAccount(ctx, client, email, pass, strings.TrimSpace(mfa))
	}
	if err != nil {
		return "", nil, "", err
	}
	s.MegaEmail = email
	s.MegaSession = sid
	s.MegaMasterKey = base64.RawURLEncoding.EncodeToString(mk)
	if savePass {
		s.MegaSavePassword = true
		s.MegaPassword = pass
		fmt.Fprintln(os.Stderr, "警告: 密码将以明文保存至本机 config.json（权限 0600）。")
	}
	_ = store.SaveSettings(s)
	return sid, mk, email, nil
}

func promptSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func promptMultiMode() string {
	fmt.Println("\n原链接包含多个文件，续期后如何处理?")
	fmt.Println("  1) 打包成一个まとめ单链接（保持原样）")
	fmt.Println("  2) 各文件分别创建一个单文件链接")
	fmt.Print("输入序号 [1]: ")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return "matomete"
	}
	if strings.TrimSpace(line) == "2" {
		return "separate"
	}
	return "matomete"
}

func reorderArgs(args []string, valueFlags map[string]bool) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flags = append(flags, arg)
			if valueFlags[arg] && !strings.Contains(arg, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			positional = append(positional, arg)
		}
	}
	return append(flags, positional...)
}
