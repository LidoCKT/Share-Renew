package engine

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
)

const (
	DefaultChunkMB                  = 10
	MinChunkMB                      = 1
	MaxChunkMB                      = 512
	MinChunkBytes             int64 = MinChunkMB * 1024 * 1024
	MaxChunkBytes             int64 = MaxChunkMB * 1024 * 1024
	DefaultWorkers                  = 8
	MaxWorkers                      = 16
	DefaultTransferitLifetime       = 90

	MultiModeMatomete = "matomete"
	MultiModeSeparate = "separate"
)

// ClampGigafileChunkMB normalizes chunk size in MiB into [MinChunkMB, MaxChunkMB].
// Non-positive values default to DefaultChunkMB.
func ClampGigafileChunkMB(chunkMB int) int {
	if chunkMB <= 0 {
		return DefaultChunkMB
	}
	if chunkMB > MaxChunkMB {
		return MaxChunkMB
	}
	return chunkMB
}

// ClampGigafileWorkers normalizes upload worker count into [1, MaxWorkers].
// Non-positive values default to DefaultWorkers.
func ClampGigafileWorkers(workers int) int {
	if workers <= 0 {
		return DefaultWorkers
	}
	if workers > MaxWorkers {
		return MaxWorkers
	}
	return workers
}

// ValidateChunkBytes checks that a non-zero chunk size is within [MinChunkBytes, MaxChunkBytes].
func ValidateChunkBytes(sz int64) error {
	if sz < MinChunkBytes || sz > MaxChunkBytes {
		return fmt.Errorf("--chunk-size 必须在 %d MiB 到 %d MiB 之间（当前: %s）",
			MinChunkMB, MaxChunkMB, httpclient.BytesToSizeStr(sz))
	}
	return nil
}

// ValidateWorkers checks that workers is in [0, MaxWorkers] (0 means default).
func ValidateWorkers(workers int) error {
	if workers < 0 || workers > MaxWorkers {
		return fmt.Errorf("--workers 必须在 0 到 %d 之间（当前: %d；0 表示默认 %d）",
			MaxWorkers, workers, DefaultWorkers)
	}
	return nil
}

// ValidateMultiMode verifies that a GigaFile multi-file mode is empty or supported.
func ValidateMultiMode(mode string) error {
	if mode != "" && mode != MultiModeMatomete && mode != MultiModeSeparate {
		return fmt.Errorf("不支持的 --multi 参数 %q（仅支持 %s 或 %s）",
			mode, MultiModeMatomete, MultiModeSeparate)
	}
	return nil
}

// ResolveLifetime selects a retention lifetime from allowed values.
// When set is false, fallback is returned. When set is true and requested is not
// in allowed, strict mode returns an error while non-strict mode falls back.
func ResolveLifetime(allowed []int, requested int, set bool, fallback int, strict bool) (int, error) {
	if !set {
		return fallback, nil
	}
	if httpclient.ContainsInt(allowed, requested) {
		return requested, nil
	}
	if strict {
		return 0, fmt.Errorf("不支持的有效期 %d 天。当前支持: %s",
			requested, httpclient.FormatInts(allowed, ", "))
	}
	return fallback, nil
}

// ResolveMultiMode returns the effective GigaFile multi-file output mode.
func ResolveMultiMode(fileCount int, requested string) string {
	if fileCount > 1 && requested == MultiModeSeparate {
		return MultiModeSeparate
	}
	return MultiModeMatomete
}

// ApplyGigafileConfig applies fetched GigaFile server and lifetime selection onto opts.
func ApplyGigafileConfig(opts *provider.UploadOptions, cfg provider.PlatformConfig, requestedLifetime int, set bool, strict bool) (int, error) {
	fallback := httpclient.MaxInt(cfg.Lifetimes)
	chosen, err := ResolveLifetime(cfg.Lifetimes, requestedLifetime, set, fallback, strict)
	if err != nil {
		return 0, err
	}
	opts.Server = cfg.Server
	opts.Lifetime = chosen
	return chosen, nil
}

// MergeTransferMetadata populates UploadOptions Title/Message from overrides,
// falling back to the source link metadata when an override is empty.
func MergeTransferMetadata(opts *provider.UploadOptions, src *provider.SourceHandle, titleOverride, messageOverride string) {
	if titleOverride != "" {
		opts.Title = titleOverride
	} else if src != nil {
		opts.Title = src.Title
	}
	if messageOverride != "" {
		opts.Message = messageOverride
	} else if src != nil {
		opts.Message = src.Message
	}
}

// UploadTaskParams captures platform-agnostic parameters for UploadOptions construction.
type UploadTaskParams struct {
	MultiMode   string
	NewPassword string
	ChunkSize   int64
	Workers     int
}

// NewUploadOptions builds a provider.UploadOptions initialized with common fields.
func NewUploadOptions(p UploadTaskParams) provider.UploadOptions {
	return provider.UploadOptions{
		MultiMode:   p.MultiMode,
		NewPassword: p.NewPassword,
		ChunkSize:   p.ChunkSize,
		Workers:     p.Workers,
	}
}

// RunParams captures parameters shared by CLI and GUI when invoking engine.Run.
type RunParams struct {
	Client        *http.Client
	SrcProvider   provider.Provider
	DstProvider   provider.Provider
	Source        *provider.SourceHandle
	Password      string
	UseZipFast    bool
	UploadOptions provider.UploadOptions
	Verify        bool
	KeepTemp      bool
	TempDir       string
	SaveHistory   bool
	Log           func(string)
	OnProgress    provider.ProgressFunc
	OnFileState   provider.FileStateFunc
}

// NewRunOptions constructs engine.Options with normalized TempBase and same-platform default destination.
func NewRunOptions(p RunParams) Options {
	dst := p.DstProvider
	if dst == nil {
		dst = p.SrcProvider
	}
	return Options{
		Client:        p.Client,
		SrcProvider:   p.SrcProvider,
		DstProvider:   dst,
		Source:        p.Source,
		Password:      p.Password,
		UseZipFast:    p.UseZipFast,
		UploadOptions: p.UploadOptions,
		Verify:        p.Verify,
		KeepTemp:      p.KeepTemp,
		TempBase:      strings.TrimSpace(p.TempDir),
		SaveHistory:   p.SaveHistory,
		Log:           p.Log,
		OnProgress:    p.OnProgress,
		OnFileState:   p.OnFileState,
	}
}
