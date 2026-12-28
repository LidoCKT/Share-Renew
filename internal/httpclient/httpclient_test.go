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
		{"socks4a://127.0.0.1:1080", "socks4a://127.0.0.1:1080", false},
		{"http://proxy.local:8080", "http://proxy.local:8080", false},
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
