package engine

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
)

// TerminalProgress renders throttled single-line transfer progress in a CLI terminal.
type TerminalProgress struct {
	Enabled bool
	mu      sync.Mutex
	lastKey string
	lastAt  time.Time
	active  bool
}

func (p *TerminalProgress) Update(phase, label string, current, total int64) {
	if !p.Enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	key := phase + "|" + label
	now := time.Now()
	done := total > 0 && current >= total
	if key == p.lastKey && !done && now.Sub(p.lastAt) < 120*time.Millisecond {
		return
	}
	p.lastKey = key
	p.lastAt = now
	p.active = true

	prefix := "下载"
	if phase == "upload" {
		prefix = "上传"
	}
	short := truncateRunes(label, 24)
	if total > 0 {
		pct := float64(current) / float64(total) * 100
		if pct > 100 {
			pct = 100
		}
		filled := int(pct / 100 * 20)
		bar := strings.Repeat("=", filled) + strings.Repeat(" ", 20-filled)
		fmt.Fprintf(os.Stderr, "\r  %s %s [%s] %5.1f%% (%s / %s)   ",
			prefix, short, bar, pct, httpclient.BytesToSizeStr(current), httpclient.BytesToSizeStr(total))
	} else {
		fmt.Fprintf(os.Stderr, "\r  %s %s (%s)   ", prefix, short, httpclient.BytesToSizeStr(current))
	}
}

func (p *TerminalProgress) Finish() {
	if !p.Enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active {
		fmt.Fprintln(os.Stderr)
		p.active = false
		p.lastKey = ""
	}
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-3]) + "..."
}
