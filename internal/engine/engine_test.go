package engine

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

type fakeProvider struct {
	name string

	downloadFn func(ctx context.Context, client *http.Client, src *provider.SourceHandle, workDir string, opts provider.DownloadOptions) ([]provider.LocalItem, error)
	uploadFn   func(ctx context.Context, client *http.Client, items []provider.LocalItem, folders []string, opts provider.UploadOptions) (*provider.RenewOutcome, error)
	verifyFn   func(ctx context.Context, client *http.Client, outcome *provider.RenewOutcome, items []provider.LocalItem, log func(string)) error

	downloadCalled int
	uploadCalled   int
	verifyCalled   int
	lastWorkDir    string
	lastDLOpts     provider.DownloadOptions
	lastULOpts     provider.UploadOptions
	lastFolders    []string
}

func (f *fakeProvider) Name() string         { return f.name }
func (f *fakeProvider) MatchURL(string) bool { return false }
func (f *fakeProvider) FetchConfig(context.Context, *http.Client) provider.PlatformConfig {
	return provider.PlatformConfig{Platform: f.name}
}
func (f *fakeProvider) Peek(context.Context, *http.Client, string) (*provider.SourceHandle, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeProvider) ListFiles(context.Context, *http.Client, *provider.SourceHandle, string, func(string)) (*provider.SourceHandle, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeProvider) Download(ctx context.Context, client *http.Client, src *provider.SourceHandle, workDir string, opts provider.DownloadOptions) ([]provider.LocalItem, error) {
	f.downloadCalled++
	f.lastWorkDir = workDir
	f.lastDLOpts = opts
	if f.downloadFn != nil {
		return f.downloadFn(ctx, client, src, workDir, opts)
	}
	return []provider.LocalItem{{
		Index:     0,
		LocalPath: filepath.Join(workDir, "file.bin"),
		Name:      "file.bin",
		RelPath:   "file.bin",
		Size:      123,
		SizeStr:   "123 B",
	}}, nil
}
func (f *fakeProvider) Upload(ctx context.Context, client *http.Client, items []provider.LocalItem, folders []string, opts provider.UploadOptions) (*provider.RenewOutcome, error) {
	f.uploadCalled++
	f.lastFolders = append([]string(nil), folders...)
	f.lastULOpts = opts
	if f.uploadFn != nil {
		return f.uploadFn(ctx, client, items, folders, opts)
	}
	return &provider.RenewOutcome{
		Platform: f.name,
		Title:    opts.Title,
		Lifetime: opts.Lifetime,
		Items: []store.RenewedItem{{
			Name: "file.bin",
			Size: "123 B",
			URL:  "https://example.test/new",
		}},
	}, nil
}
func (f *fakeProvider) Verify(ctx context.Context, client *http.Client, outcome *provider.RenewOutcome, items []provider.LocalItem, log func(string)) error {
	f.verifyCalled++
	if f.verifyFn != nil {
		return f.verifyFn(ctx, client, outcome, items, log)
	}
	return nil
}

func testSource(pageURL string) *provider.SourceHandle {
	return &provider.SourceHandle{
		Platform:    "fake-src",
		OriginalURL: pageURL,
		PageURL:     pageURL,
		Files:       []provider.RemoteFile{{Name: "file.bin", RelPath: "file.bin", Size: 123, SizeStr: "123 B"}},
		Folders:     []string{"sub"},
	}
}

func TestRun_SuccessAndCleanup(t *testing.T) {
	base := t.TempDir()
	fp := &fakeProvider{name: "fake"}
	var logs []string

	outcome, tempDir, err := Run(context.Background(), Options{
		SrcProvider: fp,
		Source:      testSource("https://example.test/1"),
		Password:    "pw",
		UseZipFast:  true,
		UploadOptions: provider.UploadOptions{
			Title:    "My Title",
			Lifetime: 30,
		},
		Verify:   true,
		KeepTemp: false,
		TempBase: base,
		Log: func(msg string) {
			logs = append(logs, msg)
		},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	expectedDir := filepath.Join(base, httpclient.TempDirName)
	if tempDir != expectedDir {
		t.Fatalf("tempDir = %q, want %q", tempDir, expectedDir)
	}
	if _, statErr := os.Stat(tempDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected tempDir to be cleaned up, stat err = %v", statErr)
	}
	if fp.downloadCalled != 1 || fp.uploadCalled != 1 || fp.verifyCalled != 1 {
		t.Fatalf("call counts = dl:%d ul:%d vf:%d, want 1/1/1", fp.downloadCalled, fp.uploadCalled, fp.verifyCalled)
	}
	if fp.lastDLOpts.Password != "pw" || !fp.lastDLOpts.UseZipFast {
		t.Fatalf("unexpected download opts: %+v", fp.lastDLOpts)
	}
	if len(fp.lastFolders) != 1 || fp.lastFolders[0] != "sub" {
		t.Fatalf("unexpected folders: %v", fp.lastFolders)
	}
	if outcome == nil || len(outcome.Items) != 1 || outcome.Items[0].URL != "https://example.test/new" {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if len(logs) == 0 {
		t.Fatal("expected log messages")
	}
}

func TestRun_KeepTempAndSkipVerify(t *testing.T) {
	base := t.TempDir()
	fp := &fakeProvider{name: "fake"}

	_, tempDir, err := Run(context.Background(), Options{
		SrcProvider: fp,
		Source:      testSource("https://example.test/keep"),
		Verify:      false,
		KeepTemp:    true,
		TempBase:    base,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if fp.verifyCalled != 0 {
		t.Fatalf("verifyCalled = %d, want 0", fp.verifyCalled)
	}
	sessionBytes, err := os.ReadFile(filepath.Join(tempDir, "session.json"))
	if err != nil {
		t.Fatalf("expected session.json to remain: %v", err)
	}
	if got := string(sessionBytes); got != "fake|https://example.test/keep" {
		t.Fatalf("session.json = %q", got)
	}
}

func TestRun_CrossPlatformProviders(t *testing.T) {
	base := t.TempDir()
	srcP := &fakeProvider{name: "src-plat"}
	dstP := &fakeProvider{name: "dst-plat"}

	outcome, _, err := Run(context.Background(), Options{
		SrcProvider: srcP,
		DstProvider: dstP,
		Source:      testSource("https://example.test/cross"),
		Verify:      true,
		TempBase:    base,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if srcP.downloadCalled != 1 || srcP.uploadCalled != 0 || srcP.verifyCalled != 0 {
		t.Fatalf("src counts = dl:%d ul:%d vf:%d", srcP.downloadCalled, srcP.uploadCalled, srcP.verifyCalled)
	}
	if dstP.downloadCalled != 0 || dstP.uploadCalled != 1 || dstP.verifyCalled != 1 {
		t.Fatalf("dst counts = dl:%d ul:%d vf:%d", dstP.downloadCalled, dstP.uploadCalled, dstP.verifyCalled)
	}
	if outcome.Platform != "dst-plat" {
		t.Fatalf("outcome.Platform = %q, want dst-plat", outcome.Platform)
	}
}

func TestRun_StaleSessionCleansTempDir(t *testing.T) {
	base := t.TempDir()
	tempDir := filepath.Join(base, httpclient.TempDirName)
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleFile := filepath.Join(tempDir, "stale.txt")
	if err := os.WriteFile(staleFile, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "session.json"), []byte("fake|https://example.test/old"), 0o600); err != nil {
		t.Fatal(err)
	}

	fp := &fakeProvider{name: "fake"}
	_, _, err := Run(context.Background(), Options{
		SrcProvider: fp,
		Source:      testSource("https://example.test/new"),
		KeepTemp:    true,
		TempBase:    base,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if _, statErr := os.Stat(staleFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale file to be removed, stat err = %v", statErr)
	}
	sessionBytes, err := os.ReadFile(filepath.Join(tempDir, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sessionBytes) != "fake|https://example.test/new" {
		t.Fatalf("session.json = %q", string(sessionBytes))
	}
}

func TestRun_ErrorPaths(t *testing.T) {
	t.Run("download error skips upload and verify", func(t *testing.T) {
		fp := &fakeProvider{
			name: "fake",
			downloadFn: func(context.Context, *http.Client, *provider.SourceHandle, string, provider.DownloadOptions) ([]provider.LocalItem, error) {
				return nil, errors.New("boom-dl")
			},
		}
		_, _, err := Run(context.Background(), Options{
			SrcProvider: fp,
			Source:      testSource("https://example.test/dlerr"),
			Verify:      true,
			TempBase:    t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "boom-dl") {
			t.Fatalf("err = %v, want boom-dl", err)
		}
		if fp.uploadCalled != 0 || fp.verifyCalled != 0 {
			t.Fatalf("upload/verify should not be called: ul=%d vf=%d", fp.uploadCalled, fp.verifyCalled)
		}
	})

	t.Run("upload error skips verify", func(t *testing.T) {
		fp := &fakeProvider{
			name: "fake",
			uploadFn: func(context.Context, *http.Client, []provider.LocalItem, []string, provider.UploadOptions) (*provider.RenewOutcome, error) {
				return nil, errors.New("boom-ul")
			},
		}
		_, _, err := Run(context.Background(), Options{
			SrcProvider: fp,
			Source:      testSource("https://example.test/ulerr"),
			Verify:      true,
			TempBase:    t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "boom-ul") {
			t.Fatalf("err = %v, want boom-ul", err)
		}
		if fp.verifyCalled != 0 {
			t.Fatalf("verify should not be called: vf=%d", fp.verifyCalled)
		}
	})

	t.Run("verify error retains temp dir", func(t *testing.T) {
		fp := &fakeProvider{
			name: "fake",
			verifyFn: func(context.Context, *http.Client, *provider.RenewOutcome, []provider.LocalItem, func(string)) error {
				return errors.New("size mismatch")
			},
		}
		_, tempDir, err := Run(context.Background(), Options{
			SrcProvider: fp,
			Source:      testSource("https://example.test/vferr"),
			Verify:      true,
			KeepTemp:    false,
			TempBase:    t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "size mismatch") {
			t.Fatalf("err = %v, want size mismatch", err)
		}
		if _, statErr := os.Stat(tempDir); statErr != nil {
			t.Fatalf("expected tempDir to be retained on verify error: %v", statErr)
		}
	})
}

func TestRun_SaveHistory(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	fp := &fakeProvider{name: "fake"}
	_, _, err := Run(context.Background(), Options{
		SrcProvider: fp,
		Source:      testSource("https://example.test/hist"),
		UploadOptions: provider.UploadOptions{
			Title:    "Saved Title",
			Lifetime: 90,
		},
		SaveHistory: true,
		TempBase:    t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	hist := store.LoadHistory()
	if len(hist) != 1 {
		t.Fatalf("len(hist) = %d, want 1", len(hist))
	}
	if hist[0].Platform != "fake" || hist[0].Title != "Saved Title" || hist[0].OriginalURL != "https://example.test/hist" || hist[0].Lifetime != 90 {
		t.Fatalf("unexpected history entry: %+v", hist[0])
	}
}

func TestDefaultTempBase(t *testing.T) {
	got := DefaultTempBase()
	if strings.TrimSpace(got) == "" {
		t.Fatal("DefaultTempBase returned empty string")
	}
}
