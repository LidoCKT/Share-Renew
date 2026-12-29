package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
)

const (
	appConfigFolder = "Share-Renew"
	configFileName  = "config.json"
	historyFileName = "history.json"
	maxHistoryItems = 200
)

var mu sync.Mutex

// Settings stores persisted preferences and optional MEGA session info.
type Settings struct {
	RememberProxy     bool   `json:"remember_proxy"`
	Proxy             string `json:"proxy"`
	AutoClipboard     bool   `json:"auto_clipboard"`
	Theme             string `json:"theme"` // "system", "light", "dark"
	Timeout           int    `json:"timeout"`
	Verify            bool   `json:"verify"`
	KeepTemp          bool   `json:"keep_temp"`
	TempDir           string `json:"temp_dir"`
	GigafileMultiMode string `json:"gigafile_multi_mode"` // "matomete", "separate"
	GigafileChunkMB   int    `json:"gigafile_chunk_mb"`
	GigafileWorkers   int    `json:"gigafile_workers"`

	// Transfer.it / MEGA account session state
	MegaEmail        string `json:"mega_email"`
	MegaSession      string `json:"mega_session"`
	MegaMasterKey    string `json:"mega_master_key"` // base64url encoded 16 bytes
	MegaSavePassword bool   `json:"mega_save_password"`
	MegaPassword     string `json:"mega_password"` // stored ONLY when MegaSavePassword is true
	TransferitUseZip bool   `json:"transferit_use_zip"`
}

// DefaultSettings returns clean initial preferences.
func DefaultSettings() Settings {
	return Settings{
		RememberProxy:     true,
		AutoClipboard:     true,
		Theme:             "system",
		Timeout:           httpclient.DefaultTimeout,
		Verify:            true,
		KeepTemp:          false,
		GigafileMultiMode: "matomete",
		GigafileChunkMB:   10,
		GigafileWorkers:   4,
		TransferitUseZip:  true,
	}
}

// RenewedItem represents a single generated link returned by a renewal.
type RenewedItem struct {
	Name   string `json:"name"`
	Size   string `json:"size"`
	URL    string `json:"url"`
	DelKey string `json:"delkey,omitempty"`
}

// HistoryEntry records a completed renewal across any supported platform.
type HistoryEntry struct {
	ID          string        `json:"id"`
	Platform    string        `json:"platform"` // "gigafile" | "transferit"
	Title       string        `json:"title,omitempty"`
	CreatedAt   string        `json:"created_at"`
	OriginalURL string        `json:"original_url"`
	Lifetime    int           `json:"lifetime"` // days (0 = server default / unlimited)
	Items       []RenewedItem `json:"items"`
}

func defaultBaseDir() string {
	exe, err := os.Executable()
	if err == nil {
		return filepath.Dir(exe)
	}
	cwd, err := os.Getwd()
	if err == nil {
		return cwd
	}
	return "."
}

// ConfigDir returns the per-user configuration directory for Share-Renew.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = defaultBaseDir()
	}
	dir := filepath.Join(base, appConfigFolder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func normalizeSettings(s Settings) Settings {
	if s.Timeout <= 0 {
		s.Timeout = httpclient.DefaultTimeout
	}
	if s.GigafileMultiMode != "matomete" && s.GigafileMultiMode != "separate" {
		s.GigafileMultiMode = "matomete"
	}
	if s.GigafileChunkMB <= 0 {
		s.GigafileChunkMB = 10
	} else if s.GigafileChunkMB > 512 {
		s.GigafileChunkMB = 512
	}
	if s.GigafileWorkers <= 0 {
		s.GigafileWorkers = 4
	} else if s.GigafileWorkers > 16 {
		s.GigafileWorkers = 16
	}
	if s.Theme != "system" && s.Theme != "light" && s.Theme != "dark" {
		s.Theme = "system"
	}
	if !s.RememberProxy {
		s.Proxy = ""
	}
	if !s.MegaSavePassword {
		s.MegaPassword = ""
	}
	return s
}

func LoadSettings() Settings {
	return LoadSettingsFromDir("")
}

func LoadSettingsFromDir(dir string) Settings {
	mu.Lock()
	defer mu.Unlock()

	s := DefaultSettings()
	if dir == "" {
		var err error
		dir, err = ConfigDir()
		if err != nil {
			return s
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, configFileName))
	if err != nil {
		return s
	}
	_ = json.Unmarshal(data, &s)
	return normalizeSettings(s)
}

func SaveSettings(s Settings) error {
	return SaveSettingsToDir("", s)
}

func SaveSettingsToDir(dir string, s Settings) error {
	mu.Lock()
	defer mu.Unlock()

	if dir == "" {
		var err error
		dir, err = ConfigDir()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s = normalizeSettings(s)
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, configFileName), data, 0o600)
}

func LoadHistory() []HistoryEntry {
	return LoadHistoryFromDir("")
}

func LoadHistoryFromDir(dir string) []HistoryEntry {
	mu.Lock()
	defer mu.Unlock()

	if dir == "" {
		var err error
		dir, err = ConfigDir()
		if err != nil {
			return []HistoryEntry{}
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, historyFileName))
	if err != nil {
		return []HistoryEntry{}
	}
	var list []HistoryEntry
	if err := json.Unmarshal(data, &list); err != nil || list == nil {
		return []HistoryEntry{}
	}
	return list
}

func AppendHistory(entry HistoryEntry) error {
	return AppendHistoryInDir("", entry)
}

func AppendHistoryInDir(dir string, entry HistoryEntry) error {
	mu.Lock()
	defer mu.Unlock()

	if dir == "" {
		var err error
		dir, err = ConfigDir()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var list []HistoryEntry
	if data, err := os.ReadFile(filepath.Join(dir, historyFileName)); err == nil {
		_ = json.Unmarshal(data, &list)
	}
	list = append([]HistoryEntry{entry}, list...)
	if len(list) > maxHistoryItems {
		list = list[:maxHistoryItems]
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, historyFileName), data, 0o600)
}

func ClearHistory() error {
	return ClearHistoryInDir("")
}

func ClearHistoryInDir(dir string) error {
	mu.Lock()
	defer mu.Unlock()

	if dir == "" {
		var err error
		dir, err = ConfigDir()
		if err != nil {
			return err
		}
	}
	err := os.Remove(filepath.Join(dir, historyFileName))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
