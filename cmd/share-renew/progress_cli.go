package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
)

// TerminalProgress renders throttled single-line transfer progress in a CLI terminal.
type TerminalProgress struct {
	Enabled  bool
	out      io.Writer
	throttle engine.ProgressThrottle
	mu       sync.Mutex
	active   bool
}

func (p *TerminalProgress) writer() io.Writer {
	if p.out != nil {
		return p.out
	}
	return os.Stderr
}

func (p *TerminalProgress) Update(phase, label string, current, total int64) {
	if !p.Enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	snap, ok := p.throttle.Update(phase, label, current, total)
	if !ok {
		return
	}
	p.active = true

	prefix := "下载"
	if snap.Phase == "upload" {
		prefix = "上传"
	}
	short := truncateRunes(snap.Label, 24)
	if snap.Total > 0 {
		filled := int(snap.Percent / 100 * 20)
		bar := strings.Repeat("=", filled) + strings.Repeat(" ", 20-filled)
		fmt.Fprintf(p.writer(), "\r  %s %s [%s] %5.1f%% (%s / %s)   ",
			prefix, short, bar, snap.Percent, httpclient.BytesToSizeStr(snap.Current), httpclient.BytesToSizeStr(snap.Total))
	} else {
		fmt.Fprintf(p.writer(), "\r  %s %s (%s)   ", prefix, short, httpclient.BytesToSizeStr(snap.Current))
	}
}

func (p *TerminalProgress) Finish() {
	if !p.Enabled {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active {
		fmt.Fprintln(p.writer())
		p.active = false
		p.throttle.Reset()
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
