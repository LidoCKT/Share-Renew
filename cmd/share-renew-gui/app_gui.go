//go:build windows || darwin

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/provider/gigafile"
	"github.com/LidoCKT/Share-Renew/internal/provider/transferit"
	"github.com/LidoCKT/Share-Renew/internal/store"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type InitPayload struct {
	Version           string               `json:"version"`
	Settings          store.Settings       `json:"settings"`
	GigafileLifetimes []int                `json:"gigafile_lifetimes"`
	GigafileLive      bool                 `json:"gigafile_live"`
	History           []store.HistoryEntry `json:"history"`
	ClipboardURL      string               `json:"clipboard_url"`
	DefaultTempDir    string               `json:"default_temp_dir"`
}

type LifetimesPayload struct {
	Lifetimes     []int `json:"lifetimes"`
	LifetimesLive bool  `json:"lifetimes_live"`
}

type PeekPayload struct {
	Platform    string `json:"platform"`
	Title       string `json:"title"`
	Message     string `json:"message"`
	HasPassword bool   `json:"has_password"`
	TotalBytes  int64  `json:"total_bytes"`
	TotalStr    string `json:"total_str"`
	FileCount   int    `json:"file_count"`
	FolderCount int    `json:"folder_count"`
	HasZip      bool   `json:"has_zip"`
}

type LoginRequest struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	MFA          string `json:"mfa"`
	Proxy        string `json:"proxy"`
	SavePassword bool   `json:"save_password"`
}

type LoginResponse struct {
	OK          bool   `json:"ok"`
	MFARequired bool   `json:"mfa_required"`
	Email       string `json:"email"`
	Error       string `json:"error,omitempty"`
}

type RenewRequest struct {
	URL             string `json:"url"`
	Password        string `json:"password"`
	Lifetime        int    `json:"lifetime"` // days (0 = transfer.it server default)
	MultiMode       string `json:"multi_mode"`
	Proxy           string `json:"proxy"`
	Timeout         int    `json:"timeout"`
	Verify          bool   `json:"verify"`
	KeepTemp        bool   `json:"keep_temp"`
	TempDir         string `json:"temp_dir"`
	UseZipFast      bool   `json:"use_zip_fast"`
	Title           string `json:"title"`
	Message         string `json:"message"`
	NewPassword     string `json:"new_password"`
	UseAccount      bool   `json:"use_account"`
	GigafileChunkMB int    `json:"gigafile_chunk_mb"`
	GigafileWorkers int    `json:"gigafile_workers"`
}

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

func (a *App) defaultTempBase() string {
	return filepath.Join(engine.DefaultTempBase(), httpclient.TempDirName)
}

func (a *App) OpenTempDir(customDir string) error {
	base := strings.TrimSpace(customDir)
	var target string
	if base != "" {
		target = filepath.Join(base, httpclient.TempDirName)
	} else {
		target = a.defaultTempBase()
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fmt.Errorf("无法创建临时目录: %w", err)
	}
	switch goruntime.GOOS {
	case "darwin":
		return exec.Command("open", target).Start()
	case "windows":
		return exec.Command("explorer", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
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

func (a *App) LoginMega(req LoginRequest) LoginResponse {
	proxyURL, err := httpclient.NormalizeProxyURL(req.Proxy)
	if err != nil {
		return LoginResponse{Error: err.Error()}
	}
	client, err := httpclient.NewHTTPClient(proxyURL, httpclient.DefaultTimeout*time.Second)
	if err != nil {
		return LoginResponse{Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	defer cancel()
	sid, mk, err := transferit.LoginAccount(ctx, client, req.Email, req.Password, req.MFA)
	if errors.Is(err, transferit.ErrMFARequired) {
		return LoginResponse{MFARequired: true, Error: err.Error()}
	}
	if err != nil {
		return LoginResponse{Error: err.Error()}
	}
	s := store.LoadSettings()
	s.MegaEmail = strings.TrimSpace(req.Email)
	s.MegaSession = sid
	s.MegaMasterKey = base64.RawURLEncoding.EncodeToString(mk)
	s.MegaSavePassword = req.SavePassword
	if req.SavePassword {
		s.MegaPassword = req.Password
	} else {
		s.MegaPassword = ""
	}
	if err := store.SaveSettings(s); err != nil {
		return LoginResponse{Error: err.Error()}
	}
	return LoginResponse{OK: true, Email: s.MegaEmail}
}

func (a *App) LogoutMega() error {
	s := store.LoadSettings()
	s.MegaEmail = ""
	s.MegaSession = ""
	s.MegaMasterKey = ""
	s.MegaPassword = ""
	s.MegaSavePassword = false
	return store.SaveSettings(s)
}

func (a *App) GetClipboardURL() string {
	if a.ctx == nil {
		return ""
	}
	text, err := runtime.ClipboardGetText(a.ctx)
	if err != nil {
		return ""
	}
	text = strings.TrimSpace(text)
	if a.reg.Detect(text) != nil {
		return text
	}
	return ""
}

func (a *App) CopyText(text string) error {
	if a.ctx == nil {
		return fmt.Errorf("应用尚未初始化")
	}
	return runtime.ClipboardSetText(a.ctx, text)
}

func (a *App) PickTempDir() (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("应用尚未初始化")
	}
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择临时下载目录",
	})
}

func (a *App) SaveSettings(s store.Settings) error {
	// Keep existing MEGA session intact when saving general preferences.
	cur := store.LoadSettings()
	s.MegaEmail = cur.MegaEmail
	s.MegaSession = cur.MegaSession
	s.MegaMasterKey = cur.MegaMasterKey
	s.MegaSavePassword = cur.MegaSavePassword
	s.MegaPassword = cur.MegaPassword
	return store.SaveSettings(s)
}

func (a *App) GetHistory() []store.HistoryEntry {
	return store.LoadHistory()
}

func (a *App) ClearHistory() error {
	return store.ClearHistory()
}

func (a *App) AdjustWindowHeight(delta int) bool {
	if a.ctx == nil {
		return false
	}
	w, h := runtime.WindowGetSize(a.ctx)
	if w <= 0 || h <= 0 {
		return false
	}
	maxH := 980
	screenH := 0
	if screens, err := runtime.ScreenGetAll(a.ctx); err == nil && len(screens) > 0 {
		screenH = screens[0].Size.Height
		for _, s := range screens {
			if s.IsCurrent && s.Size.Height > 0 {
				screenH = s.Size.Height
				break
			}
		}
		if screenH > 200 {
			maxH = screenH - 44
		}
	}
	minH := 460
	targetH := h + delta
	clamped := false
	if targetH < minH {
		targetH = minH
	}
	if targetH >= maxH {
		clamped = targetH > maxH
		targetH = maxH
	}
	if targetH != h {
		runtime.WindowSetSize(a.ctx, w, targetH)
		if screenH > 200 && targetH > h {
			x, y := runtime.WindowGetPosition(a.ctx)
			maxBottom := screenH - 44
			if y+targetH > maxBottom {
				newY := maxBottom - targetH
				if newY < 0 {
					newY = 0
				}
				if newY != y {
					runtime.WindowSetPosition(a.ctx, x, newY)
				}
			}
		}
	}
	return clamped
}

func (a *App) CancelRenew() {
	a.mu.Lock()
	cancel := a.cancelFn
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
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

func (a *App) StartRenew(req RenewRequest) error {
	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		return fmt.Errorf("当前已有任务正在运行")
	}
	targetURL := strings.TrimSpace(req.URL)
	p := a.reg.Detect(targetURL)
	if p == nil {
		a.mu.Unlock()
		return fmt.Errorf("不支持的链接（支持 gigafile.nu/.jp 与 transfer.it/t/...）")
	}
	proxyURL, err := httpclient.NormalizeProxyURL(req.Proxy)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	timeoutSec := req.Timeout
	if timeoutSec <= 0 {
		timeoutSec = httpclient.DefaultTimeout
	}
	client, err := httpclient.NewHTTPClient(proxyURL, time.Duration(timeoutSec)*time.Second)
	if err != nil {
		a.mu.Unlock()
		return fmt.Errorf("初始化网络客户端失败: %w", err)
	}

	chunkMB := req.GigafileChunkMB
	if chunkMB <= 0 {
		chunkMB = 10
	} else if chunkMB > 512 {
		chunkMB = 512
	}
	workers := req.GigafileWorkers
	if workers <= 0 {
		workers = 4
	} else if workers > 16 {
		workers = 16
	}

	s := store.LoadSettings()
	s.RememberProxy = true
	s.Proxy = strings.TrimSpace(req.Proxy)
	s.Timeout = timeoutSec
	s.Verify = req.Verify
	s.KeepTemp = req.KeepTemp
	s.TempDir = strings.TrimSpace(req.TempDir)
	s.TransferitUseZip = req.UseZipFast
	s.GigafileChunkMB = chunkMB
	s.GigafileWorkers = workers
	if req.MultiMode == "separate" || req.MultiMode == "matomete" {
		s.GigafileMultiMode = req.MultiMode
	}
	_ = store.SaveSettings(s)

	ctx, cancel := context.WithCancel(a.ctx)
	a.running = true
	a.cancelFn = cancel
	a.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			a.mu.Lock()
			a.running = false
			a.cancelFn = nil
			a.mu.Unlock()
		}()

		a.emitLog(fmt.Sprintf("开始续期 [%s]: %s", p.Name(), targetURL))
		if proxyURL != "" {
			a.emitLog("使用代理: " + proxyURL)
		}

		uploadOpts := provider.UploadOptions{
			MultiMode:   req.MultiMode,
			NewPassword: req.NewPassword,
		}

		if p.Name() == gigafile.PlatformName {
			a.emit("renew:status", map[string]any{"label": "正在获取 gigafile 官网配置...", "percent": 0, "speed": ""})
			cfg := p.FetchConfig(ctx, client)
			a.emit("renew:lifetimes", LifetimesPayload{
				Lifetimes:     cfg.Lifetimes,
				LifetimesLive: cfg.LifetimesLive,
			})
			chosen := req.Lifetime
			if chosen <= 0 || !httpclient.ContainsInt(cfg.Lifetimes, chosen) {
				chosen = httpclient.MaxInt(cfg.Lifetimes)
			}
			uploadOpts.Server = cfg.Server
			uploadOpts.Lifetime = chosen
			uploadOpts.ChunkSize = int64(chunkMB) * 1024 * 1024
			uploadOpts.Workers = workers
			a.emitLog(fmt.Sprintf("官网配置: server=%s, 支持=%s 天, 本次=%d 天, 分块=%d MiB, 并发=%d",
				cfg.Server, httpclient.FormatInts(cfg.Lifetimes, "/"), chosen, chunkMB, workers))
		} else {
			if req.UseAccount {
				cur := store.LoadSettings()
				if cur.MegaSession == "" {
					errMsg := "尚未登录 MEGA 账号，请先在「MEGA 账号」标签页登录"
					a.emitLog("ERROR: " + errMsg)
					a.emit("renew:error", map[string]any{"message": errMsg, "cancelled": false})
					return
				}
				mk, _ := base64.RawURLEncoding.DecodeString(cur.MegaMasterKey)
				uploadOpts.UseAccount = true
				uploadOpts.MegaEmail = cur.MegaEmail
				uploadOpts.MegaSession = cur.MegaSession
				uploadOpts.MegaMaster = mk
			}
			uploadOpts.Lifetime = req.Lifetime
		}

		a.emit("renew:status", map[string]any{"label": "正在解析原链接...", "percent": 0, "speed": ""})
		src, err := p.Peek(ctx, client, targetURL)
		if err != nil {
			a.emitLog("ERROR: " + err.Error())
			a.emit("renew:error", map[string]any{"message": err.Error(), "cancelled": ctx.Err() != nil})
			return
		}
		if p.Name() == transferit.PlatformName {
			if strings.TrimSpace(req.Title) != "" {
				uploadOpts.Title = strings.TrimSpace(req.Title)
			} else {
				uploadOpts.Title = src.Title
			}
			if strings.TrimSpace(req.Message) != "" {
				uploadOpts.Message = strings.TrimSpace(req.Message)
			} else {
				uploadOpts.Message = src.Message
			}
		}

		src, err = p.ListFiles(ctx, client, src, req.Password, a.emitLog)
		if err != nil {
			a.emitLog("ERROR: " + err.Error())
			a.emit("renew:error", map[string]any{"message": err.Error(), "cancelled": ctx.Err() != nil})
			return
		}

		rows := make([]map[string]any, len(src.Files))
		for i, f := range src.Files {
			rows[i] = map[string]any{
				"index":  i,
				"name":   f.Name,
				"size":   f.SizeStr,
				"state":  "pending",
				"detail": "等待中",
			}
		}
		a.emit("renew:files", rows)
		a.emitLog(fmt.Sprintf("解析成功: 找到 %d 个文件", len(src.Files)))

		var (
			progMu    sync.Mutex
			lastKey   string
			lastBytes int64
			lastAt    time.Time
			speedText string
		)
		onProgress := func(phase, label string, cur, total int64) {
			now := time.Now()
			key := phase + "|" + label
			done := total > 0 && cur >= total

			progMu.Lock()
			if key == lastKey && !done && now.Sub(lastAt) < 120*time.Millisecond {
				progMu.Unlock()
				return
			}
			if key == lastKey && !lastAt.IsZero() {
				dt := now.Sub(lastAt).Seconds()
				if dt >= 0.12 && cur >= lastBytes {
					bps := float64(cur-lastBytes) / dt
					speedText = httpclient.BytesToSizeStr(int64(bps)) + "/s"
				}
			} else {
				speedText = ""
			}
			lastKey = key
			lastBytes = cur
			lastAt = now
			spd := speedText
			progMu.Unlock()

			pct := 0.0
			if total > 0 {
				pct = float64(cur) / float64(total) * 100
				if pct > 100 {
					pct = 100
				}
			}
			prefix := "下载中"
			if phase == "upload" {
				prefix = "上传中"
			}
			a.emit("renew:status", map[string]any{
				"label":   fmt.Sprintf("%s: %s", prefix, label),
				"percent": pct,
				"speed":   spd,
				"current": httpclient.BytesToSizeStr(cur),
				"total":   httpclient.BytesToSizeStr(total),
			})
		}

		outcome, _, err := engine.Run(ctx, engine.Options{
			Client:        client,
			SrcProvider:   p,
			DstProvider:   p,
			Source:        src,
			Password:      req.Password,
			UseZipFast:    req.UseZipFast,
			UploadOptions: uploadOpts,
			Verify:        req.Verify,
			KeepTemp:      req.KeepTemp,
			TempBase:      strings.TrimSpace(req.TempDir),
			SaveHistory:   true,
			Log:           a.emitLog,
			OnProgress:    onProgress,
			OnFileState: func(idx int, name, state, detail string) {
				a.emit("renew:file_state", map[string]any{
					"index":  idx,
					"name":   name,
					"state":  state,
					"detail": detail,
				})
			},
		})
		if err != nil {
			a.emitLog("ERROR: " + err.Error())
			a.emit("renew:error", map[string]any{
				"message":   err.Error(),
				"cancelled": ctx.Err() != nil,
			})
			return
		}

		a.emit("renew:done", map[string]any{
			"platform": outcome.Platform,
			"results":  outcome.Items,
			"lifetime": outcome.Lifetime,
			"verified": req.Verify,
			"history":  store.LoadHistory(),
		})
	}()

	return nil
}
