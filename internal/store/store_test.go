package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsAndHistoryStore(t *testing.T) {
	dir := t.TempDir()
	s := LoadSettingsFromDir(dir)
	if !s.RememberProxy || !s.AutoClipboard || !s.Verify || !s.TransferitUseZip {
		t.Fatalf("unexpected defaults: %+v", s)
	}
	if s.GigafileChunkMB != 10 || s.GigafileWorkers != 8 {
		t.Fatalf("unexpected gigafile defaults: chunkMB=%d workers=%d", s.GigafileChunkMB, s.GigafileWorkers)
	}
	s.Proxy = "socks5h://127.0.0.1:1080"
	s.MegaEmail = "me@example.com"
	s.MegaSession = "sid123"
	s.MegaSavePassword = false
	s.MegaPassword = "secret-must-be-cleared"
	s.GigafileChunkMB = 50
	s.GigafileWorkers = 12
	if err := SaveSettingsToDir(dir, s); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	loaded := LoadSettingsFromDir(dir)
	if loaded.Proxy != s.Proxy || loaded.MegaSession != "sid123" || loaded.MegaPassword != "" {
		t.Fatalf("unexpected loaded settings: %+v", loaded)
	}
	if loaded.GigafileChunkMB != 50 || loaded.GigafileWorkers != 12 {
		t.Fatalf("unexpected loaded gigafile settings: chunkMB=%d workers=%d", loaded.GigafileChunkMB, loaded.GigafileWorkers)
	}

	loaded.MegaSavePassword = true
	loaded.MegaPassword = "saved-pw"
	loaded.RememberProxy = false
	if err := SaveSettingsToDir(dir, loaded); err != nil {
		t.Fatalf("save settings 2: %v", err)
	}
	after := LoadSettingsFromDir(dir)
	if after.Proxy != "" || after.MegaPassword != "saved-pw" {
		t.Fatalf("unexpected after settings: %+v", after)
	}

	if err := AppendHistoryInDir(dir, HistoryEntry{ID: "1", Platform: "gigafile", Lifetime: 150}); err != nil {
		t.Fatal(err)
	}
	if err := AppendHistoryInDir(dir, HistoryEntry{ID: "2", Platform: "transferit", Lifetime: 90}); err != nil {
		t.Fatal(err)
	}
	h := LoadHistoryFromDir(dir)
	if len(h) != 2 || h[0].Platform != "transferit" || h[1].Platform != "gigafile" {
		t.Fatalf("unexpected history: %+v", h)
	}
	if err := ClearHistoryInDir(dir); err != nil {
		t.Fatal(err)
	}
	if h := LoadHistoryFromDir(dir); len(h) != 0 {
		t.Fatalf("expected empty history, got %+v", h)
	}
}

func TestSettingsGigafileBoundsAndLegacyJSON(t *testing.T) {
	dir := t.TempDir()

	// Legacy config.json missing gigafile_chunk_mb / gigafile_workers.
	legacy := `{"remember_proxy":true,"proxy":"http://127.0.0.1:8080","timeout":60,"gigafile_multi_mode":"separate"}`
	if err := os.WriteFile(filepath.Join(dir, configFileName), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s := LoadSettingsFromDir(dir)
	if s.Proxy != "http://127.0.0.1:8080" || s.Timeout != 60 || s.GigafileMultiMode != "separate" {
		t.Fatalf("legacy fields lost: %+v", s)
	}
	if s.GigafileChunkMB != 10 || s.GigafileWorkers != 8 {
		t.Fatalf("legacy JSON should default chunk/workers to 10/8, got %d/%d", s.GigafileChunkMB, s.GigafileWorkers)
	}

	// Zero / negative values reset to defaults.
	s.GigafileChunkMB = 0
	s.GigafileWorkers = -2
	if err := SaveSettingsToDir(dir, s); err != nil {
		t.Fatal(err)
	}
	s = LoadSettingsFromDir(dir)
	if s.GigafileChunkMB != 10 || s.GigafileWorkers != 8 {
		t.Fatalf("non-positive values should reset to 10/8, got %d/%d", s.GigafileChunkMB, s.GigafileWorkers)
	}

	// Upper clamping.
	s.GigafileChunkMB = 999
	s.GigafileWorkers = 32
	if err := SaveSettingsToDir(dir, s); err != nil {
		t.Fatal(err)
	}
	s = LoadSettingsFromDir(dir)
	if s.GigafileChunkMB != 512 || s.GigafileWorkers != 16 {
		t.Fatalf("over-bound values should clamp to 512/16, got %d/%d", s.GigafileChunkMB, s.GigafileWorkers)
	}

	// Lower valid boundaries.
	s.GigafileChunkMB = 1
	s.GigafileWorkers = 1
	if err := SaveSettingsToDir(dir, s); err != nil {
		t.Fatal(err)
	}
	s = LoadSettingsFromDir(dir)
	if s.GigafileChunkMB != 1 || s.GigafileWorkers != 1 {
		t.Fatalf("lower valid bounds should stay 1/1, got %d/%d", s.GigafileChunkMB, s.GigafileWorkers)
	}
}
