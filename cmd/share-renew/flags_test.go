package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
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
	if !strings.Contains(helpText, "--json") {
		t.Fatalf("help text missing --json:\n%s", helpText)
	}

	if version != "v1.0.3" {
		t.Fatalf("version = %q, want v1.0.3", version)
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

func TestHasJSONFlagAndParse(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"--json", "https://43.gigafile.nu/0728-abc"}, true},
		{[]string{"https://43.gigafile.nu/0728-abc", "--json=true"}, true},
		{[]string{"-json", "https://43.gigafile.nu/0728-abc"}, true},
		{[]string{"--json", "--json=false", "https://43.gigafile.nu/0728-abc"}, false},
		{[]string{"--json=false", "--json", "https://43.gigafile.nu/0728-abc"}, true},
		{[]string{"--", "--json"}, false},
		{[]string{"--title", "--json", "https://transfer.it/t/AbCd"}, false},
	}
	for _, tc := range cases {
		if got := hasJSONFlag(tc.args); got != tc.want {
			t.Fatalf("hasJSONFlag(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}

	var out, errOut bytes.Buffer
	cfg, _, _, err := parseFlags([]string{"https://43.gigafile.nu/0728-abc", "--json"}, &out, &errOut, nil, false)
	if err != nil {
		t.Fatalf("parseFlags failed: %v", err)
	}
	if !cfg.jsonOut || cfg.targetURL != "https://43.gigafile.nu/0728-abc" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
}

func TestJSONOutputs(t *testing.T) {
	// Single item with '&' in URL (must not be HTML-escaped)
	var buf bytes.Buffer
	err := printOutcomeJSON(&buf, "https://43.gigafile.nu/0728-orig?a=1&b=2", &provider.RenewOutcome{
		Platform: "gigafile",
		Lifetime: 100,
		Items: []store.RenewedItem{
			{Name: "file.bin", Size: "1.5 MB", URL: "https://43.gigafile.nu/0728-new?x=1&y=2", DelKey: "1234"},
		},
	})
	if err != nil {
		t.Fatalf("printOutcomeJSON failed: %v", err)
	}
	raw := buf.String()
	if strings.Contains(raw, `\u0026`) {
		t.Fatalf("URL should not be HTML-escaped: %s", raw)
	}
	var single map[string]any
	if err := json.Unmarshal(buf.Bytes(), &single); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, raw)
	}
	if single["ok"] != true ||
		single["platform"] != "gigafile" ||
		single["original_url"] != "https://43.gigafile.nu/0728-orig?a=1&b=2" ||
		single["url"] != "https://43.gigafile.nu/0728-new?x=1&y=2" ||
		single["name"] != "file.bin" ||
		single["size"] != "1.5 MB" ||
		single["delkey"] != "1234" ||
		single["lifetime"] != float64(100) {
		t.Fatalf("unexpected single JSON: %#v", single)
	}

	// Transfer.it with lifetime == 0 must explicitly include "lifetime": 0
	buf.Reset()
	err = printOutcomeJSON(&buf, "https://transfer.it/t/orig", &provider.RenewOutcome{
		Platform:   "transferit",
		Title:      "My Bundle",
		Lifetime:   0,
		TransferID: "tid123",
		Items: []store.RenewedItem{
			{Name: "a.bin", Size: "10 B", URL: "https://transfer.it/t/new1"},
			{Name: "b.bin", Size: "20 B", URL: "https://transfer.it/t/new2"},
		},
	})
	if err != nil {
		t.Fatalf("printOutcomeJSON multi failed: %v", err)
	}
	var multi map[string]any
	if err := json.Unmarshal(buf.Bytes(), &multi); err != nil {
		t.Fatalf("invalid multi JSON: %v", err)
	}
	if _, hasLife := multi["lifetime"]; !hasLife || multi["lifetime"] != float64(0) {
		t.Fatalf("expected lifetime=0 explicitly present: %#v", multi)
	}
	if multi["title"] != "My Bundle" || multi["transfer_id"] != "tid123" || multi["url"] != "https://transfer.it/t/new1" {
		t.Fatalf("unexpected multi JSON: %#v", multi)
	}
	if items, ok := multi["items"].([]any); !ok || len(items) != 2 {
		t.Fatalf("expected 2 items, got %#v", multi["items"])
	}

	// nil Items -> [] (not null)
	buf.Reset()
	if err := printOutcomeJSON(&buf, "https://43.gigafile.nu/0728-orig", &provider.RenewOutcome{Platform: "gigafile", Lifetime: 7}); err != nil {
		t.Fatalf("printOutcomeJSON nil items failed: %v", err)
	}
	if !strings.Contains(buf.String(), `"items": []`) {
		t.Fatalf("expected empty array for nil items, got:\n%s", buf.String())
	}

	// Error JSON
	buf.Reset()
	if err := printErrorJSON(&buf, "transferit", "https://transfer.it/t/orig", errors.New("boom")); err != nil {
		t.Fatalf("printErrorJSON failed: %v", err)
	}
	var errObj map[string]any
	if err := json.Unmarshal(buf.Bytes(), &errObj); err != nil {
		t.Fatalf("invalid error JSON: %v", err)
	}
	if errObj["ok"] != false || errObj["platform"] != "transferit" || errObj["original_url"] != "https://transfer.it/t/orig" || errObj["error"] != "boom" {
		t.Fatalf("unexpected error JSON: %#v", errObj)
	}
	if _, hasLife := errObj["lifetime"]; hasLife {
		t.Fatalf("error JSON must not include lifetime: %#v", errObj)
	}

	// Version JSON
	buf.Reset()
	if err := printVersionJSON(&buf, "v1.0.3"); err != nil {
		t.Fatalf("printVersionJSON failed: %v", err)
	}
	var verObj map[string]any
	if err := json.Unmarshal(buf.Bytes(), &verObj); err != nil {
		t.Fatalf("invalid version JSON: %v", err)
	}
	if verObj["ok"] != true || verObj["version"] != "v1.0.3" {
		t.Fatalf("unexpected version JSON: %#v", verObj)
	}
}
