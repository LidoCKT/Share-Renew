package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/provider"
)

func TestPreScanHelpAndProxy(t *testing.T) {
	wantHelp, preProxy := preScanHelpAndProxy([]string{"--proxy", "socks5h://127.0.0.1:1080", "--help"})
	if !wantHelp || preProxy != "socks5h://127.0.0.1:1080" {
		t.Fatalf("got (%v, %q)", wantHelp, preProxy)
	}
	wantHelp, preProxy = preScanHelpAndProxy([]string{"--proxy=http://127.0.0.1:8080", "-h"})
	if !wantHelp || preProxy != "http://127.0.0.1:8080" {
		t.Fatalf("got (%v, %q)", wantHelp, preProxy)
	}
	wantHelp, preProxy = preScanHelpAndProxy([]string{"https://transfer.it/t/AbCd"})
	if wantHelp || preProxy != "" {
		t.Fatalf("got (%v, %q)", wantHelp, preProxy)
	}
}

func TestReorderArgs(t *testing.T) {
	in := []string{"https://43.gigafile.nu/0728-abc", "--proxy", "127.0.0.1:1080", "--no-verify", "--lifetime=7"}
	got := reorderArgs(in, cliValueFlags)
	want := []string{"--proxy", "127.0.0.1:1080", "--no-verify", "--lifetime=7", "https://43.gigafile.nu/0728-abc"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("reorderArgs = %v, want %v", got, want)
	}

	in2 := []string{"--no-progress", "--", "-literal-url"}
	got2 := reorderArgs(in2, cliValueFlags)
	want2 := []string{"--no-progress", "-literal-url"}
	if strings.Join(got2, "|") != strings.Join(want2, "|") {
		t.Fatalf("reorderArgs(--) = %v, want %v", got2, want2)
	}
}

func TestParseFlags_HelpProxyTextAndVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	_, shownHelp, printed, err := parseFlags([]string{"--help"}, &out, &errOut, []int{3, 7, 100}, true)
	if !shownHelp || printed || err != nil {
		t.Fatalf("help parse = (%v, %v, %v)", shownHelp, printed, err)
	}
	helpText := out.String()
	if !strings.Contains(helpText, "socks5h/socks5/http/https") {
		t.Fatalf("help text missing expected proxy schemes:\n%s", helpText)
	}
	if strings.Contains(strings.ToLower(helpText), "socks4") {
		t.Fatalf("help text must not mention socks4:\n%s", helpText)
	}
	if !strings.Contains(helpText, version) {
		t.Fatalf("help text missing version %q", version)
	}

	if version != "v1.0.2" {
		t.Fatalf("version = %q, want v1.0.2", version)
	}

	cfg, shownHelp, _, err := parseFlags([]string{"--version"}, &out, &errOut, nil, false)
	if err != nil || shownHelp || !cfg.showVer {
		t.Fatalf("--version parse = (%+v, %v, %v)", cfg, shownHelp, err)
	}
}

func TestParseFlags_ValidationAndTaskBuilding(t *testing.T) {
	var out, errOut bytes.Buffer

	// Missing URL
	if _, _, _, err := parseFlags([]string{"--no-verify"}, &out, &errOut, nil, false); err == nil {
		t.Fatal("expected error when URL is missing")
	}

	// Trailing flags after URL + explicit --expire 0
	cfg, _, _, err := parseFlags([]string{
		"https://transfer.it/t/AbCdEfGhIjKl",
		"--expire", "0",
		"--account",
		"--chunk-size", "20MB",
		"--workers", "4",
		"--new-password", "pw123",
	}, &out, &errOut, nil, false)
	if err != nil {
		t.Fatalf("parseFlags failed: %v", err)
	}
	if cfg.targetURL != "https://transfer.it/t/AbCdEfGhIjKl" || !cfg.tiExpireSet || cfg.tiExpire != 0 || !cfg.useAccount {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	if err := validateNumericFlags(cfg); err != nil {
		t.Fatalf("validateNumericFlags failed: %v", err)
	}
	if cfg.chunkSizeBytes != 20*1024*1024 {
		t.Fatalf("chunkSizeBytes = %d, want %d", cfg.chunkSizeBytes, 20*1024*1024)
	}

	opts := buildCLIUploadOptions(cfg)
	if opts.ChunkSize != 20*1024*1024 || opts.Workers != 4 || opts.NewPassword != "pw123" {
		t.Fatalf("unexpected upload options: %+v", opts)
	}

	// Explicit --expire 0 rejected for guest, allowed for account
	if _, err := applyCLITransferitLifetime(cfg, false, &opts); err == nil {
		t.Fatal("expected --expire 0 to fail for guest")
	}
	if chosen, err := applyCLITransferitLifetime(cfg, true, &opts); err != nil || chosen != 0 || opts.Lifetime != 0 {
		t.Fatalf("expected --expire 0 to succeed for account, got (%d, %v)", chosen, err)
	}

	// GigaFile config application
	siteCfg := provider.PlatformConfig{Server: "https://s.gigafile.nu", Lifetimes: []int{3, 7, 100}}
	gfCfg := &cliConfig{lifetime: 0}
	if chosen, err := applyCLIGigafileConfig(gfCfg, &opts, siteCfg); err != nil || chosen != 100 || opts.Server != "https://s.gigafile.nu" {
		t.Fatalf("applyCLIGigafileConfig default = (%d, %v, %+v)", chosen, err, opts)
	}
	gfCfg.lifetime = 99
	if _, err := applyCLIGigafileConfig(gfCfg, &opts, siteCfg); err == nil {
		t.Fatal("expected error for invalid GigaFile lifetime")
	}

	// Numeric flag validation failures
	for _, bad := range []cliConfig{
		{timeoutSec: 0},
		{timeoutSec: 10, chunkSizeRaw: "512KB"},
		{timeoutSec: 10, chunkSizeRaw: "600MB"},
		{timeoutSec: 10, chunkSizeRaw: "not-a-size"},
		{timeoutSec: 10, workers: 17},
		{timeoutSec: 10, workers: -1},
	} {
		b := bad
		if err := validateNumericFlags(&b); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
}

func TestParseAccountLoginFlags(t *testing.T) {
	var errOut bytes.Buffer
	cfg, err := parseAccountLoginFlags([]string{"--email", "a@b.com", "--mfa", "123456", "--save-password"}, &errOut)
	if err != nil {
		t.Fatalf("parseAccountLoginFlags failed: %v", err)
	}
	if cfg.email != "a@b.com" || cfg.mfa != "123456" || !cfg.savePass {
		t.Fatalf("unexpected accountLoginConfig: %+v", cfg)
	}
}

func TestTerminalProgressAndTruncate(t *testing.T) {
	var buf bytes.Buffer
	p := &TerminalProgress{Enabled: true, out: &buf}
	p.Update("download", "very-long-filename-that-exceeds-limit.bin", 50, 100)
	p.Update("upload", "done.bin", 100, 100)
	p.Finish()

	out := buf.String()
	if !strings.Contains(out, "下载") || !strings.Contains(out, "上传") || !strings.Contains(out, "100.0%") {
		t.Fatalf("unexpected progress output: %q", out)
	}
	if got := truncateRunes("你好世界测试长度超过上限的字符串", 6); got != "你好世..." {
		t.Fatalf("truncateRunes = %q", got)
	}
	if got := truncateRunes("abcde", 3); got != "abc" {
		t.Fatalf("truncateRunes(3) = %q", got)
	}
	if got := engine.ClampGigafileChunkMB(10); got != 10 {
		t.Fatalf("sanity check failed")
	}
}
