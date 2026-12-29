//go:build windows || darwin

package main

import "github.com/LidoCKT/Share-Renew/internal/store"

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
