//go:build windows || darwin

package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/provider/gigafile"
	"github.com/LidoCKT/Share-Renew/internal/provider/transferit"
	"github.com/LidoCKT/Share-Renew/internal/store"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx      context.Context
	version  string
	reg      *provider.Registry
	mu       sync.Mutex
	running  bool
	cancelFn context.CancelFunc
}

func NewApp(ver string) *App {
	return &App{
		version: ver,
		reg:     provider.NewRegistry(gigafile.New(), transferit.New()),
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) shutdown(ctx context.Context) {
	a.CancelRenew()
}

func (a *App) Init() InitPayload {
	s := store.LoadSettings()
	clip := ""
	if s.AutoClipboard {
		clip = a.GetClipboardURL()
	}
	return InitPayload{
		Version:           a.version,
		Settings:          s,
		GigafileLifetimes: append([]int(nil), gigafile.FallbackLifetimes...),
		GigafileLive:      false,
		History:           store.LoadHistory(),
		ClipboardURL:      clip,
		DefaultTempDir:    a.defaultTempBase(),
	}
}

func (a *App) RefreshGigafileLifetimes(rawProxy string) LifetimesPayload {
	values, live := gigafile.FetchLifetimesForHelp(strings.TrimSpace(rawProxy))
	return LifetimesPayload{Lifetimes: values, LifetimesLive: live}
}

func (a *App) DetectPlatform(rawURL string) string {
	if p := a.reg.Detect(rawURL); p != nil {
		return p.Name()
	}
	return ""
}

func (a *App) PeekLink(rawURL, rawProxy string, timeoutSec int) (*PeekPayload, error) {
	p := a.reg.Detect(rawURL)
	if p == nil {
		return nil, fmt.Errorf("不支持的链接格式")
	}
	proxyURL, err := httpclient.NormalizeProxyURL(rawProxy)
	if err != nil {
		return nil, err
	}
	if timeoutSec <= 0 {
		timeoutSec = 15
	}
	client, err := httpclient.NewHTTPClient(proxyURL, time.Duration(timeoutSec)*time.Second)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	src, err := p.Peek(ctx, client, rawURL)
	if err != nil {
		return nil, err
	}
	return &PeekPayload{
		Platform:    src.Platform,
		Title:       src.Title,
		Message:     src.Message,
		HasPassword: src.HasPassword,
		TotalBytes:  src.TotalBytes,
		TotalStr:    httpclient.BytesToSizeStr(src.TotalBytes),
		FileCount:   src.FileCount,
		FolderCount: src.FolderCount,
		HasZip:      src.HasZip,
	}, nil
}

func (a *App) emit(event string, data any) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, event, data)
	}
}

func (a *App) emitLog(msg string) {
	ts := time.Now().Format("15:04:05")
	cleaned := strings.TrimLeft(msg, "\r\n")
	if cleaned == "" {
		return
	}
	a.emit("renew:log", fmt.Sprintf("[%s] %s", ts, cleaned))
}
