//go:build windows || darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/engine"
	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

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
