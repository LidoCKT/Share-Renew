package transferit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
)

const dlBufSize = 1024 * 1024

func verifyFileMAC(filePath string, key []byte, expectedSize int64) (bool, error) {
	stat, err := os.Stat(filePath)
	if err != nil {
		return false, err
	}
	if stat.Size() != expectedSize {
		return false, nil
	}
	if expectedSize == 0 {
		return true, nil
	}
	aesKey, nonce, wantCS, err := FileKeyParts(key)
	if err != nil {
		return false, err
	}
	mac, err := NewMegaMAC(aesKey, nonce)
	if err != nil {
		return false, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := io.Copy(mac, f); err != nil {
		return false, err
	}
	got := mac.Sum()
	return bytes.Equal(got[:], wantCS), nil
}

func streamToVerifiedFile(
	ctx context.Context,
	client *http.Client,
	dlURL string,
	key []byte,
	destPath string,
	expectedSize int64,
	label string,
	resumable bool,
	onProgress provider.ProgressFunc,
) error {
	if expectedSize == 0 {
		f, err := os.Create(destPath)
		if err != nil {
			return err
		}
		_ = f.Close()
		if onProgress != nil {
			onProgress("download", label, 0, 0)
		}
		return nil
	}

	aesKey, nonce, wantCS, err := FileKeyParts(key)
	if err != nil {
		return err
	}
	partPath := destPath + ".part"

	var startOff int64
	if resumable {
		if st, err := os.Stat(partPath); err == nil && !st.IsDir() {
			if st.Size() > 0 && st.Size() < expectedSize {
				startOff = st.Size()
			} else if st.Size() >= expectedSize {
				if ok, _ := verifyFileMAC(partPath, key, expectedSize); ok {
					return os.Rename(partPath, destPath)
				}
				_ = os.Remove(partPath)
			}
		}
	} else {
		_ = os.Remove(partPath)
	}

	const maxAttempts = 5
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
		if err != nil {
			return err
		}
		if startOff > 0 && startOff < expectedSize {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", startOff))
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			if resp.StatusCode == http.StatusOK && startOff > 0 {
				// Server ignored Range; restart from 0.
				startOff = 0
			}
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
				lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
				_ = resp.Body.Close()
			} else {
				flags := os.O_CREATE | os.O_WRONLY
				if startOff == 0 {
					flags |= os.O_TRUNC
				} else {
					flags |= os.O_APPEND
				}
				f, openErr := os.OpenFile(partPath, flags, 0o644)
				if openErr != nil {
					_ = resp.Body.Close()
					return openErr
				}
				buf := make([]byte, dlBufSize)
				cur := startOff
				var streamErr error
				for {
					if ctx.Err() != nil {
						streamErr = ctx.Err()
						break
					}
					n, re := resp.Body.Read(buf)
					if n > 0 {
						if _, we := f.Write(buf[:n]); we != nil {
							streamErr = we
							break
						}
						cur += int64(n)
						if onProgress != nil {
							onProgress("download", label, cur, expectedSize)
						}
					}
					if re == io.EOF {
						break
					}
					if re != nil {
						streamErr = re
						break
					}
				}
				_ = f.Close()
				_ = resp.Body.Close()

				if streamErr == nil {
					if cur != expectedSize {
						lastErr = fmt.Errorf("下载不完整: 期望 %d 字节，实际 %d 字节", expectedSize, cur)
						startOff = cur
						if startOff >= expectedSize {
							startOff = 0
							_ = os.Remove(partPath)
						}
					} else {
						mac, err := NewMegaMAC(aesKey, nonce)
						if err != nil {
							return err
						}
						vf, err := os.Open(partPath)
						if err != nil {
							return err
						}
						_, copyErr := io.Copy(mac, vf)
						_ = vf.Close()
						if copyErr != nil {
							return copyErr
						}
						got := mac.Sum()
						if !bytes.Equal(got[:], wantCS) {
							_ = os.Remove(partPath)
							return fmt.Errorf("CBC-MAC 校验失败（文件可能损坏）: %s", label)
						}
						return os.Rename(partPath, destPath)
					}
				} else {
					lastErr = streamErr
					startOff = cur
					if ctx.Err() != nil {
						return ctx.Err()
					}
				}
			}
		}

		if attempt < maxAttempts-1 {
			wait := time.Duration(1<<attempt) * time.Second
			if wait > 10*time.Second {
				wait = 10 * time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return lastErr
}

// buildNodeTree converts flat MEGA nodes into sorted folder list and RemoteFile entries.
func buildNodeTree(nodes []rawNode) ([]provider.RemoteFile, []string, error) {
	byID := make(map[string]rawNode, len(nodes))
	rootID := ""
	for _, n := range nodes {
		byID[n.H] = n
		if n.T == 1 && n.P == "" {
			rootID = n.H
		}
	}

	// Decrypt names iteratively from root downward using each node's own key.
	names := make(map[string]string, len(nodes))
	for _, n := range nodes {
		rawKey, err := b64Decode(n.K)
		if err != nil {
			continue
		}
		var aesKey []byte
		if n.T == 1 && len(rawKey) == 16 {
			aesKey = rawKey
		} else if n.T == 0 && len(rawKey) == 32 {
			aesKey, _, _, err = FileKeyParts(rawKey)
			if err != nil {
				continue
			}
		} else {
			continue
		}
		attrs, err := DecryptAttrs(aesKey, n.A)
		if err != nil {
			continue
		}
		if name, ok := attrs["n"].(string); ok && name != "" {
			names[n.H] = name
		}
	}

	relPathFor := func(id string) string {
		var parts []string
		cur := id
		seen := map[string]bool{}
		for cur != "" && cur != rootID && !seen[cur] {
			seen[cur] = true
			n, ok := byID[cur]
			if !ok {
				break
			}
			nm := names[cur]
			if nm == "" {
				nm = cur
			}
			parts = append(parts, nm)
			cur = n.P
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		return path.Join(parts...)
	}

	var folders []string
	var files []provider.RemoteFile
	for _, n := range nodes {
		if n.H == rootID {
			continue
		}
		rel := relPathFor(n.H)
		if n.T == 1 {
			if rel != "" && rel != "." {
				folders = append(folders, rel)
			}
			continue
		}
		if n.T != 0 {
			continue
		}
		rawKey, err := b64Decode(n.K)
		if err != nil || len(rawKey) != 32 {
			return nil, nil, fmt.Errorf("文件节点 %s 密钥无效", n.H)
		}
		nm := names[n.H]
		if nm == "" {
			nm = n.H
		}
		if rel == "" || rel == "." {
			rel = nm
		}
		files = append(files, provider.RemoteFile{
			Index:   len(files),
			ID:      n.H,
			Name:    nm,
			RelPath: rel,
			Size:    n.S,
			SizeStr: httpclient.BytesToSizeStr(n.S),
			Key:     rawKey,
			IsEmpty: n.S == 0,
		})
	}
	return files, folders, nil
}

// tryZipFastDownload attempts to pull multiple files via transfer.it's server-packed ZIP using Range requests.
func tryZipFastDownload(
	ctx context.Context,
	client *http.Client,
	api *API,
	src *provider.SourceHandle,
	pwToken string,
	targetPaths []string,
	opts provider.DownloadOptions,
) (bool, error) {
	if !opts.UseZipFast || !src.HasZip || src.ZipHandle == "" || len(src.Files) <= 1 {
		return false, nil
	}
	logf := opts.Log
	if logf == nil {
		logf = func(string) {}
	}
	zipURL, zipSize, err := api.GetDownloadURL(ctx, src.ZipHandle, src.Handle, pwToken)
	if err != nil || zipSize <= 0 {
		return false, nil
	}
	entries, err := readZipEntries(ctx, client, zipURL, zipSize)
	if err != nil || len(entries) == 0 {
		return false, nil
	}

	entryByRel := make(map[string]zipEntry, len(entries))
	for _, e := range entries {
		norm := strings.ToLower(strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(e.RelPath, "\\", "/")), "/"))
		entryByRel[norm] = e
	}

	logf(fmt.Sprintf("启用服务端预打包 ZIP Range 快速下载（共 %d 个条目）", len(entries)))
	for idx, fi := range src.Files {
		destPath := targetPaths[idx]
		if ok, _ := verifyFileMAC(destPath, fi.Key, fi.Size); ok {
			if opts.OnFileState != nil {
				opts.OnFileState(idx, fi.Name, "downloaded", "复用缓存")
			}
			logf(fmt.Sprintf("  [%d/%d] 复用完整本地文件: %s", idx+1, len(src.Files), fi.RelPath))
			continue
		}
		norm := strings.ToLower(strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(fi.RelPath, "\\", "/")), "/"))
		entry, found := entryByRel[norm]
		if !found || int64(entry.UncompSize) != fi.Size {
			logf(fmt.Sprintf("  ZIP 条目未匹配 %s，回退逐文件下载", fi.RelPath))
			return false, nil
		}
		if opts.OnFileState != nil {
			opts.OnFileState(idx, fi.Name, "downloading", "ZIP 下载")
		}
		stream, err := openZipEntryStream(ctx, client, zipURL, entry)
		if err != nil {
			logf(fmt.Sprintf("  ZIP Range 打开失败 (%v)，回退逐文件下载", err))
			return false, nil
		}
		partPath := destPath + ".part"
		f, err := os.Create(partPath)
		if err != nil {
			_ = stream.Close()
			return false, err
		}
		var mac *MegaMAC
		if fi.Size > 0 {
			aesKey, nonce, _, kErr := FileKeyParts(fi.Key)
			if kErr != nil {
				_ = f.Close()
				_ = stream.Close()
				return false, nil
			}
			mac, _ = NewMegaMAC(aesKey, nonce)
		}
		buf := make([]byte, dlBufSize)
		var written int64
		var readErr error
		for {
			if ctx.Err() != nil {
				readErr = ctx.Err()
				break
			}
			n, re := stream.Read(buf)
			if n > 0 {
				if _, we := f.Write(buf[:n]); we != nil {
					readErr = we
					break
				}
				if mac != nil {
					_, _ = mac.Write(buf[:n])
				}
				written += int64(n)
				if opts.OnProgress != nil {
					opts.OnProgress("download", fi.Name, written, fi.Size)
				}
			}
			if re == io.EOF {
				break
			}
			if re != nil {
				readErr = re
				break
			}
		}
		_ = f.Close()
		_ = stream.Close()
		if readErr != nil || written != fi.Size {
			_ = os.Remove(partPath)
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			logf(fmt.Sprintf("  ZIP 读取中断 (%s)，回退逐文件下载", fi.RelPath))
			return false, nil
		}
		if fi.Size > 0 && mac != nil {
			_, _, wantCS, _ := FileKeyParts(fi.Key)
			got := mac.Sum()
			if !bytes.Equal(got[:], wantCS) {
				_ = os.Remove(partPath)
				logf(fmt.Sprintf("  ZIP 条目校验不匹配 (%s)，回退逐文件下载", fi.RelPath))
				return false, nil
			}
		}
		if err := os.Rename(partPath, destPath); err != nil {
			return false, err
		}
		if opts.OnFileState != nil {
			opts.OnFileState(idx, fi.Name, "downloaded", "已下载")
		}
	}
	return true, nil
}
