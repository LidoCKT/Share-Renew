//go:build windows || darwin

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/provider/gigafile"
	"github.com/LidoCKT/Share-Renew/internal/provider/transferit"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

func (a *App) CancelRenew() {
	a.mu.Lock()
	cancel := a.cancelFn
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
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

	chunkMB := engine.ClampGigafileChunkMB(req.GigafileChunkMB)
	workers := engine.ClampGigafileWorkers(req.GigafileWorkers)

	s := engine.MergeRenewSettings(store.LoadSettings(), engine.RenewSettingsPatch{
		Proxy:           req.Proxy,
		Timeout:         timeoutSec,
		Verify:          req.Verify,
		KeepTemp:        req.KeepTemp,
		TempDir:         req.TempDir,
		UseZipFast:      req.UseZipFast,
		GigafileChunkMB: chunkMB,
		GigafileWorkers: workers,
		MultiMode:       req.MultiMode,
	})
	_ = store.SaveSettings(s)

	ctx, cancel := context.WithCancel(a.ctx)
	a.running = true
	a.cancelFn = cancel
	a.mu.Unlock()

	go a.runRenew(ctx, cancel, p, client, targetURL, proxyURL, req, chunkMB, workers)
	return nil
}

func (a *App) runRenew(
	ctx context.Context,
	cancel context.CancelFunc,
	p provider.Provider,
	client *http.Client,
	targetURL string,
	proxyURL string,
	req RenewRequest,
	chunkMB int,
	workers int,
) {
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

	uploadOpts := engine.NewUploadOptions(engine.UploadTaskParams{
		MultiMode:   req.MultiMode,
		NewPassword: req.NewPassword,
	})

	if p.Name() == gigafile.PlatformName {
		a.emit("renew:status", map[string]any{"label": "正在获取 gigafile 官网配置...", "percent": 0, "speed": ""})
		cfg := p.FetchConfig(ctx, client)
		a.emit("renew:lifetimes", LifetimesPayload{
			Lifetimes:     cfg.Lifetimes,
			LifetimesLive: cfg.LifetimesLive,
		})
		chosen, _ := engine.ApplyGigafileConfig(&uploadOpts, cfg, req.Lifetime, req.Lifetime > 0, false)
		uploadOpts.ChunkSize = int64(chunkMB) * 1024 * 1024
		uploadOpts.Workers = workers
		a.emitLog(fmt.Sprintf("官网配置: server=%s, 支持=%s 天, 本次=%d 天, 分块=%d MiB, 并发=%d",
			cfg.Server, httpclient.FormatInts(cfg.Lifetimes, "/"), chosen, chunkMB, workers))
	} else {
		if req.UseAccount {
			if !engine.ApplyMegaCredentials(&uploadOpts, store.LoadSettings()) {
				errMsg := "尚未登录 MEGA 账号，请先在「MEGA 账号」标签页登录"
				a.emitLog("ERROR: " + errMsg)
				a.emit("renew:error", map[string]any{"message": errMsg, "cancelled": false})
				return
			}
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
		engine.MergeTransferMetadata(&uploadOpts, src, strings.TrimSpace(req.Title), strings.TrimSpace(req.Message))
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

	var throttle engine.ProgressThrottle
	onProgress := func(phase, label string, cur, total int64) {
		snap, ok := throttle.Update(phase, label, cur, total)
		if !ok {
			return
		}
		prefix := "下载中"
		if snap.Phase == "upload" {
			prefix = "上传中"
		}
		a.emit("renew:status", map[string]any{
			"label":   fmt.Sprintf("%s: %s", prefix, snap.Label),
			"percent": snap.Percent,
			"speed":   snap.SpeedStr,
			"current": httpclient.BytesToSizeStr(snap.Current),
			"total":   httpclient.BytesToSizeStr(snap.Total),
		})
	}

	runOpts := engine.NewRunOptions(engine.RunParams{
		Client:        client,
		SrcProvider:   p,
		DstProvider:   p,
		Source:        src,
		Password:      req.Password,
		UseZipFast:    req.UseZipFast,
		UploadOptions: uploadOpts,
		Verify:        req.Verify,
		KeepTemp:      req.KeepTemp,
		TempDir:       req.TempDir,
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
	outcome, _, err := engine.Run(ctx, runOpts)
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
}
