package engine

import (
	"bytes"
	"testing"

	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

func TestMegaSessionHelpers(t *testing.T) {
	mk := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	s := store.DefaultSettings()

	// Without saving password
	s = ApplyMegaSession(s, "  user@example.com  ", "sid123", mk, false, "secret")
	if s.MegaEmail != "user@example.com" || s.MegaSession != "sid123" || s.MegaSavePassword || s.MegaPassword != "" {
		t.Fatalf("unexpected settings without savePassword: %+v", s)
	}
	if !bytes.Equal(DecodeMegaMasterKey(s), mk) {
		t.Fatalf("decoded master key mismatch: %v", DecodeMegaMasterKey(s))
	}

	// With saving password
	s = ApplyMegaSession(s, "user@example.com", "sid456", mk, true, "secret")
	if !s.MegaSavePassword || s.MegaPassword != "secret" || s.MegaSession != "sid456" {
		t.Fatalf("unexpected settings with savePassword: %+v", s)
	}

	// PreserveMegaSession copies all 5 MEGA fields
	dst := store.DefaultSettings()
	dst.Proxy = "socks5h://127.0.0.1:1080"
	dst = PreserveMegaSession(dst, s)
	if dst.Proxy != "socks5h://127.0.0.1:1080" {
		t.Fatalf("PreserveMegaSession clobbered Proxy: %q", dst.Proxy)
	}
	if dst.MegaEmail != s.MegaEmail || dst.MegaSession != s.MegaSession || dst.MegaMasterKey != s.MegaMasterKey ||
		dst.MegaSavePassword != s.MegaSavePassword || dst.MegaPassword != s.MegaPassword {
		t.Fatalf("PreserveMegaSession mismatch: %+v vs %+v", dst, s)
	}

	// ApplyMegaCredentials
	var opts provider.UploadOptions
	if !ApplyMegaCredentials(&opts, dst) {
		t.Fatal("expected ApplyMegaCredentials to return true")
	}
	if !opts.UseAccount || opts.MegaEmail != "user@example.com" || opts.MegaSession != "sid456" || !bytes.Equal(opts.MegaMaster, mk) {
		t.Fatalf("unexpected upload opts credentials: %+v", opts)
	}

	// ClearMegaSession
	cleared := ClearMegaSession(dst)
	if cleared.MegaEmail != "" || cleared.MegaSession != "" || cleared.MegaMasterKey != "" ||
		cleared.MegaPassword != "" || cleared.MegaSavePassword {
		t.Fatalf("expected cleared session, got: %+v", cleared)
	}
	var emptyOpts provider.UploadOptions
	if ApplyMegaCredentials(&emptyOpts, cleared) {
		t.Fatal("expected ApplyMegaCredentials to return false for cleared session")
	}
}

func TestMergeRenewSettings(t *testing.T) {
	cur := store.DefaultSettings()
	cur.MegaEmail = "keep@example.com"
	cur.MegaSession = "keep-sid"
	cur.GigafileMultiMode = MultiModeSeparate

	merged := MergeRenewSettings(cur, RenewSettingsPatch{
		Proxy:           "  http://127.0.0.1:8080  ",
		Timeout:         45,
		Verify:          false,
		KeepTemp:        true,
		TempDir:         "  /tmp/custom  ",
		UseZipFast:      false,
		GigafileChunkMB: 999,
		GigafileWorkers: -1,
		MultiMode:       "invalid",
	})
	if !merged.RememberProxy || merged.Proxy != "http://127.0.0.1:8080" || merged.Timeout != 45 {
		t.Fatalf("unexpected proxy/timeout: %+v", merged)
	}
	if merged.Verify || !merged.KeepTemp || merged.TempDir != "/tmp/custom" || merged.TransferitUseZip {
		t.Fatalf("unexpected flags: %+v", merged)
	}
	if merged.GigafileChunkMB != MaxChunkMB || merged.GigafileWorkers != DefaultWorkers {
		t.Fatalf("unexpected clamped chunk/workers: chunk=%d workers=%d", merged.GigafileChunkMB, merged.GigafileWorkers)
	}
	if merged.GigafileMultiMode != MultiModeSeparate {
		t.Fatalf("invalid MultiMode should preserve previous value, got %q", merged.GigafileMultiMode)
	}
	if merged.MegaEmail != "keep@example.com" || merged.MegaSession != "keep-sid" {
		t.Fatalf("MEGA fields should be preserved: %+v", merged)
	}

	merged2 := MergeRenewSettings(merged, RenewSettingsPatch{MultiMode: MultiModeMatomete})
	if merged2.GigafileMultiMode != MultiModeMatomete {
		t.Fatalf("expected matomete, got %q", merged2.GigafileMultiMode)
	}
}
