package httpclient

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeProxyURL(t *testing.T) {
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{"", "", false},
		{"127.0.0.1:1080", "socks5h://127.0.0.1:1080", false},
		{"socks5://127.0.0.1:1080", "socks5://127.0.0.1:1080", false},
		{"socks5h://127.0.0.1:1080", "socks5h://127.0.0.1:1080", false},
		{"socks4://127.0.0.1:1080", "", true},
		{"socks4a://127.0.0.1:1080", "", true},
		{"http://proxy.local:8080", "http://proxy.local:8080", false},
		{"https://proxy.local:8443", "https://proxy.local:8443", false},
		{"ftp://127.0.0.1:21", "", true},
		{"socks5://", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeProxyURL(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeProxyURL(%q) expected error", tc.in)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("NormalizeProxyURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestNewHTTPClientRejectsSOCKS4(t *testing.T) {
	for _, raw := range []string{"socks4://127.0.0.1:1080", "socks4a://127.0.0.1:1080"} {
		if _, err := NewHTTPClient(raw, 0); err == nil {
			t.Errorf("NewHTTPClient(%q) expected error", raw)
		}
	}
}

func TestNamesSafetyAndDedupe(t *testing.T) {
	if got := SanitizeFilename("CON.txt"); got != "_CON.txt" {
		t.Fatalf("expected _CON.txt, got %q", got)
	}
	if got := SanitizeFilename("a:b?c*d.mp4 "); got != "a_b_c_d.mp4" {
		t.Fatalf("unexpected sanitized name: %q", got)
	}
	base := t.TempDir()
	if _, err := SafeJoin(base, "../../etc/passwd"); err == nil {
		t.Fatal("expected traversal error")
	}
	joined, err := SafeJoin(base, "dir/sub/file.txt")
	if err != nil || !strings.HasPrefix(joined, base+string(filepath.Separator)) {
		t.Fatalf("unexpected safe join: %q (%v)", joined, err)
	}
	d := NewNameDeduper()
	n1, r1 := d.Unique("dir", "Readme.md")
	n2, r2 := d.Unique("dir", "README.md")
	if n1 != "Readme.md" || r1 || n2 != "README (1).md" || !r2 {
		t.Fatalf("unexpected dedupe: (%q,%v) (%q,%v)", n1, r1, n2, r2)
	}
}

func TestParseSizeBytes(t *testing.T) {
	const (
		KiB = 1024
		MiB = 1024 * 1024
		GiB = 1024 * 1024 * 1024
	)
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"20", 20 * MiB, false},
		{"  20  ", 20 * MiB, false},
		{"10B", 10, false},
		{"10 b", 10, false},
		{"4k", 4 * KiB, false},
		{"4KB", 4 * KiB, false},
		{"4KiB", 4 * KiB, false},
		{"10m", 10 * MiB, false},
		{"10mb", 10 * MiB, false},
		{"10MiB", 10 * MiB, false},
		{"2g", 2 * GiB, false},
		{"2GB", 2 * GiB, false},
		{"2gib", 2 * GiB, false},
		{"", 0, true},
		{"   ", 0, true},
		{"0", 0, true},
		{"0MB", 0, true},
		{"-10MB", 0, true},
		{"+10MB", 0, true},
		{"1.5MB", 0, true},
		{"10TB", 0, true},
		{"abc", 0, true},
		{"MB", 0, true},
		{"9999999999999GB", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseSizeBytes(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseSizeBytes(%q) = %d, expected error", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ParseSizeBytes(%q) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
}
