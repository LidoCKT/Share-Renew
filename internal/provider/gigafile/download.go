package gigafile

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/provider"
)

func validateDownloadResponse(resp *http.Response, fallbackName string) (string, int64, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", -1, fmt.Errorf("返回 HTTP %d", resp.StatusCode)
	}
	cd := resp.Header.Get("Content-Disposition")
	dispType := ""
	if cd != "" {
		if dt, _, err := mime.ParseMediaType(cd); err == nil {
			dispType = strings.ToLower(dt)
		} else {
			dispType = strings.ToLower(strings.TrimSpace(strings.SplitN(cd, ";", 2)[0]))
		}
	}
	mediaType := ""
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if mt, _, err := mime.ParseMediaType(ct); err == nil {
			mediaType = strings.ToLower(mt)
		} else {
			mediaType = strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
		}
	}
	if dispType != "attachment" && (strings.HasPrefix(mediaType, "text/") || mediaType == "application/json") {
		return "", -1, fmt.Errorf("疑似返回了错误网页或异常响应 (%s)，可能密码错误、链接已过期或触发限流", mediaType)
	}

	var expectedSize int64 = -1
	if cl := strings.TrimSpace(resp.Header.Get("Content-Length")); cl != "" {
		if parsed, parseErr := strconv.ParseInt(cl, 10, 64); parseErr == nil && parsed >= 0 {
			expectedSize = parsed
		}
	}

	realName := ParseContentDispositionFilename(cd)
	if realName == "" {
		if expectedSize < 0 && cd == "" {
			return "", -1, fmt.Errorf("响应缺少 Content-Length 与 Content-Disposition，疑似异常响应")
		}
		return "", -1, fmt.Errorf("响应缺少有效的 Content-Disposition 文件名，疑似异常响应")
	}
	return realName, expectedSize, nil
}

func probeRemoteFile(ctx context.Context, client *http.Client, pageURL, fileID, key, fallbackName string) (string, int64, error) {
	dlURL, err := BuildDownloadURL(pageURL, fileID, key)
	if err != nil {
		return "", -1, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", -1, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", -1, err
	}
	_ = resp.Body.Close()
	realName, expectedSize, err := validateDownloadResponse(resp, fallbackName)
	if err != nil {
		return "", -1, fmt.Errorf("探测失败: %w", err)
	}
	return realName, expectedSize, nil
}

func downloadOneFile(
	ctx context.Context,
	client *http.Client,
	pageURL, fileID, key, destPath, fallbackName string,
	onProgress provider.ProgressFunc,
) (string, int64, error) {
	dlURL, err := BuildDownloadURL(pageURL, fileID, key)
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("下载请求失败: %w", err)
	}
	defer resp.Body.Close()

	realName, expectedSize, err := validateDownloadResponse(resp, fallbackName)
	if err != nil {
		return "", 0, fmt.Errorf("下载失败: %w", err)
	}
	if realName == "" {
		realName = filepath.Base(destPath)
	}

	tempPath := destPath + ".dl"
	f, err := os.Create(tempPath)
	if err != nil {
		return "", 0, fmt.Errorf("创建临时文件失败: %w", err)
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tempPath)
	}

	buf := make([]byte, ChunkCopySize)
	var written int64
	for {
		if ctx.Err() != nil {
			cleanup()
			return "", 0, ctx.Err()
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			wn, writeErr := f.Write(buf[:n])
			if writeErr != nil {
				cleanup()
				return "", 0, fmt.Errorf("写入临时文件失败: %w", writeErr)
			}
			written += int64(wn)
			if onProgress != nil {
				onProgress("download", realName, written, expectedSize)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			cleanup()
			return "", 0, fmt.Errorf("读取下载流失败: %w", readErr)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tempPath)
		return "", 0, err
	}
	if expectedSize >= 0 && written != expectedSize {
		_ = os.Remove(tempPath)
		return "", 0, fmt.Errorf("下载不完整: 期望 %d 字节，实际 %d 字节", expectedSize, written)
	}
	if err := os.Rename(tempPath, destPath); err != nil {
		_ = os.Remove(tempPath)
		return "", 0, err
	}
	return realName, written, nil
}
