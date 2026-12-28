package gigafile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
	"github.com/LidoCKT/Share-Renew/internal/provider"
)

type uploadResult struct {
	URL    string `json:"url"`
	DelKey string `json:"delkey"`
	Status int    `json:"status"`
}

type uploader struct {
	filePath   string
	uploadName string
	client     *http.Client
	lifetime   int
	server     string
	workers    int
	chunkSize  int64
	logf       func(string)
	onProgress provider.ProgressFunc

	token        string
	mu           sync.Mutex
	cond         *sync.Cond
	currentChunk int
	failed       bool
	firstErr     error
	result       *uploadResult
	totalSent    atomic.Int64
	totalSize    int64
}

func randomToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (u *uploader) markFailed(err error) {
	u.mu.Lock()
	if !u.failed {
		u.failed = true
		u.firstErr = err
	}
	u.cond.Broadcast()
	u.mu.Unlock()
}

func (u *uploader) isFailed() bool {
	u.mu.Lock()
	f := u.failed
	u.mu.Unlock()
	return f
}

func (u *uploader) buildChunkBody(chunkNo, totalChunks int) ([]byte, string, error) {
	f, err := os.Open(u.filePath)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	start := int64(chunkNo) * u.chunkSize
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, "", err
	}
	length := u.chunkSize
	if rem := u.totalSize - start; rem < length {
		length = rem
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, kv := range [][2]string{
		{"id", u.token},
		{"name", u.uploadName},
		{"chunk", strconv.Itoa(chunkNo)},
		{"chunks", strconv.Itoa(totalChunks)},
		{"lifetime", strconv.Itoa(u.lifetime)},
	} {
		if err := w.WriteField(kv[0], kv[1]); err != nil {
			return nil, "", err
		}
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="blob"`)
	h.Set("Content-Type", "application/octet-stream")
	part, err := w.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	if _, err := io.CopyN(part, f, length); err != nil && !errors.Is(err, io.EOF) {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

type gatedReader struct {
	data     []byte
	offset   int
	chunkNo  int
	ctx      context.Context
	uploader *uploader
	counted  int64
}

func (g *gatedReader) Read(p []byte) (int, error) {
	if g.ctx.Err() != nil {
		return 0, g.ctx.Err()
	}
	if g.uploader.isFailed() {
		return 0, errors.New("upload aborted")
	}
	remaining := len(g.data) - g.offset
	if remaining <= 0 {
		return 0, io.EOF
	}
	tick := 128 * 1024
	if len(p) < tick {
		tick = len(p)
	}
	end := g.offset + tick
	if end >= len(g.data) {
		// Hold back the final byte until chunkNo == currentChunk so net/http's
		// io.LimitReader(ContentLength) cannot bypass the strict completion barrier.
		if remaining > 1 {
			end = len(g.data) - 1
		} else {
			g.uploader.mu.Lock()
			for g.chunkNo != g.uploader.currentChunk && !g.uploader.failed {
				if g.ctx.Err() != nil {
					g.uploader.mu.Unlock()
					return 0, g.ctx.Err()
				}
				g.uploader.cond.Wait()
			}
			failed := g.uploader.failed
			ctxErr := g.ctx.Err()
			g.uploader.mu.Unlock()
			if failed {
				return 0, errors.New("upload aborted")
			}
			if ctxErr != nil {
				return 0, ctxErr
			}
			end = len(g.data)
		}
	}
	n := copy(p, g.data[g.offset:end])
	g.offset += n
	g.counted += int64(n)
	cur := g.uploader.totalSent.Add(int64(n))
	if g.uploader.onProgress != nil {
		if cur > g.uploader.totalSize {
			cur = g.uploader.totalSize
		}
		g.uploader.onProgress("upload", g.uploader.uploadName, cur, g.uploader.totalSize)
	}
	return n, nil
}

func (u *uploader) uploadChunk(ctx context.Context, chunkNo, totalChunks int) error {
	if u.isFailed() || ctx.Err() != nil {
		return ctx.Err()
	}
	body, contentType, err := u.buildChunkBody(chunkNo, totalChunks)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("https://%s/upload_chunk.php", u.server)
	var parsed uploadResult

	for attempt := 1; attempt <= MaxChunkRetries; attempt++ {
		if u.isFailed() {
			return u.firstErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r := &gatedReader{data: body, chunkNo: chunkNo, ctx: ctx, uploader: u}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, r)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", contentType)
		req.ContentLength = int64(len(body))

		resp, err := u.client.Do(req)
		if err == nil {
			rb, readErr := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
			_ = resp.Body.Close()
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				err = fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
			} else {
				var raw map[string]any
				if je := json.Unmarshal(rb, &raw); je != nil {
					err = fmt.Errorf("解析响应 JSON 失败: %w", je)
				} else if _, ok := raw["status"]; !ok {
					err = fmt.Errorf("响应缺少 status 字段")
				} else if je := json.Unmarshal(rb, &parsed); je != nil {
					err = je
				}
			}
		}
		if err == nil {
			break
		}
		if r.counted > 0 {
			u.totalSent.Add(-r.counted)
		}
		if u.isFailed() || ctx.Err() != nil {
			return err
		}
		if attempt >= MaxChunkRetries {
			return fmt.Errorf("chunk %d/%d 连续重试 %d 次失败: %w", chunkNo+1, totalChunks, MaxChunkRetries, err)
		}
		waitSec := 1 << (attempt - 1)
		if waitSec > 10 {
			waitSec = 10
		}
		if u.logf != nil {
			u.logf(fmt.Sprintf("  chunk %d/%d 出错 (%d/%d): %v，%ds 后重试...", chunkNo+1, totalChunks, attempt, MaxChunkRetries, err, waitSec))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(waitSec) * time.Second):
		}
	}

	u.mu.Lock()
	u.currentChunk++
	if parsed.URL != "" {
		cp := parsed
		u.result = &cp
	}
	if parsed.Status != 0 {
		u.failed = true
		u.firstErr = fmt.Errorf("上传出错 (status=%d)", parsed.Status)
	}
	u.cond.Broadcast()
	errOut := u.firstErr
	u.mu.Unlock()

	if parsed.Status != 0 {
		return errOut
	}
	return nil
}

func (u *uploader) upload(ctx context.Context) (*uploadResult, error) {
	u.cond = sync.NewCond(&u.mu)
	if u.uploadName == "" {
		u.uploadName = filepath.Base(u.filePath)
	}
	if u.workers <= 0 {
		u.workers = UploadWorkers
	}
	if u.chunkSize <= 0 {
		u.chunkSize = UploadChunkSize
	}
	u.token = randomToken()

	stat, err := os.Stat(u.filePath)
	if err != nil {
		return nil, err
	}
	if stat.Size() == 0 {
		return nil, fmt.Errorf("gigafile 暂不支持上传 0 字节文件: %s", u.uploadName)
	}
	u.totalSize = stat.Size()
	totalChunks := int(math.Ceil(float64(u.totalSize) / float64(u.chunkSize)))

	if u.logf != nil {
		u.logf(fmt.Sprintf("  远端文件名: %s", u.uploadName))
		u.logf(fmt.Sprintf("  大小 %s，分块 %s，共 %d 块",
			httpclient.BytesToSizeStr(u.totalSize), httpclient.BytesToSizeStr(u.chunkSize), totalChunks))
	}

	if u.server == "" {
		u.server = FetchSiteConfig(ctx, u.client).Server
	}
	if u.server == "" {
		return nil, errors.New("无法从官网获取上传服务器地址")
	}

	uploadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopWake := context.AfterFunc(uploadCtx, func() {
		u.mu.Lock()
		u.cond.Broadcast()
		u.mu.Unlock()
	})
	defer stopWake()

	if err := u.uploadChunk(uploadCtx, 0, totalChunks); err != nil {
		return nil, fmt.Errorf("首块上传失败: %w", err)
	}

	if totalChunks > 1 {
		workers := u.workers
		if totalChunks-1 < workers {
			workers = totalChunks - 1
		}
		jobs := make(chan int, totalChunks-1)
		for i := 1; i < totalChunks; i++ {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for chunkNo := range jobs {
					if u.isFailed() || uploadCtx.Err() != nil {
						return
					}
					if err := u.uploadChunk(uploadCtx, chunkNo, totalChunks); err != nil {
						u.markFailed(err)
						cancel()
						return
					}
				}
			}()
		}
		wg.Wait()
	}

	if uploadCtx.Err() != nil && u.firstErr == nil {
		return nil, uploadCtx.Err()
	}
	if u.failed {
		return nil, u.firstErr
	}
	if u.result == nil || u.result.URL == "" {
		return nil, errors.New("上传失败：未收到有效的返回链接")
	}
	return u.result, nil
}

func createMatomete(ctx context.Context, client *http.Client, server string, urls, delKeys []string, lifetime int) (*uploadResult, error) {
	if server == "" {
		server = FetchSiteConfig(ctx, client).Server
	}
	if server == "" {
		return nil, errors.New("无法从官网获取打包服务器地址")
	}
	form := url.Values{}
	for _, u := range urls {
		form.Add("urls[]", u)
	}
	for _, dk := range delKeys {
		form.Add("dlkeys[]", dk)
	}
	form.Set("file_name", "")
	form.Set("dlkey", "")
	form.Set("lifetime", strconv.Itoa(lifetime))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("https://%s/matomete_get_url.php", server), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var res uploadResult
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	if res.Status != 0 || res.URL == "" {
		return nil, fmt.Errorf("创建まとめ失败: %s", strings.TrimSpace(string(body)))
	}
	return &res, nil
}
