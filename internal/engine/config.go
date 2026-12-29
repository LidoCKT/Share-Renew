package engine

import (
	"encoding/base64"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

// ApplyMegaSession stores MEGA account session fields on s.
// Plaintext password is only retained when savePassword is true.
func ApplyMegaSession(s store.Settings, email, session string, masterKey []byte, savePassword bool, password string) store.Settings {
	s.MegaEmail = strings.TrimSpace(email)
	s.MegaSession = session
	s.MegaMasterKey = base64.RawURLEncoding.EncodeToString(masterKey)
	s.MegaSavePassword = savePassword
	if savePassword {
		s.MegaPassword = password
	} else {
		s.MegaPassword = ""
	}
	return s
}

// ClearMegaSession wipes all persisted MEGA account fields on s.
func ClearMegaSession(s store.Settings) store.Settings {
	s.MegaEmail = ""
	s.MegaSession = ""
	s.MegaMasterKey = ""
	s.MegaPassword = ""
	s.MegaSavePassword = false
	return s
}

// PreserveMegaSession copies MEGA account session fields from src into dst so
// saving general preferences does not overwrite active credentials.
func PreserveMegaSession(dst, src store.Settings) store.Settings {
	dst.MegaEmail = src.MegaEmail
	dst.MegaSession = src.MegaSession
	dst.MegaMasterKey = src.MegaMasterKey
	dst.MegaSavePassword = src.MegaSavePassword
	dst.MegaPassword = src.MegaPassword
	return dst
}

// DecodeMegaMasterKey decodes the base64url-encoded MEGA master key from s.
func DecodeMegaMasterKey(s store.Settings) []byte {
	mk, _ := base64.RawURLEncoding.DecodeString(s.MegaMasterKey)
	return mk
}

// ApplyMegaCredentials copies an active MEGA session from s into opts.
// It returns false if s does not contain a session.
func ApplyMegaCredentials(opts *provider.UploadOptions, s store.Settings) bool {
	if s.MegaSession == "" {
		return false
	}
	opts.UseAccount = true
	opts.MegaEmail = s.MegaEmail
	opts.MegaSession = s.MegaSession
	opts.MegaMaster = DecodeMegaMasterKey(s)
	return true
}

// RenewSettingsPatch carries general preferences updated when starting a renewal.
type RenewSettingsPatch struct {
	Proxy           string
	Timeout         int
	Verify          bool
	KeepTemp        bool
	TempDir         string
	UseZipFast      bool
	GigafileChunkMB int
	GigafileWorkers int
	MultiMode       string
}

// MergeRenewSettings merges a renewal request's general preferences into cur
// while preserving unrelated settings and MEGA session state.
func MergeRenewSettings(cur store.Settings, patch RenewSettingsPatch) store.Settings {
	cur.RememberProxy = true
	cur.Proxy = strings.TrimSpace(patch.Proxy)
	cur.Timeout = patch.Timeout
	cur.Verify = patch.Verify
	cur.KeepTemp = patch.KeepTemp
	cur.TempDir = strings.TrimSpace(patch.TempDir)
	cur.TransferitUseZip = patch.UseZipFast
	cur.GigafileChunkMB = ClampGigafileChunkMB(patch.GigafileChunkMB)
	cur.GigafileWorkers = ClampGigafileWorkers(patch.GigafileWorkers)
	if patch.MultiMode == MultiModeSeparate || patch.MultiMode == MultiModeMatomete {
		cur.GigafileMultiMode = patch.MultiMode
	}
	return cur
}
