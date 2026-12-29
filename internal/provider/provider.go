package provider

import (
	"context"
	"net/http"

	"github.com/LidoCKT/Share-Renew/internal/store"
)

// ProgressFunc reports byte-level transfer progress.
type ProgressFunc func(phase, label string, current, total int64)

// FileStateFunc reports per-file lifecycle state transitions.
type FileStateFunc func(index int, name, state, detail string)

// PlatformConfig describes live or fallback platform capabilities (such as retention days).
type PlatformConfig struct {
	Platform      string `json:"platform"`
	Server        string `json:"server,omitempty"`
	Lifetimes     []int  `json:"lifetimes"`
	LifetimesLive bool   `json:"lifetimes_live"`
}

// RemoteFile represents a single file entry inside a transfer/share link.
type RemoteFile struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	RelPath  string `json:"rel_path"` // forward-slash relative path for folder hierarchy
	Size     int64  `json:"size"`     // -1 when unknown before download
	SizeStr  string `json:"size_str"`
	Key      []byte `json:"-"` // transfer.it 32-byte node key
	IsEmpty  bool   `json:"is_empty,omitempty"`
	RawExtra any    `json:"-"`
}

// SourceHandle holds metadata discovered by Peek and enriched by ListFiles.
type SourceHandle struct {
	Platform    string       `json:"platform"`
	OriginalURL string       `json:"original_url"`
	PageURL     string       `json:"page_url"`
	Handle      string       `json:"handle,omitempty"`
	Title       string       `json:"title,omitempty"`
	Message     string       `json:"message,omitempty"`
	HasPassword bool         `json:"has_password"`
	TotalBytes  int64        `json:"total_bytes"`
	FileCount   int          `json:"file_count"`
	FolderCount int          `json:"folder_count"`
	HasZip      bool         `json:"has_zip"`
	ZipHandle   string       `json:"zip_handle,omitempty"`
	ZipProgress int          `json:"zip_progress,omitempty"`
	Files       []RemoteFile `json:"files,omitempty"`
	Folders     []string     `json:"folders,omitempty"` // relative folder paths (incl. empty folders)
}

// LocalItem represents a downloaded local file ready for uploading to any destination provider.
type LocalItem struct {
	Index     int
	LocalPath string
	Name      string
	RelPath   string // forward-slash relative path preserved when uploading folder hierarchies
	Size      int64
	SizeStr   string
}

// DownloadOptions configures Provider.Download.
type DownloadOptions struct {
	Password    string
	UseZipFast  bool
	Log         func(string)
	OnProgress  ProgressFunc
	OnFileState FileStateFunc
}

// UploadOptions configures Provider.Upload.
// Keeping upload options platform-agnostic allows cross-platform transfers in the future.
type UploadOptions struct {
	Server      string
	Lifetime    int // days (0 = omit/default to server)
	MultiMode   string
	Title       string
	Message     string
	NewPassword string
	UseAccount  bool
	MegaEmail   string
	MegaSession string
	MegaMaster  []byte
	ChunkSize   int64 // bytes; 0 = platform default
	Workers     int   // 0 = platform default
	Log         func(string)
	OnProgress  ProgressFunc
	OnFileState FileStateFunc
}

// RenewOutcome carries newly created links and platform verification metadata.
type RenewOutcome struct {
	Platform   string              `json:"platform"`
	Title      string              `json:"title,omitempty"`
	Lifetime   int                 `json:"lifetime"`
	Items      []store.RenewedItem `json:"items"`
	TransferID string              `json:"transfer_id,omitempty"` // transfer.it handle for verify
}

// Provider defines the unified interface for a share hosting platform.
// Same-platform renewal uses one provider; future cross-platform transfer can pair
// srcProvider.Download(...) with dstProvider.Upload(...).
type Provider interface {
	Name() string
	MatchURL(rawURL string) bool
	FetchConfig(ctx context.Context, client *http.Client) PlatformConfig
	Peek(ctx context.Context, client *http.Client, rawURL string) (*SourceHandle, error)
	ListFiles(ctx context.Context, client *http.Client, src *SourceHandle, password string, log func(string)) (*SourceHandle, error)
	Download(ctx context.Context, client *http.Client, src *SourceHandle, workDir string, opts DownloadOptions) ([]LocalItem, error)
	Upload(ctx context.Context, client *http.Client, items []LocalItem, folders []string, opts UploadOptions) (*RenewOutcome, error)
	Verify(ctx context.Context, client *http.Client, outcome *RenewOutcome, items []LocalItem, log func(string)) error
}
