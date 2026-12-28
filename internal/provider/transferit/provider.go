package transferit

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

// Provider implements provider.Provider for transfer.it links.
type Provider struct{}

func New() *Provider { return &Provider{} }

func (p *Provider) Name() string { return PlatformName }

func (p *Provider) MatchURL(rawURL string) bool {
	return URLPattern.MatchString(strings.TrimSpace(rawURL))
}

func (p *Provider) FetchConfig(ctx context.Context, client *http.Client) provider.PlatformConfig {
	return provider.PlatformConfig{
		Platform:      PlatformName,
		Lifetimes:     append([]int(nil), GuestLifetimes...),
		LifetimesLive: true,
	}
}

func extractHandle(rawURL string) (string, error) {
	m := URLPattern.FindStringSubmatch(strings.TrimSpace(rawURL))
	if len(m) < 2 {
		return "", fmt.Errorf("无效的 transfer.it 链接: %s", rawURL)
	}
	return m[1], nil
}

// Peek uses the anonymous xi mode (without x= query param) to inspect metadata
// and password protection BEFORE asking the user for a password.
func (p *Provider) Peek(ctx context.Context, client *http.Client, rawURL string) (*provider.SourceHandle, error) {
	xh, err := extractHandle(rawURL)
	if err != nil {
		return nil, err
	}
	api := NewAPI(client, "")
	meta, err := api.FetchTransferMeta(ctx, xh)
	if err != nil {
		return nil, err
	}
	return &provider.SourceHandle{
		Platform:    PlatformName,
		OriginalURL: fmt.Sprintf("https://transfer.it/t/%s", xh),
		PageURL:     fmt.Sprintf("https://transfer.it/t/%s", xh),
		Handle:      xh,
		Title:       meta.Title,
		Message:     meta.Message,
		HasPassword: meta.HasPassword,
		TotalBytes:  meta.TotalBytes,
		FileCount:   meta.FileCount,
		FolderCount: meta.FolderCount,
		HasZip:      meta.ZipHandle != "",
		ZipHandle:   meta.ZipHandle,
		ZipProgress: meta.ZipProgress,
	}, nil
}

func (p *Provider) ListFiles(ctx context.Context, client *http.Client, src *provider.SourceHandle, password string, logf func(string)) (*provider.SourceHandle, error) {
	xh := src.Handle
	if xh == "" {
		var err error
		xh, err = extractHandle(src.OriginalURL)
		if err != nil {
			return nil, err
		}
		src.Handle = xh
	}
	pwToken := ""
	if strings.TrimSpace(password) != "" {
		var err error
		pwToken, err = DeriveTransferPassword(xh, password)
		if err != nil {
			return nil, err
		}
	}
	api := NewAPI(client, "")
	nodes, err := api.ListNodes(ctx, xh, pwToken)
	if err != nil {
		return nil, err
	}
	files, folders, err := buildNodeTree(nodes)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 && len(folders) == 0 {
		return nil, fmt.Errorf("transfer.it 链接中没有找到任何文件或文件夹")
	}
	src.Files = files
	src.Folders = folders
	src.FileCount = len(files)
	src.FolderCount = len(folders)
	return src, nil
}

func (p *Provider) Download(ctx context.Context, client *http.Client, src *provider.SourceHandle, workDir string, opts provider.DownloadOptions) ([]provider.LocalItem, error) {
	logf := opts.Log
	if logf == nil {
		logf = func(string) {}
	}
	pwToken := ""
	if strings.TrimSpace(opts.Password) != "" {
		var err error
		pwToken, err = DeriveTransferPassword(src.Handle, opts.Password)
		if err != nil {
			return nil, err
		}
	}

	contentRoot := filepath.Join(workDir, "content")
	if err := os.MkdirAll(contentRoot, 0o755); err != nil {
		return nil, err
	}

	// Recreate folder hierarchy including empty folders.
	for _, fld := range src.Folders {
		dstDir, err := httpclient.SafeJoin(contentRoot, fld)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return nil, err
		}
	}

	// Compute collision-free safe target paths (case-insensitive dedupe).
	deduper := httpclient.NewNameDeduper()
	targetPaths := make([]string, len(src.Files))
	for i, fi := range src.Files {
		dirRel := parentDirOfRel(fi.RelPath)
		uniqueName, renamed := deduper.Unique(strings.ToLower(dirRel), path.Base(fi.RelPath))
		if renamed {
			logf(fmt.Sprintf("  提示: 检测到重名文件，已调整为 %s", uniqueName))
		}
		safeRel := uniqueName
		if dirRel != "" {
			safeRel = dirRel + "/" + uniqueName
		}
		fullPath, err := httpclient.SafeJoin(contentRoot, safeRel)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			return nil, err
		}
		targetPaths[i] = fullPath
	}

	api := NewAPI(client, "")

	// Optional server-side ZIP Range fast path for multi-file transfers.
	zipOK, zipErr := tryZipFastDownload(ctx, client, api, src, pwToken, targetPaths, opts)
	if zipErr != nil {
		return nil, zipErr
	}
	if !zipOK {
		// Batch fetch download URLs for all files missing or failing local MAC check.
		var needIdx []int
		var needHandles []string
		for idx, fi := range src.Files {
			if ok, _ := verifyFileMAC(targetPaths[idx], fi.Key, fi.Size); ok {
				if opts.OnFileState != nil {
					opts.OnFileState(idx, fi.Name, "downloaded", "复用缓存")
				}
				logf(fmt.Sprintf("\n[%d/%d] 复用完整本地文件: %s (%s)", idx+1, len(src.Files), fi.RelPath, fi.SizeStr))
				continue
			}
			needIdx = append(needIdx, idx)
			needHandles = append(needHandles, fi.ID)
		}

		if len(needHandles) > 0 {
			dlURLs, _, err := api.GetDownloadURLsBatch(ctx, needHandles, src.Handle, pwToken)
			if err != nil {
				return nil, fmt.Errorf("获取下载地址失败: %w", err)
			}
			for pos, idx := range needIdx {
				fi := src.Files[idx]
				logf(fmt.Sprintf("\n[%d/%d] 下载 %s (%s)", idx+1, len(src.Files), fi.RelPath, fi.SizeStr))
				if opts.OnFileState != nil {
					opts.OnFileState(idx, fi.Name, "downloading", "下载中")
				}
				if err := streamToVerifiedFile(ctx, client, dlURLs[pos], fi.Key, targetPaths[idx], fi.Size, fi.Name, true, opts.OnProgress); err != nil {
					if opts.OnFileState != nil {
						opts.OnFileState(idx, fi.Name, "error", "下载失败")
					}
					return nil, fmt.Errorf("下载 %s 失败: %w", fi.RelPath, err)
				}
				if opts.OnFileState != nil {
					opts.OnFileState(idx, fi.Name, "downloaded", "已下载")
				}
				logf(fmt.Sprintf("  -> CBC-MAC 校验通过: %s", fi.RelPath))
			}
		}
	}

	items := make([]provider.LocalItem, len(src.Files))
	for i, fi := range src.Files {
		items[i] = provider.LocalItem{
			Index:     i,
			LocalPath: targetPaths[i],
			Name:      fi.Name,
			RelPath:   fi.RelPath,
			Size:      fi.Size,
			SizeStr:   fi.SizeStr,
		}
	}
	return items, nil
}

func (p *Provider) Upload(ctx context.Context, client *http.Client, items []provider.LocalItem, folders []string, opts provider.UploadOptions) (*provider.RenewOutcome, error) {
	logf := opts.Log
	if logf == nil {
		logf = func(string) {}
	}

	var sid string
	var err error
	if opts.UseAccount && opts.MegaSession != "" {
		sid = opts.MegaSession
		logf(fmt.Sprintf("使用已保存 MEGA 账号会话 (%s)", opts.MegaEmail))
	} else {
		logf("正在创建 transfer.it 匿名访客会话...")
		sid, _, err = CreateGuestSession(ctx, client)
		if err != nil {
			return nil, err
		}
	}

	api := NewAPI(client, sid)
	xh, rootHandle, _, err := api.createTransfer(ctx, opts.Title)
	if err != nil {
		return nil, err
	}

	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			logf("正在清理未完成的 transfer.it 容器...")
			api.deleteTransfer(ctx, xh)
		}
	}()

	// Recreate folder hierarchy (including empty folders).
	folderCache := make(map[string]string)
	for _, fld := range folders {
		if _, err := ensureParentFolders(ctx, api, rootHandle, fld, folderCache); err != nil {
			return nil, err
		}
	}

	for idx, it := range items {
		logf(fmt.Sprintf("\n[%d/%d] 加密上传 %s (%s)", idx+1, len(items), it.RelPath, httpclient.BytesToSizeStr(it.Size)))
		if opts.OnFileState != nil {
			opts.OnFileState(idx, it.Name, "uploading", "加密上传")
		}
		parentHandle, err := ensureParentFolders(ctx, api, rootHandle, parentDirOfRel(it.RelPath), folderCache)
		if err != nil {
			return nil, err
		}
		compHandle, fullKey, err := uploadSingleFile(ctx, client, api, it, opts.OnProgress, logf)
		if err != nil {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, it.Name, "error", "上传失败")
			}
			return nil, fmt.Errorf("上传 %s 失败: %w", it.RelPath, err)
		}
		if err := api.attachFile(ctx, parentHandle, compHandle, it.Name, fullKey); err != nil {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, it.Name, "error", "挂载失败")
			}
			return nil, err
		}
		if opts.OnFileState != nil {
			opts.OnFileState(idx, it.Name, "done", "✓ 已上传")
		}
	}

	// Preserve title & message; do NOT auto-inherit old password.
	if err := api.setTransferMeta(ctx, xh, opts.Title, opts.Message, opts.NewPassword, opts.Lifetime); err != nil {
		return nil, err
	}
	if err := api.closeTransfer(ctx, xh); err != nil {
		return nil, err
	}
	cleanupOnErr = false

	return &provider.RenewOutcome{
		Platform:   PlatformName,
		Title:      opts.Title,
		Lifetime:   opts.Lifetime,
		TransferID: xh,
		Items:      []store.RenewedItem{buildOutcomeItem(xh, opts.Title, items)},
	}, nil
}

func (p *Provider) Verify(ctx context.Context, client *http.Client, outcome *provider.RenewOutcome, items []provider.LocalItem, logf func(string)) error {
	if logf == nil {
		logf = func(string) {}
	}
	if outcome.TransferID == "" {
		return fmt.Errorf("缺少 transfer handle，无法校验")
	}
	api := NewAPI(client, "")
	meta, err := api.FetchTransferMeta(ctx, outcome.TransferID)
	if err != nil {
		return fmt.Errorf("校验新链接元数据失败: %w", err)
	}
	var expectedTotal int64
	for _, it := range items {
		expectedTotal += it.Size
	}
	if meta.FileCount != len(items) || meta.TotalBytes != expectedTotal {
		return fmt.Errorf("校验不一致: 期望 %d 个文件/%d 字节，远端为 %d 个文件/%d 字节",
			len(items), expectedTotal, meta.FileCount, meta.TotalBytes)
	}
	logf(fmt.Sprintf("  校验通过: %d 个文件，共 %s", meta.FileCount, httpclient.BytesToSizeStr(meta.TotalBytes)))
	return nil
}
