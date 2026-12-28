package engine

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

// Options configures a single renewal execution.
type Options struct {
	Client        *http.Client
	SrcProvider   provider.Provider
	DstProvider   provider.Provider // defaults to SrcProvider (same-platform renew)
	Source        *provider.SourceHandle
	Password      string
	UseZipFast    bool
	UploadOptions provider.UploadOptions
	Verify        bool
	KeepTemp      bool
	TempBase      string
	SaveHistory   bool
	Log           func(string)
	OnProgress    provider.ProgressFunc
	OnFileState   provider.FileStateFunc
}

func DefaultTempBase() string {
	if runtime.GOOS == "darwin" {
		if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
			return filepath.Join(cacheDir, "Share-Renew")
		}
	}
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

// Run executes Download -> Upload -> Verify -> History -> TempCleanup.
func Run(ctx context.Context, opts Options) (*provider.RenewOutcome, string, error) {
	logf := opts.Log
	if logf == nil {
		logf = func(string) {}
	}
	dst := opts.DstProvider
	if dst == nil {
		dst = opts.SrcProvider
	}
	baseDir := opts.TempBase
	if baseDir == "" {
		baseDir = DefaultTempBase()
	}
	tempDir := filepath.Join(baseDir, httpclient.TempDirName)
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return nil, tempDir, fmt.Errorf("创建临时目录失败 (%s): %w", tempDir, err)
	}

	// Guard against reusing stale files from a different source link.
	sessionFile := filepath.Join(tempDir, "session.json")
	sessionKey := opts.SrcProvider.Name() + "|" + opts.Source.PageURL
	if prevBytes, err := os.ReadFile(sessionFile); err == nil {
		prev := string(prevBytes)
		if prev != "" && prev != sessionKey {
			_ = os.RemoveAll(tempDir)
			if err := os.MkdirAll(tempDir, 0o755); err != nil {
				return nil, tempDir, fmt.Errorf("重建临时目录失败: %w", err)
			}
		}
	}
	_ = os.WriteFile(sessionFile, []byte(sessionKey), 0o600)

	logf(fmt.Sprintf("\n=== 第 1 步: 下载 %d 个文件到临时目录 (%s) ===", len(opts.Source.Files), opts.SrcProvider.Name()))
	logf(fmt.Sprintf("临时目录: %s", tempDir))

	items, err := opts.SrcProvider.Download(ctx, opts.Client, opts.Source, tempDir, provider.DownloadOptions{
		Password:    opts.Password,
		UseZipFast:  opts.UseZipFast,
		Log:         logf,
		OnProgress:  opts.OnProgress,
		OnFileState: opts.OnFileState,
	})
	if err != nil {
		return nil, tempDir, err
	}

	uploadOpts := opts.UploadOptions
	uploadOpts.Log = logf
	uploadOpts.OnProgress = opts.OnProgress
	uploadOpts.OnFileState = opts.OnFileState

	lifeLabel := "服务端默认"
	if uploadOpts.Lifetime > 0 {
		lifeLabel = fmt.Sprintf("%d 天", uploadOpts.Lifetime)
	}
	logf(fmt.Sprintf("\n=== 第 2 步: 重新上传 %d 个文件到 %s（有效期 %s） ===", len(items), dst.Name(), lifeLabel))

	outcome, err := dst.Upload(ctx, opts.Client, items, opts.Source.Folders, uploadOpts)
	if err != nil {
		return nil, tempDir, err
	}

	if opts.Verify {
		logf("\n=== 第 3 步: 校验新链接完整性 ===")
		if err := dst.Verify(ctx, opts.Client, outcome, items, logf); err != nil {
			return nil, tempDir, fmt.Errorf("校验未通过（临时文件已保留）: %w", err)
		}
	}

	if opts.SaveHistory {
		_ = store.AppendHistory(store.HistoryEntry{
			ID:          fmt.Sprintf("%d", time.Now().UnixNano()),
			Platform:    dst.Name(),
			Title:       outcome.Title,
			CreatedAt:   time.Now().Format("2006-01-02 15:04"),
			OriginalURL: opts.Source.OriginalURL,
			Lifetime:    outcome.Lifetime,
			Items:       outcome.Items,
		})
	}

	if !opts.KeepTemp {
		if err := os.RemoveAll(tempDir); err != nil {
			logf(fmt.Sprintf("\n清理临时目录失败: %v，请手动删除 %s", err, tempDir))
		} else {
			logf(fmt.Sprintf("\n已清理临时目录: %s", tempDir))
		}
	}

	return outcome, tempDir, nil
}
