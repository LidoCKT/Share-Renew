package gigafile

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

// Provider implements provider.Provider for gigafile.nu and gigafile.jp.
type Provider struct{}

func New() *Provider { return &Provider{} }

func (p *Provider) Name() string { return PlatformName }

func (p *Provider) MatchURL(rawURL string) bool {
	return URLPattern.MatchString(rawURL)
}

func (p *Provider) FetchConfig(ctx context.Context, client *http.Client) provider.PlatformConfig {
	cfg := FetchSiteConfig(ctx, client)
	return provider.PlatformConfig{
		Platform:      PlatformName,
		Server:        cfg.Server,
		Lifetimes:     cfg.Lifetimes,
		LifetimesLive: cfg.LifetimesLive,
	}
}

func (p *Provider) Peek(ctx context.Context, client *http.Client, rawURL string) (*provider.SourceHandle, error) {
	files, finalURL, err := parsePage(ctx, client, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return &provider.SourceHandle{
		Platform:    PlatformName,
		OriginalURL: rawURL,
		PageURL:     finalURL,
		FileCount:   len(files),
		Files:       files,
	}, nil
}

func (p *Provider) ListFiles(ctx context.Context, client *http.Client, src *provider.SourceHandle, password string, logf func(string)) (*provider.SourceHandle, error) {
	files, finalURL, err := parsePage(ctx, client, src.OriginalURL, logf)
	if err != nil {
		return nil, err
	}
	src.PageURL = finalURL
	src.Files = files
	src.FileCount = len(files)
	return src, nil
}

func (p *Provider) Download(ctx context.Context, client *http.Client, src *provider.SourceHandle, workDir string, opts provider.DownloadOptions) ([]provider.LocalItem, error) {
	logf := opts.Log
	if logf == nil {
		logf = func(string) {}
	}
	items := make([]provider.LocalItem, 0, len(src.Files))

	for idx, fi := range src.Files {
		logf(fmt.Sprintf("\n[%d/%d] %s (%s)", idx+1, len(src.Files), fi.Name, fi.SizeStr))
		itemDir := filepath.Join(workDir, fmt.Sprintf("%02d", idx+1))
		if err := os.MkdirAll(itemDir, 0o755); err != nil {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, fi.Name, "error", "创建目录失败")
			}
			return nil, fmt.Errorf("创建子目录失败: %w", err)
		}

		// Reuse existing complete file if filename and exact Content-Length match.
		hasExisting := false
		if entries, err := os.ReadDir(itemDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && e.Name() != "_downloading.tmp" {
					hasExisting = true
					break
				}
			}
		}
		if hasExisting {
			if probeName, probeSize, probeErr := probeRemoteFile(ctx, client, src.PageURL, fi.ID, opts.Password, fi.Name); probeErr == nil && probeSize > 0 {
				safe := httpclient.SanitizeFilename(probeName)
				candidate := filepath.Join(itemDir, safe)
				if stat, statErr := os.Stat(candidate); statErr == nil && !stat.IsDir() && stat.Size() == probeSize {
					items = append(items, provider.LocalItem{
						Index:     idx,
						LocalPath: candidate,
						Name:      probeName,
						RelPath:   probeName,
						Size:      stat.Size(),
						SizeStr:   fi.SizeStr,
					})
					if opts.OnFileState != nil {
						opts.OnFileState(idx, probeName, "downloaded", "复用缓存")
					}
					logf(fmt.Sprintf("  -> 发现完整本地临时文件，跳过下载直接上传: %s (%s)", probeName, httpclient.BytesToSizeStr(stat.Size())))
					continue
				}
			}
		}

		if opts.OnFileState != nil {
			opts.OnFileState(idx, fi.Name, "downloading", "下载中")
		}
		tmpDest := filepath.Join(itemDir, "_downloading.tmp")
		realName, localSize, err := downloadOneFile(ctx, client, src.PageURL, fi.ID, opts.Password, tmpDest, fi.Name, opts.OnProgress)
		if err != nil {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, fi.Name, "error", "下载失败")
			}
			return nil, fmt.Errorf("下载 %s 失败: %w", fi.Name, err)
		}
		safe := httpclient.SanitizeFilename(realName)
		finalDest := filepath.Join(itemDir, safe)
		if err := os.Rename(tmpDest, finalDest); err != nil {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, realName, "error", "保存失败")
			}
			return nil, err
		}
		items = append(items, provider.LocalItem{
			Index:     idx,
			LocalPath: finalDest,
			Name:      realName,
			RelPath:   realName,
			Size:      localSize,
			SizeStr:   fi.SizeStr,
		})
		if opts.OnFileState != nil {
			opts.OnFileState(idx, realName, "downloaded", "已下载")
		}
		logf(fmt.Sprintf("  -> 真实文件名: %s (%s)", realName, httpclient.BytesToSizeStr(localSize)))
	}
	return items, nil
}

func (p *Provider) Upload(ctx context.Context, client *http.Client, items []provider.LocalItem, folders []string, opts provider.UploadOptions) (*provider.RenewOutcome, error) {
	logf := opts.Log
	if logf == nil {
		logf = func(string) {}
	}
	server := opts.Server
	if server == "" {
		server = FetchSiteConfig(ctx, client).Server
	}
	lifetime := opts.Lifetime
	if lifetime <= 0 {
		lifetime = httpclient.MaxInt(FallbackLifetimes)
	}
	multiMode := opts.MultiMode
	if multiMode == "" {
		multiMode = "matomete"
	}

	uploaded := make([]store.RenewedItem, 0, len(items))
	for idx, it := range items {
		logf(fmt.Sprintf("\n[%d/%d] 上传 %s", idx+1, len(items), it.Name))
		if opts.OnFileState != nil {
			opts.OnFileState(idx, it.Name, "uploading", "上传中")
		}
		workers := opts.Workers
		if workers < 1 {
			workers = UploadWorkers
		}
		chunkSize := opts.ChunkSize
		if chunkSize < 1 {
			chunkSize = UploadChunkSize
		}
		u := &uploader{
			filePath:   it.LocalPath,
			uploadName: it.Name,
			client:     client,
			lifetime:   lifetime,
			server:     server,
			workers:    workers,
			chunkSize:  chunkSize,
			logf:       logf,
			onProgress: opts.OnProgress,
		}
		res, err := u.upload(ctx)
		if err != nil {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, it.Name, "error", "上传失败")
			}
			return nil, fmt.Errorf("上传 %s 失败: %w", it.Name, err)
		}
		sizeLabel := it.SizeStr
		if sizeLabel == "" {
			sizeLabel = httpclient.BytesToSizeStr(it.Size)
		}
		uploaded = append(uploaded, store.RenewedItem{
			Name:   it.Name,
			Size:   sizeLabel,
			URL:    res.URL,
			DelKey: res.DelKey,
		})
	}

	out := &provider.RenewOutcome{
		Platform: PlatformName,
		Lifetime: lifetime,
		Items:    uploaded,
	}

	// Verify individual uploaded URLs BEFORE bundling into matomete?
	// Engine verifies after Upload; store individual URLs in Raw for verification if matomete is chosen.
	if len(items) > 1 && multiMode == "matomete" {
		logf("\n=== 打包成まとめ单链接 ===")
		urls := make([]string, len(uploaded))
		dks := make([]string, len(uploaded))
		for i, item := range uploaded {
			urls[i] = item.URL
			dks[i] = item.DelKey
		}
		mato, err := createMatomete(ctx, client, server, urls, dks, lifetime)
		if err != nil {
			logf(fmt.Sprintf("ERROR: 打包失败 (%v)，将返回各文件独立链接", err))
		} else {
			out.Items = []store.RenewedItem{{
				Name:   "まとめ(打包全部文件)",
				Size:   "",
				URL:    mato.URL,
				DelKey: mato.DelKey,
			}}
			out.Title = fmt.Sprintf("まとめ（%d 个文件）", len(items))
		}
	}
	return out, nil
}

func (p *Provider) Verify(ctx context.Context, client *http.Client, outcome *provider.RenewOutcome, items []provider.LocalItem, logf func(string)) error {
	if logf == nil {
		logf = func(string) {}
	}
	if len(outcome.Items) == 0 {
		return fmt.Errorf("无新链接可供校验")
	}
	// If matomete bundled, parse the matomete page and verify every child file's Content-Length.
	if len(outcome.Items) == 1 && len(items) > 1 {
		files, pageURL, err := parsePage(ctx, client, outcome.Items[0].URL, nil)
		if err != nil {
			return fmt.Errorf("无法解析新まとめ链接进行校验: %w", err)
		}
		if len(files) != len(items) {
			return fmt.Errorf("まとめ文件数不一致: 期望 %d，远端 %d", len(items), len(files))
		}
		for i, fi := range files {
			if err := verifySingleHeader(ctx, client, pageURL, fi.ID, items[i].Name, items[i].Size); err != nil {
				return fmt.Errorf("%s: %w", items[i].Name, err)
			}
			logf(fmt.Sprintf("  校验通过: %s (%s)", items[i].Name, httpclient.BytesToSizeStr(items[i].Size)))
		}
		return nil
	}

	for i, res := range outcome.Items {
		files, pageURL, err := parsePage(ctx, client, res.URL, nil)
		if err != nil || len(files) == 0 {
			return fmt.Errorf("无法解析新链接 (%s): %w", res.URL, err)
		}
		if err := verifySingleHeader(ctx, client, pageURL, files[0].ID, items[i].Name, items[i].Size); err != nil {
			return fmt.Errorf("%s: %w", items[i].Name, err)
		}
		logf(fmt.Sprintf("  校验通过: %s (%s)", items[i].Name, httpclient.BytesToSizeStr(items[i].Size)))
	}
	return nil
}

func verifySingleHeader(ctx context.Context, client *http.Client, pageURL, fileID, expectedName string, expectedSize int64) error {
	dlURL, err := BuildDownloadURL(pageURL, fileID, "")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("校验请求失败: %w", err)
	}
	_ = resp.Body.Close()
	_, remoteSize, err := validateDownloadResponse(resp, expectedName)
	if err != nil {
		return fmt.Errorf("校验失败: %w", err)
	}
	if remoteSize < 0 {
		return fmt.Errorf("响应缺少 Content-Length，无法校验大小")
	}
	if remoteSize != expectedSize {
		return fmt.Errorf("大小不一致: 期望 %d 字节，远端为 %d 字节", expectedSize, remoteSize)
	}
	return nil
}
