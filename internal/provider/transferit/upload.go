package transferit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

const (
	uploadPieceSize    = 2 * 1024 * 1024 // 2 MiB per piece (matches transferit-cli measured optimum)
	uploadWorkers      = 4
	maxStorageRetries  = 3
	maxTitleBytes      = 254
	maxMessageBytes    = 16384
)

func trimUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	runes := []rune(s)
	for len(runes) > 0 && len(string(runes)) > maxBytes {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

func (a *API) createTransfer(ctx context.Context, title string) (xh, rootHandle string, rootKey []byte, err error) {
	rootKey, err = randomBytes(16)
	if err != nil {
		return "", "", nil, err
	}
	if title == "" {
		title = time.Now().Format("2006-01-02 15:04")
	}
	title = trimUTF8Bytes(title, maxTitleBytes)
	encAttrs, err := EncryptAttrs(rootKey, map[string]any{
		"t": time.Now().Unix(),
		"n": title,
	})
	if err != nil {
		return "", "", nil, err
	}
	res, err := a.Call(ctx, []map[string]any{{
		"a":  "xn",
		"at": encAttrs,
		"k":  b64Encode(rootKey),
	}}, "", "")
	if err != nil || len(res) == 0 {
		return "", "", nil, fmt.Errorf("创建 transfer 失败: %w", err)
	}
	var code int
	if json.Unmarshal(res[0], &code) == nil {
		return "", "", nil, mapAPIError(code)
	}
	var handles []string
	if err := json.Unmarshal(res[0], &handles); err != nil || len(handles) < 2 {
		return "", "", nil, fmt.Errorf("解析 xn 响应失败: %s", string(res[0]))
	}
	return handles[0], handles[1], rootKey, nil
}

func (a *API) deleteTransfer(ctx context.Context, xh string) {
	if xh == "" {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = a.Call(dctx, []map[string]any{{
		"a":  "xd",
		"xh": xh,
	}}, "", "")
}

func (a *API) createFolder(ctx context.Context, parentHandle, name string) (string, error) {
	key, err := randomBytes(16)
	if err != nil {
		return "", err
	}
	encAttrs, err := EncryptAttrs(key, map[string]any{"n": name})
	if err != nil {
		return "", err
	}
	res, err := a.Call(ctx, []map[string]any{{
		"a": "xp",
		"v": 3,
		"t": parentHandle,
		"n": []map[string]any{{
			"h": "xxxxxxxx",
			"t": 1,
			"a": encAttrs,
			"k": b64Encode(key),
		}},
	}}, "", "")
	if err != nil || len(res) == 0 {
		return "", fmt.Errorf("创建文件夹 %q 失败: %w", name, err)
	}
	var code int
	if json.Unmarshal(res[0], &code) == nil {
		return "", mapAPIError(code)
	}
	var body struct {
		F []struct {
			H string `json:"h"`
		} `json:"f"`
	}
	if err := json.Unmarshal(res[0], &body); err != nil || len(body.F) == 0 {
		return "", fmt.Errorf("解析创建文件夹响应失败: %s", string(res[0]))
	}
	return body.F[0].H, nil
}

func (a *API) requestUploadURL(ctx context.Context, size int64) (string, error) {
	res, err := a.Call(ctx, []map[string]any{{
		"a":   "u",
		"s":   size,
		"ssl": 2,
	}}, "", "")
	if err != nil || len(res) == 0 {
		return "", fmt.Errorf("申请上传地址失败: %w", err)
	}
	var code int
	if json.Unmarshal(res[0], &code) == nil {
		return "", mapAPIError(code)
	}
	var uResp struct {
		P string `json:"p"`
	}
	if err := json.Unmarshal(res[0], &uResp); err != nil || uResp.P == "" {
		return "", fmt.Errorf("解析上传地址响应失败: %s", string(res[0]))
	}
	return uResp.P, nil
}

func (a *API) attachFile(ctx context.Context, parentHandle, completionHandle, name string, fullKey []byte) error {
	aesKey, _, _, err := FileKeyParts(fullKey)
	if err != nil {
		return err
	}
	encAttrs, err := EncryptAttrs(aesKey, map[string]any{"n": name})
	if err != nil {
		return err
	}
	res, err := a.Call(ctx, []map[string]any{{
		"a": "xp",
		"v": 3,
		"t": parentHandle,
		"n": []map[string]any{{
			"h": completionHandle,
			"t": 0,
			"a": encAttrs,
			"k": b64Encode(fullKey),
		}},
	}}, "", "")
	if err != nil || len(res) == 0 {
		return fmt.Errorf("挂载文件节点 %q 失败: %w", name, err)
	}
	var code int
	if json.Unmarshal(res[0], &code) == nil {
		return mapAPIError(code)
	}
	return nil
}

func (a *API) setTransferMeta(ctx context.Context, xh, title, message, newPassword string, expireDays int) error {
	cmd := map[string]any{
		"a":  "xm",
		"xh": xh,
	}
	if title != "" {
		cmd["t"] = b64Encode([]byte(trimUTF8Bytes(title, maxTitleBytes)))
	}
	if message != "" {
		cmd["m"] = b64Encode([]byte(trimUTF8Bytes(message, maxMessageBytes)))
	}
	if strings.TrimSpace(newPassword) != "" {
		pwToken, err := DeriveTransferPassword(xh, newPassword)
		if err != nil {
			return err
		}
		cmd["pw"] = pwToken
	}
	// Only set 'e' when expireDays > 0 (e=0 is rejected with -11; omitting lets server apply default/unlimited).
	if expireDays > 0 {
		cmd["e"] = int64(expireDays) * 86400
	}
	res, err := a.Call(ctx, []map[string]any{cmd}, "", "")
	if err != nil || len(res) == 0 {
		return fmt.Errorf("设置 transfer 元数据失败: %w", err)
	}
	var code int
	if err := json.Unmarshal(res[0], &code); err == nil && code != 0 {
		return mapAPIError(code)
	}
	return nil
}

func (a *API) closeTransfer(ctx context.Context, xh string) error {
	res, err := a.Call(ctx, []map[string]any{{
		"a":  "xc",
		"xh": xh,
	}}, "", "")
	if err != nil || len(res) == 0 {
		return fmt.Errorf("关闭 transfer 失败: %w", err)
	}
	var code int
	if err := json.Unmarshal(res[0], &code); err == nil && code != 0 {
		return mapAPIError(code)
	}
	return nil
}

type uploadPiece struct {
	offset int64
	length int64
}

func groupUploadPieces(totalSize int64) []uploadPiece {
	if totalSize == 0 {
		return nil
	}
	chunks := ChunkBoundaries(totalSize)
	var pieces []uploadPiece
	var start, acc int64
	for i, c := range chunks {
		if acc == 0 {
			start = c[0]
		}
		acc += c[1]
		if acc >= uploadPieceSize || i == len(chunks)-1 {
			pieces = append(pieces, uploadPiece{offset: start, length: acc})
			acc = 0
		}
	}
	return pieces
}

func uploadSingleFile(
	ctx context.Context,
	client *http.Client,
	api *API,
	item provider.LocalItem,
	onProgress provider.ProgressFunc,
	logf func(string),
) (completionHandle string, fullKey []byte, err error) {
	aesKey, err := randomBytes(16)
	if err != nil {
		return "", nil, err
	}
	nonce, err := randomBytes(8)
	if err != nil {
		return "", nil, err
	}

	// Pre-compute MEGA CBC-MAC checksum over plaintext.
	var checksum [8]byte
	if item.Size > 0 {
		mac, err := NewMegaMAC(aesKey, nonce)
		if err != nil {
			return "", nil, err
		}
		f, err := os.Open(item.LocalPath)
		if err != nil {
			return "", nil, err
		}
		_, copyErr := io.Copy(mac, f)
		_ = f.Close()
		if copyErr != nil {
			return "", nil, copyErr
		}
		checksum = mac.Sum()
	}
	fullKey = PackFileKey(aesKey, nonce, checksum[:])

	for serverTry := 1; serverTry <= maxStorageRetries; serverTry++ {
		ulURL, err := api.requestUploadURL(ctx, item.Size)
		if err != nil {
			if serverTry == maxStorageRetries {
				return "", nil, err
			}
			continue
		}

		// Empty file: single empty POST to offset 0.
		if item.Size == 0 {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, ulURL+"/0", nil)
			if err != nil {
				return "", nil, err
			}
			req.ContentLength = 0
			resp, err := client.Do(req)
			if err != nil {
				if serverTry == maxStorageRetries {
					return "", nil, err
				}
				continue
			}
			rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			_ = resp.Body.Close()
			ch := strings.TrimSpace(string(rb))
			if resp.StatusCode >= 200 && resp.StatusCode < 300 && len(ch) > 0 {
				if onProgress != nil {
					onProgress("upload", item.Name, 0, 0)
				}
				return ch, fullKey, nil
			}
			if serverTry == maxStorageRetries {
				return "", nil, fmt.Errorf("空文件上传失败: HTTP %d (%s)", resp.StatusCode, ch)
			}
			continue
		}

		pieces := groupUploadPieces(item.Size)
		jobs := make(chan uploadPiece, len(pieces))
		for _, p := range pieces {
			jobs <- p
		}
		close(jobs)

		ulCtx, cancel := context.WithCancel(ctx)
		var (
			wg      sync.WaitGroup
			errMu   sync.Mutex
			firstEr error
			chMu    sync.Mutex
			compH   string
			sent    atomic.Int64
		)
		setErr := func(e error) {
			errMu.Lock()
			if firstEr == nil {
				firstEr = e
			}
			errMu.Unlock()
			cancel()
		}

		workers := uploadWorkers
		if len(pieces) < workers {
			workers = len(pieces)
		}
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for piece := range jobs {
					if ulCtx.Err() != nil {
						return
					}
					if err := postEncryptedPiece(ulCtx, client, ulURL, item.LocalPath, aesKey, nonce, piece, &sent, item.Size, item.Name, onProgress, func(h string) {
						chMu.Lock()
						compH = h
						chMu.Unlock()
					}); err != nil {
						setErr(err)
						return
					}
				}
			}()
		}
		wg.Wait()
		cancel()

		if firstEr == nil && compH != "" {
			return compH, fullKey, nil
		}
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		if serverTry < maxStorageRetries && logf != nil {
			logf(fmt.Sprintf("  存储节点上传异常 (%v)，切换存储服务器重试 (%d/%d)...", firstEr, serverTry+1, maxStorageRetries))
		} else {
			if firstEr == nil {
				firstEr = errors.New("未收到上传完成句柄")
			}
			return "", nil, firstEr
		}
	}
	return "", nil, errors.New("上传重试次数耗尽")
}

func postEncryptedPiece(
	ctx context.Context,
	client *http.Client,
	ulURL, filePath string,
	aesKey, nonce []byte,
	piece uploadPiece,
	sent *atomic.Int64,
	totalSize int64,
	label string,
	onProgress provider.ProgressFunc,
	onHandle func(string),
) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	if _, err := f.Seek(piece.offset, io.SeekStart); err != nil {
		_ = f.Close()
		return err
	}
	plain := make([]byte, piece.length)
	_, err = io.ReadFull(f, plain)
	_ = f.Close()
	if err != nil {
		return err
	}
	stream, err := CTRStream(aesKey, nonce, piece.offset)
	if err != nil {
		return err
	}
	stream.XORKeyStream(plain, plain)

	endpoint := fmt.Sprintf("%s/%d", strings.TrimRight(ulURL, "/"), piece.offset)
	const maxPieceRetries = 5
	var lastErr error
	for attempt := 0; attempt < maxPieceRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(plain))
		if err != nil {
			return err
		}
		req.ContentLength = int64(len(plain))
		resp, err := client.Do(req)
		if err == nil {
			rb, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				ch := strings.TrimSpace(string(rb))
				if ch != "" {
					onHandle(ch)
				}
				cur := sent.Add(piece.length)
				if cur > totalSize {
					cur = totalSize
				}
				if onProgress != nil {
					onProgress("upload", label, cur, totalSize)
				}
				return nil
			} else if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				err = fmt.Errorf("HTTP %d", resp.StatusCode)
			} else {
				return fmt.Errorf("上传分片被拒绝: HTTP %d (%s)", resp.StatusCode, strings.TrimSpace(string(rb)))
			}
		}
		lastErr = err
		if attempt < maxPieceRetries-1 {
			wait := time.Duration(1<<attempt) * time.Second
			if wait > 8*time.Second {
				wait = 8 * time.Second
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

func buildOutcomeItem(xh, title string, items []provider.LocalItem) store.RenewedItem {
	var total int64
	for _, it := range items {
		total += it.Size
	}
	name := title
	if name == "" {
		if len(items) == 1 {
			name = items[0].Name
		} else {
			name = fmt.Sprintf("%d 个文件", len(items))
		}
	}
	return store.RenewedItem{
		Name: name,
		Size: httpclient.BytesToSizeStr(total),
		URL:  fmt.Sprintf("https://transfer.it/t/%s", xh),
	}
}

func ensureParentFolders(ctx context.Context, api *API, rootHandle string, relDir string, cache map[string]string) (string, error) {
	relDir = strings.Trim(strings.ReplaceAll(relDir, "\\", "/"), "/")
	if relDir == "" || relDir == "." {
		return rootHandle, nil
	}
	if h, ok := cache[relDir]; ok {
		return h, nil
	}
	parts := strings.Split(relDir, "/")
	curPath := ""
	parent := rootHandle
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if curPath == "" {
			curPath = seg
		} else {
			curPath = curPath + "/" + seg
		}
		if h, ok := cache[curPath]; ok {
			parent = h
			continue
		}
		h, err := api.createFolder(ctx, parent, seg)
		if err != nil {
			return "", err
		}
		cache[curPath] = h
		parent = h
	}
	return parent, nil
}

func parentDirOfRel(rel string) string {
	norm := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
	dir := path.Dir(norm)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}
