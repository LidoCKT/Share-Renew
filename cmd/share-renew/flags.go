package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
)

type cliConfig struct {
	targetURL      string
	key            string
	proxyRaw       string
	timeoutSec     int
	tempDir        string
	noVerify       bool
	noProgress     bool
	jsonOut        bool
	keepTemp       bool
	showVer        bool
	lifetime       int
	multiMode      string
	chunkSizeRaw   string
	chunkSizeBytes int64
	workers        int
	tiTitle        string
	tiMessage      string
	tiNewPass      string
	tiExpire       int
	tiExpireSet    bool
	tiNoZip        bool
	useAccount     bool
	accEmail       string
	accPass        string
	accMFA         string
	saveAccPass    bool
}

type accountLoginConfig struct {
	email    string
	password string
	mfa      string
	proxyRaw string
	savePass bool
}

var cliValueFlags = map[string]bool{
	"-k": true, "--key": true, "--proxy": true, "--timeout": true,
	"--temp-dir": true, "--lifetime": true, "--multi": true,
	"--chunk-size": true, "--workers": true,
	"--title": true, "--message": true, "--new-password": true,
	"--expire": true, "--account-email": true, "--account-password": true,
	"--account-mfa": true,
}

func preScanHelpAndProxy(rawArgs []string) (wantHelp bool, preProxy string) {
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
	return wantHelp, preProxy
}

func hasJSONFlag(rawArgs []string) bool {
	want := false
	for i := 0; i < len(rawArgs); i++ {
		arg := rawArgs[i]
		if arg == "--" {
			break
		}
		if cliValueFlags[arg] && !strings.Contains(arg, "=") {
			i++
			continue
		}
		switch arg {
		case "--json", "--json=true", "-json", "-json=true":
			want = true
		case "--json=false", "-json=false":
			want = false
		}
	}
	return want
}

func newFlagSet(cfg *cliConfig, out, errOut io.Writer, gfHelpLifetimes []int, gfHelpLive bool) *flag.FlagSet {
	fs := flag.NewFlagSet("share-renew", flag.ContinueOnError)
	if errOut != nil {
		fs.SetOutput(errOut)
	}

	fs.StringVar(&cfg.key, "k", "", "下载密码")
	fs.StringVar(&cfg.key, "key", "", "下载密码")
	fs.StringVar(&cfg.proxyRaw, "proxy", "", "代理地址")
	fs.IntVar(&cfg.timeoutSec, "timeout", httpclient.DefaultTimeout, "连接/响应头超时秒数")
	fs.StringVar(&cfg.tempDir, "temp-dir", "", "自定义临时下载目录")
	fs.BoolVar(&cfg.noVerify, "no-verify", false, "跳过上传后完整性校验")
	fs.BoolVar(&cfg.noProgress, "no-progress", false, "隐藏进度条")
	fs.BoolVar(&cfg.jsonOut, "json", false, "以 JSON 格式输出结果到 stdout（过程日志输出到 stderr）")
	fs.BoolVar(&cfg.keepTemp, "keep-temp", false, "完成后保留临时文件")
	fs.BoolVar(&cfg.showVer, "version", false, "显示版本号并退出")

	// GigaFile options
	fs.IntVar(&cfg.lifetime, "lifetime", 0, "GigaFile 保存期限天数")
	fs.StringVar(&cfg.multiMode, "multi", "", "GigaFile 多文件输出: matomete | separate")
	fs.StringVar(&cfg.chunkSizeRaw, "chunk-size", "", "GigaFile 上传分块大小（默认 10MB，如 20MB/50MiB 或 20）")
	fs.IntVar(&cfg.workers, "workers", 0, "GigaFile 上传并发数（默认 8，范围 1-16）")

	// Transfer.it options
	fs.StringVar(&cfg.tiTitle, "title", "", "Transfer.it 新标题（默认保留原标题）")
	fs.StringVar(&cfg.tiMessage, "message", "", "Transfer.it 新留言（默认保留原留言）")
	fs.StringVar(&cfg.tiNewPass, "new-password", "", "Transfer.it 新链接密码（不自动继承旧密码）")
	fs.IntVar(&cfg.tiExpire, "expire", engine.DefaultTransferitLifetime, "Transfer.it 保存天数（访客 7/30/90；账号可 180/365/0=服务端默认）")
	fs.BoolVar(&cfg.tiNoZip, "no-zip", false, "Transfer.it 禁用服务端预打包 ZIP 快速下载")
	fs.BoolVar(&cfg.useAccount, "account", false, "Transfer.it 使用已登录 MEGA 账号上传")
	fs.StringVar(&cfg.accEmail, "account-email", "", "MEGA 账号邮箱")
	fs.StringVar(&cfg.accPass, "account-password", "", "MEGA 账号密码")
	fs.StringVar(&cfg.accMFA, "account-mfa", "", "MEGA 二步验证（MFA）验证码")
	fs.BoolVar(&cfg.saveAccPass, "save-account-password", false, "明文保存 MEGA 密码到 config.json（谨慎）")

	fs.Usage = func() {
		writeUsage(out, gfHelpLifetimes, gfHelpLive)
	}
	return fs
}

func writeUsage(out io.Writer, gfHelpLifetimes []int, gfHelpLive bool) {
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
	fmt.Fprintln(out, "  --proxy string           代理地址，支持 socks5h/socks5/http/https（省略协议头默认 socks5h://）")
	fmt.Fprintf(out, "  --timeout int            连接/响应头超时秒数（默认 %d）\n", httpclient.DefaultTimeout)
	fmt.Fprintln(out, "  --temp-dir string        自定义临时下载目录")
	fmt.Fprintln(out, "  --no-verify              跳过上传后校验")
	fmt.Fprintln(out, "  --no-progress            隐藏进度条")
	fmt.Fprintln(out, "  --json                   以 JSON 格式输出结果到 stdout（适合脚本调用）")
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

// parseFlags parses CLI flags (without printing errors for flag.ErrHelp) and extracts
// the positional target URL unless --version or --help was requested.
// When parseErr is printed by FlagSet already, alreadyPrinted is true.
func parseFlags(rawArgs []string, out, errOut io.Writer, gfHelpLifetimes []int, gfHelpLive bool) (cfg *cliConfig, shownHelp bool, alreadyPrinted bool, err error) {
	cfg = &cliConfig{}
	fs := newFlagSet(cfg, out, errOut, gfHelpLifetimes, gfHelpLive)
	reordered := reorderArgs(rawArgs, cliValueFlags)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, true, false, nil
		}
		return nil, false, true, err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "expire" {
			cfg.tiExpireSet = true
		}
	})
	if cfg.showVer {
		return cfg, false, false, nil
	}
	if fs.NArg() != 1 {
		return nil, false, false, errors.New("请提供唯一的 gigafile 或 transfer.it 下载链接（使用 --help 查看用法）")
	}
	cfg.targetURL = strings.TrimSpace(fs.Arg(0))
	return cfg, false, false, nil
}

// validateNumericFlags validates timeout, chunk-size, and workers on cfg and populates
// cfg.chunkSizeBytes when --chunk-size is provided.
func validateNumericFlags(cfg *cliConfig) error {
	if cfg.timeoutSec <= 0 {
		return errors.New("--timeout 必须是正整数（大于 0）")
	}
	if strings.TrimSpace(cfg.chunkSizeRaw) != "" {
		sz, err := httpclient.ParseSizeBytes(cfg.chunkSizeRaw)
		if err != nil {
			return fmt.Errorf("无效的 --chunk-size %q: %w", cfg.chunkSizeRaw, err)
		}
		if err := engine.ValidateChunkBytes(sz); err != nil {
			return err
		}
		cfg.chunkSizeBytes = sz
	}
	if err := engine.ValidateWorkers(cfg.workers); err != nil {
		return err
	}
	return nil
}

func parseAccountLoginFlags(args []string, errOut io.Writer) (*accountLoginConfig, error) {
	cfg := &accountLoginConfig{}
	fs := flag.NewFlagSet("account login", flag.ContinueOnError)
	if errOut != nil {
		fs.SetOutput(errOut)
	}
	fs.StringVar(&cfg.email, "email", "", "MEGA 账号邮箱")
	fs.StringVar(&cfg.password, "password", "", "MEGA 账号密码")
	fs.StringVar(&cfg.mfa, "mfa", "", "二步验证（MFA）验证码")
	fs.StringVar(&cfg.proxyRaw, "proxy", "", "代理地址")
	fs.BoolVar(&cfg.savePass, "save-password", false, "明文保存密码到 config.json（谨慎）")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return cfg, nil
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
