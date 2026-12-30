package main

import (
	"bufio"
	"context"
	"errors"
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

func buildRegistry() *provider.Registry {
	return provider.NewRegistry(gigafile.New(), transferit.New())
}

func buildCLIUploadOptions(cfg *cliConfig) provider.UploadOptions {
	return engine.NewUploadOptions(engine.UploadTaskParams{
		NewPassword: cfg.tiNewPass,
		ChunkSize:   cfg.chunkSizeBytes,
		Workers:     cfg.workers,
	})
}

func applyCLIGigafileConfig(cfg *cliConfig, opts *provider.UploadOptions, siteCfg provider.PlatformConfig) (int, error) {
	chosen, err := engine.ApplyGigafileConfig(opts, siteCfg, cfg.lifetime, cfg.lifetime != 0, true)
	if err != nil {
		return 0, fmt.Errorf("不支持的有效期 %d 天。当前官网支持: %s",
			cfg.lifetime, httpclient.FormatInts(siteCfg.Lifetimes, ", "))
	}
	return chosen, nil
}

func applyCLITransferitLifetime(cfg *cliConfig, useAccount bool, opts *provider.UploadOptions) (int, error) {
	allowed := transferit.GuestLifetimes
	if useAccount {
		allowed = transferit.AccountLifetimes
	}
	chosen, err := engine.ResolveLifetime(allowed, cfg.tiExpire, cfg.tiExpireSet, engine.DefaultTransferitLifetime, true)
	if err != nil {
		return 0, fmt.Errorf("不支持的 --expire %d 天。当前身份支持: %s",
			cfg.tiExpire, httpclient.FormatInts(allowed, ", "))
	}
	opts.Lifetime = chosen
	return chosen, nil
}

func run(rawArgs []string) int {
	if len(rawArgs) > 0 && rawArgs[0] == "account" {
		return runAccount(rawArgs[1:])
	}

	wantJSON := hasJSONFlag(rawArgs)
	fail := func(platform, targetURL string, err error) int {
		if wantJSON {
			if encErr := printErrorJSON(os.Stdout, platform, targetURL, err); encErr != nil {
				fmt.Fprintf(os.Stderr, "ERROR: 写入 JSON 失败: %v（原始错误: %v）\n", encErr, err)
			}
			return 1
		}
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		return 1
	}

	wantHelp, preProxy := preScanHelpAndProxy(rawArgs)
	var gfHelpLifetimes []int
	var gfHelpLive bool
	if wantHelp {
		gfHelpLifetimes, gfHelpLive = gigafile.FetchLifetimesForHelp(preProxy)
	}

	cfg, shownHelp, printed, err := parseFlags(rawArgs, os.Stdout, os.Stderr, gfHelpLifetimes, gfHelpLive)
	if shownHelp {
		return 0
	}
	if err != nil {
		if wantJSON {
			return fail("", "", err)
		}
		if !printed {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		}
		return 1
	}
	wantJSON = cfg.jsonOut
	if cfg.showVer {
		if cfg.jsonOut {
			if err := printVersionJSON(os.Stdout, version); err != nil {
				fmt.Fprintf(os.Stderr, "ERROR: 写入 JSON 失败: %v\n", err)
				return 1
			}
			return 0
		}
		fmt.Printf("Share-Renew %s\n", version)
		return 0
	}

	logOut := os.Stdout
	if cfg.jsonOut {
		logOut = os.Stderr
	}

	reg := buildRegistry()
	p := reg.Detect(cfg.targetURL)
	if p == nil {
		return fail("", cfg.targetURL, fmt.Errorf("不支持的链接: %s（目前支持 gigafile.nu/.jp 和 transfer.it/t/...）", cfg.targetURL))
	}
	if err := validateNumericFlags(cfg); err != nil {
		return fail(p.Name(), cfg.targetURL, err)
	}
	proxyURL, err := httpclient.NormalizeProxyURL(cfg.proxyRaw)
	if err != nil {
		return fail(p.Name(), cfg.targetURL, err)
	}
	client, err := httpclient.NewHTTPClient(proxyURL, time.Duration(cfg.timeoutSec)*time.Second)
	if err != nil {
		return fail(p.Name(), cfg.targetURL, fmt.Errorf("初始化网络客户端失败: %w", err))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(logOut, "Share-Renew (%s) — 识别平台: %s\n", version, p.Name())
	fmt.Fprintln(logOut, strings.Repeat("=", 60))
	fmt.Fprintf(logOut, "原链接: %s\n", cfg.targetURL)
	if proxyURL != "" {
		fmt.Fprintf(logOut, "代理: %s\n", proxyURL)
	}

	settings := store.LoadSettings()
	uploadOpts := buildCLIUploadOptions(cfg)

	if p.Name() == gigafile.PlatformName {
		if err := engine.ValidateMultiMode(cfg.multiMode); err != nil {
			return fail(p.Name(), cfg.targetURL, err)
		}
		fmt.Fprintln(logOut, "\n=== 获取官网配置 ===")
		siteCfg := p.FetchConfig(ctx, client)
		srcNote := "实时获取"
		if !siteCfg.LifetimesLive {
			srcNote = "兜底参考，未能实时解析"
		}
		fmt.Fprintf(logOut, "官网支持有效期: %s 天 (%s)\n", httpclient.FormatInts(siteCfg.Lifetimes, "/"), srcNote)
		if siteCfg.Server != "" {
			fmt.Fprintf(logOut, "上传服务器: %s\n", siteCfg.Server)
		}
		chosen, err := applyCLIGigafileConfig(cfg, &uploadOpts, siteCfg)
		if err != nil {
			return fail(p.Name(), cfg.targetURL, err)
		}
		fmt.Fprintf(logOut, "本次有效期: %d 天\n", chosen)
	} else {
		useAccount := cfg.useAccount || cfg.accEmail != "" || cfg.accPass != "" || cfg.accMFA != "" || cfg.saveAccPass
		if useAccount {
			sid, mk, email, err := ensureMegaSession(ctx, client, settings, cfg.accEmail, cfg.accPass, cfg.accMFA, cfg.saveAccPass, cfg.jsonOut)
			if err != nil {
				return fail(p.Name(), cfg.targetURL, fmt.Errorf("MEGA 账号登录失败: %w", err))
			}
			uploadOpts.UseAccount = true
			uploadOpts.MegaEmail = email
			uploadOpts.MegaSession = sid
			uploadOpts.MegaMaster = mk
			fmt.Fprintf(logOut, "上传身份: MEGA 账号 (%s)\n", email)
		} else {
			fmt.Fprintln(logOut, "上传身份: 匿名访客")
		}
		chosen, err := applyCLITransferitLifetime(cfg, useAccount, &uploadOpts)
		if err != nil {
			return fail(p.Name(), cfg.targetURL, err)
		}
		if chosen == 0 {
			fmt.Fprintln(logOut, "本次有效期: 服务端默认 / 不限制")
		} else {
			fmt.Fprintf(logOut, "本次有效期: %d 天\n", chosen)
		}
	}

	fmt.Fprintln(logOut, "\n=== 解析原链接 ===")
	src, err := p.Peek(ctx, client, cfg.targetURL)
	if err != nil {
		return fail(p.Name(), cfg.targetURL, err)
	}

	key := cfg.key
	if p.Name() == transferit.PlatformName {
		if src.Title != "" {
			fmt.Fprintf(logOut, "原标题: %s\n", src.Title)
		}
		if src.Message != "" {
			fmt.Fprintf(logOut, "原留言: %s\n", src.Message)
		}
		if src.HasPassword && strings.TrimSpace(key) == "" {
			if cfg.jsonOut {
				return fail(p.Name(), cfg.targetURL, errors.New("原链接已设密码，--json 模式下请通过 -k/--key 提供下载密码"))
			}
			pw, err := promptSecret("原链接已设密码，请输入下载密码: ")
			if err != nil {
				return fail(p.Name(), cfg.targetURL, fmt.Errorf("读取密码失败: %w", err))
			}
			key = pw
		}
		engine.MergeTransferMetadata(&uploadOpts, src, cfg.tiTitle, cfg.tiMessage)
	}

	src, err = p.ListFiles(ctx, client, src, key, func(msg string) { fmt.Fprintln(logOut, msg) })
	if err != nil {
		return fail(p.Name(), cfg.targetURL, err)
	}
	fmt.Fprintf(logOut, "找到 %d 个文件", len(src.Files))
	if len(src.Folders) > 0 {
		fmt.Fprintf(logOut, "，%d 个文件夹", len(src.Folders))
	}
	fmt.Fprintln(logOut, ":")
	for i, f := range src.Files {
		if i >= 20 {
			fmt.Fprintf(logOut, "  ... 其余 %d 个文件已省略\n", len(src.Files)-i)
			break
		}
		fmt.Fprintf(logOut, "  %d. %s  (%s)\n", i+1, f.RelPath, f.SizeStr)
	}

	if p.Name() == gigafile.PlatformName {
		requestedMode := cfg.multiMode
		if len(src.Files) > 1 && requestedMode == "" && !cfg.jsonOut {
			requestedMode = promptMultiMode()
		}
		mode := engine.ResolveMultiMode(len(src.Files), requestedMode)
		if len(src.Files) > 1 {
			if mode == engine.MultiModeMatomete {
				fmt.Fprintln(logOut, "输出方式: 打包成单链接")
			} else {
				fmt.Fprintln(logOut, "输出方式: 各自独立链接")
			}
		}
		uploadOpts.MultiMode = mode
	}

	prog := &TerminalProgress{Enabled: !cfg.noProgress && !cfg.jsonOut}
	runOpts := engine.NewRunOptions(engine.RunParams{
		Client:        client,
		SrcProvider:   p,
		DstProvider:   p,
		Source:        src,
		Password:      key,
		UseZipFast:    !cfg.tiNoZip,
		UploadOptions: uploadOpts,
		Verify:        !cfg.noVerify,
		KeepTemp:      cfg.keepTemp,
		TempDir:       cfg.tempDir,
		SaveHistory:   false,
		Log: func(msg string) {
			prog.Finish()
			fmt.Fprintln(logOut, msg)
		},
		OnProgress: prog.Update,
	})
	outcome, _, err := engine.Run(ctx, runOpts)
	prog.Finish()

	if err != nil {
		if cfg.jsonOut {
			return fail(p.Name(), cfg.targetURL, fmt.Errorf("续期失败: %w", err))
		}
		fmt.Fprintf(os.Stderr, "\nERROR: 续期失败: %v\n", err)
		return 1
	}

	if cfg.jsonOut {
		if err := printOutcomeJSON(os.Stdout, cfg.targetURL, outcome); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: 写入 JSON 失败: %v\n", err)
			return 1
		}
		return 0
	}

	printOutcome(cfg.targetURL, outcome)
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
		s := engine.ClearMegaSession(store.LoadSettings())
		if err := store.SaveSettings(s); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: 清除登录信息失败: %v\n", err)
			return 1
		}
		fmt.Println("已退出 MEGA 账号并清除本地会话与已保存密码。")
		return 0
	case "login":
		loginCfg, err := parseAccountLoginFlags(rest, os.Stderr)
		if err != nil {
			return 1
		}
		proxyURL, err := httpclient.NormalizeProxyURL(loginCfg.proxyRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		client, err := httpclient.NewHTTPClient(proxyURL, httpclient.DefaultTimeout*time.Second)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		email, password, mfa := loginCfg.email, loginCfg.password, loginCfg.mfa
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
		s := engine.ApplyMegaSession(store.LoadSettings(), email, sid, mk, loginCfg.savePass, password)
		if loginCfg.savePass {
			fmt.Fprintln(os.Stderr, "警告: 密码将以明文保存至本机 config.json（权限 0600），请妥善保管。")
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

func ensureMegaSession(ctx context.Context, client *http.Client, s store.Settings, email, pass, mfa string, savePass, nonInteractive bool) (string, []byte, string, error) {
	if email == "" && pass == "" && mfa == "" && s.MegaSession != "" && s.MegaEmail != "" {
		return s.MegaSession, engine.DecodeMegaMasterKey(s), s.MegaEmail, nil
	}
	if email == "" {
		email = s.MegaEmail
	}
	if pass == "" && s.MegaSavePassword {
		pass = s.MegaPassword
	}
	if email == "" {
		if nonInteractive {
			return "", nil, "", errors.New("缺少 MEGA 邮箱，--json 模式下请通过 --account-email 提供或先运行 share-renew account login")
		}
		fmt.Print("MEGA 邮箱: ")
		reader := bufio.NewReader(os.Stdin)
		email, _ = reader.ReadString('\n')
		email = strings.TrimSpace(email)
	}
	if pass == "" {
		if nonInteractive {
			return "", nil, "", errors.New("缺少 MEGA 密码，--json 模式下请通过 --account-password 提供或先运行 share-renew account login")
		}
		var err error
		pass, err = promptSecret("MEGA 密码: ")
		if err != nil {
			return "", nil, "", err
		}
	}
	sid, mk, err := transferit.LoginAccount(ctx, client, email, pass, mfa)
	if errors.Is(err, transferit.ErrMFARequired) && mfa == "" {
		if nonInteractive {
			return "", nil, "", errors.New("MEGA 账号需要二步验证，--json 模式下请通过 --account-mfa 提供验证码或先运行 share-renew account login")
		}
		fmt.Print("请输入二步验证（MFA）验证码: ")
		reader := bufio.NewReader(os.Stdin)
		mfa, _ = reader.ReadString('\n')
		sid, mk, err = transferit.LoginAccount(ctx, client, email, pass, strings.TrimSpace(mfa))
	}
	if err != nil {
		return "", nil, "", err
	}
	if savePass {
		s = engine.ApplyMegaSession(s, email, sid, mk, true, pass)
		fmt.Fprintln(os.Stderr, "警告: 密码将以明文保存至本机 config.json（权限 0600）。")
	} else {
		s = engine.ApplyMegaSession(s, email, sid, mk, s.MegaSavePassword, s.MegaPassword)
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
		return engine.MultiModeMatomete
	}
	if strings.TrimSpace(line) == "2" {
		return engine.MultiModeSeparate
	}
	return engine.MultiModeMatomete
}
