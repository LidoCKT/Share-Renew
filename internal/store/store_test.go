package store

import (
	"testing"
)

func TestSettingsAndHistoryStore(t *testing.T) {
	dir := t.TempDir()
	s := LoadSettingsFromDir(dir)
	if !s.RememberProxy || !s.AutoClipboard || !s.Verify || !s.TransferitUseZip {
		t.Fatalf("unexpected defaults: %+v", s)
	}
	s.Proxy = "socks5h://127.0.0.1:1080"
	s.MegaEmail = "me@example.com"
	s.MegaSession = "sid123"
	s.MegaSavePassword = false
	s.MegaPassword = "secret-must-be-cleared"
	if err := SaveSettingsToDir(dir, s); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	loaded := LoadSettingsFromDir(dir)
	if loaded.Proxy != s.Proxy || loaded.MegaSession != "sid123" || loaded.MegaPassword != "" {
		t.Fatalf("unexpected loaded settings: %+v", loaded)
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
