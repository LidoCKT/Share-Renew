package httpclient

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	invalidFilenameChars = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	windowsDeviceNames   = map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true,
		"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
		"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
)

// SanitizeFilename produces a safe single path segment for Windows, macOS, and Linux.
func SanitizeFilename(name string) string {
	s := invalidFilenameChars.ReplaceAllString(name, "_")
	s = strings.TrimRight(s, " .")
	if s == "" || s == "." || s == ".." {
		return "unnamed"
	}
	base := s
	if dot := strings.IndexByte(s, '.'); dot > 0 {
		base = s[:dot]
	}
	if windowsDeviceNames[strings.ToUpper(base)] {
		s = "_" + s
	}
	return s
}

// SafeJoin joins base and a forward-slash relative path, guaranteeing the result
// stays strictly inside base (preventing path traversal).
func SafeJoin(base, relSlash string) (string, error) {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	parts := strings.Split(strings.ReplaceAll(relSlash, "\\", "/"), "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("不安全的路径段: %q", relSlash)
		}
		clean = append(clean, SanitizeFilename(p))
	}
	if len(clean) == 0 {
		return baseAbs, nil
	}
	target := filepath.Join(append([]string{baseAbs}, clean...)...)
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	sep := string(filepath.Separator)
	if targetAbs != baseAbs && !strings.HasPrefix(targetAbs, baseAbs+sep) {
		return "", fmt.Errorf("路径越界: %q", relSlash)
	}
	return targetAbs, nil
}

// DedupeName tracks case-insensitive sibling names in a directory and returns
// a collision-free filename like "README (1).md" when needed.
type NameDeduper struct {
	used map[string]int
}

func NewNameDeduper() *NameDeduper {
	return &NameDeduper{used: make(map[string]int)}
}

func (d *NameDeduper) Unique(dirKey, name string) (string, bool) {
	safe := SanitizeFilename(name)
	fullKey := strings.ToLower(dirKey + "\x00" + safe)
	if d.used[fullKey] == 0 {
		d.used[fullKey] = 1
		return safe, false
	}
	ext := filepath.Ext(safe)
	stem := strings.TrimSuffix(safe, ext)
	if stem == "" {
		stem = safe
		ext = ""
	}
	for n := d.used[fullKey]; ; n++ {
		candidate := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		ck := strings.ToLower(dirKey + "\x00" + candidate)
		if d.used[ck] == 0 {
			d.used[fullKey] = n + 1
			d.used[ck] = 1
			return candidate, true
		}
	}
}
