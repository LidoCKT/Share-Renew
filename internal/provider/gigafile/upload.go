package gigafile

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

const (
	chunkStreamBufSize = 1024 * 1024
	progressTickSize   = 128 * 1024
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

func (u *uploader) getFailedErr() (bool, error) {
	u.mu.Lock()
	f, err := u.failed, u.firstErr
	u.mu.Unlock()
	return f, err
}

func (u *uploader) isFailed() bool {
	f, _ := u.getFailedErr()
	return f
}

func (u *uploader) buildChunkEnvelope(chunkNo, totalChunks int, boundary string) (preamble, epilogue []byte, contentType string, err error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if boundary != "" {
		if err := w.SetBoundary(boundary); err != nil {
			return nil, nil, "", err
		}
	}
	for _, kv := range [][2]string{
		{"id", u.token},
		{"name", u.uploadName},
		{"chunk", strconv.Itoa(chunkNo)},
		{"chunks", strconv.Itoa(totalChunks)},
		{"lifetime", strconv.Itoa(u.lifetime)},
	} {
		if err := w.WriteField(kv[0], kv[1]); err != nil {
			return nil, nil, "", err
		}
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="blob"`)
	h.Set("Content-Type", "application/octet-stream")
	if _, err := w.CreatePart(h); err != nil {
		return nil, nil, "", err
	}
	preamble = append([]byte(nil), buf.Bytes()...)
	epilogue = []byte("\r\n--" + w.Boundary() + "--\r\n")
	return preamble, epilogue, w.FormDataContentType(), nil
}

type streamingChunkReader struct {
	preamble   []byte
	epilogue   []byte
	fileReader *bufio.Reader
	chunkNo    int
	chunkLen   int64
	totalLen   int64
	ctx        context.Context
	uploader   *uploader

	stage     int // 0=preamble, 1=payload, 2=epilogue
	offset    int
	fileRead  int64
	sentTotal int64

	closeMu sync.Mutex
	file    *os.File
	closed  bool
	counted int64
}

func newStreamingChunkReader(ctx context.Context, u *uploader, chunkNo, totalChunks int, boundary string) (*streamingChunkReader, string, error) {
	start := int64(chunkNo) * u.chunkSize
	chunkLen := u.chunkSize
	if rem := u.totalSize - start; rem < chunkLen {
		chunkLen = rem
	}
	if chunkLen < 0 {
		return nil, "", fmt.Errorf("invalid chunk range for chunk %d", chunkNo)
	}
	preamble, epilogue, contentType, err := u.buildChunkEnvelope(chunkNo, totalChunks, boundary)
	if err != nil {
		return nil, "", err
	}
	f, err := os.Open(u.filePath)
	if err != nil {
		return nil, "", err
	}
	section := io.NewSectionReader(f, start, chunkLen)
	bufSize := int64(chunkStreamBufSize)
	if chunkLen < bufSize {
		bufSize = chunkLen
	}
	if bufSize < 16 {
		bufSize = 16
	}
	r := &streamingChunkReader{
		preamble:   preamble,
		epilogue:   epilogue,
		file:       f,
		fileReader: bufio.NewReaderSize(section, int(bufSize)),
		chunkNo:    chunkNo,
		chunkLen:   chunkLen,
		totalLen:   int64(len(preamble)) + chunkLen + int64(len(epilogue)),
		ctx:        ctx,
		uploader:   u,
	}
	return r, contentType, nil
}

func (r *streamingChunkReader) closeFile() {
	r.closeMu.Lock()
	f := r.file
	r.file = nil
	r.closeMu.Unlock()
	if f != nil {
		_ = f.Close()
	}
}

func (r *streamingChunkReader) isClosed() bool {
	r.closeMu.Lock()
	c := r.closed
	r.closeMu.Unlock()
	return c
}

func (r *streamingChunkReader) Close() error {
	r.closeMu.Lock()
	r.closed = true
	f := r.file
	r.file = nil
	r.closeMu.Unlock()
	if r.uploader != nil && r.uploader.cond != nil {
		r.uploader.mu.Lock()
		r.uploader.cond.Broadcast()
		r.uploader.mu.Unlock()
	}
	if f != nil {
		return f.Close()
	}
	return nil
}

func (r *streamingChunkReader) resetProgress() {
	r.closeMu.Lock()
	r.closed = true
	f := r.file
	r.file = nil
	counted := r.counted
	r.counted = 0
	r.closeMu.Unlock()
	if r.uploader != nil && r.uploader.cond != nil {
		r.uploader.mu.Lock()
		r.uploader.cond.Broadcast()
		r.uploader.mu.Unlock()
	}
	if f != nil {
		_ = f.Close()
	}
	if counted > 0 {
		r.uploader.totalSent.Add(-counted)
	}
}

func (r *streamingChunkReader) addPayloadProgress(n int) {
	if n <= 0 {
		return
	}
	r.closeMu.Lock()
	if r.closed {
		r.closeMu.Unlock()
		return
	}
	r.counted += int64(n)
	cur := r.uploader.totalSent.Add(int64(n))
	r.closeMu.Unlock()
	if r.uploader.onProgress != nil {
		if cur > r.uploader.totalSize {
			cur = r.uploader.totalSize
		}
		r.uploader.onProgress("upload", r.uploader.uploadName, cur, r.uploader.totalSize)
	}
}

func (r *streamingChunkReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		_ = r.Close()
		return 0, r.ctx.Err()
	}
	if r.uploader.isFailed() {
		_ = r.Close()
		return 0, errors.New("upload aborted")
	}
	if r.isClosed() {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}

	rem := r.totalLen - r.sentTotal
	if rem <= 0 {
		r.closeFile()
		return 0, io.EOF
	}
	if rem > 1 {
		// Hold back the final byte until chunkNo == currentChunk so net/http's
		// io.LimitReader(ContentLength) cannot bypass the strict completion barrier.
		maxRead := rem - 1
		if maxRead > progressTickSize {
			maxRead = progressTickSize
		}
		if int64(len(p)) > maxRead {
			p = p[:maxRead]
		}
	} else {
		r.uploader.mu.Lock()
		for r.chunkNo != r.uploader.currentChunk && !r.uploader.failed {
			if r.ctx.Err() != nil {
				r.uploader.mu.Unlock()
				_ = r.Close()
				return 0, r.ctx.Err()
			}
			if r.isClosed() {
				r.uploader.mu.Unlock()
				return 0, os.ErrClosed
			}
			r.uploader.cond.Wait()
		}
		failed := r.uploader.failed
		ctxErr := r.ctx.Err()
		r.uploader.mu.Unlock()
		if failed {
			_ = r.Close()
			return 0, errors.New("upload aborted")
		}
		if ctxErr != nil {
			_ = r.Close()
			return 0, ctxErr
		}
		if r.isClosed() {
			return 0, os.ErrClosed
		}
		p = p[:1]
	}

	for {
		switch r.stage {
		case 0:
			if r.offset >= len(r.preamble) {
				r.stage = 1
				r.offset = 0
				continue
			}
			n := copy(p, r.preamble[r.offset:])
			r.offset += n
			r.sentTotal += int64(n)
			if r.offset >= len(r.preamble) {
				r.stage = 1
				r.offset = 0
			}
			return n, nil
		case 1:
			n, err := r.fileReader.Read(p)
			if n > 0 {
				r.fileRead += int64(n)
				r.sentTotal += int64(n)
				r.addPayloadProgress(n)
				if errors.Is(err, io.EOF) {
					r.closeFile()
					if r.fileRead < r.chunkLen {
						return n, io.ErrUnexpectedEOF
					}
					r.stage = 2
					r.offset = 0
					return n, nil
				}
				if err != nil {
					r.closeFile()
					return n, err
				}
				if r.fileRead >= r.chunkLen {
					r.closeFile()
					r.stage = 2
					r.offset = 0
				}
				return n, nil
			}
			if errors.Is(err, io.EOF) {
				r.closeFile()
				if r.fileRead < r.chunkLen {
					return 0, io.ErrUnexpectedEOF
				}
				r.stage = 2
				r.offset = 0
				continue
			}
			if err != nil {
				r.closeFile()
				return 0, err
			}
		case 2:
			if r.offset >= len(r.epilogue) {
				r.closeFile()
				return 0, io.EOF
			}
			n := copy(p, r.epilogue[r.offset:])
			r.offset += n
			r.sentTotal += int64(n)
			if r.offset >= len(r.epilogue) {
				r.closeFile()
			}
			return n, nil
		default:
			r.closeFile()
			return 0, io.EOF
		}
	}
}

func (u *uploader) uploadChunk(ctx context.Context, chunkNo, totalChunks int) error {
	if failed, ferr := u.getFailedErr(); failed {
		if ferr != nil {
			return ferr
		}
		return errors.New("upload aborted")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	stopWake := context.AfterFunc(ctx, func() {
		u.mu.Lock()
		u.cond.Broadcast()
		u.mu.Unlock()
	})
	defer stopWake()

	endpoint := fmt.Sprintf("https://%s/upload_chunk.php", u.server)
	var finalResult uploadResult

	for attempt := 1; attempt <= MaxChunkRetries; attempt++ {
		if failed, ferr := u.getFailedErr(); failed {
			if ferr != nil {
				return ferr
			}
			return errors.New("upload aborted")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r, contentType, err := newStreamingChunkReader(ctx, u, chunkNo, totalChunks, "")
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, r)
		if err != nil {
			_ = r.Close()
			return err
		}
		req.Header.Set("Content-Type", contentType)
		req.ContentLength = r.totalLen

		var parsed uploadResult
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
			_ = r.Close()
			finalResult = parsed
			break
		}
		r.resetProgress()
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
	if finalResult.URL != "" {
		cp := finalResult
		u.result = &cp
	}
	if finalResult.Status != 0 {
		u.failed = true
		u.firstErr = fmt.Errorf("上传出错 (status=%d)", finalResult.Status)
	}
	u.cond.Broadcast()
	errOut := u.firstErr
	u.mu.Unlock()

	if finalResult.Status != 0 {
		return errOut
	}
	return nil
}

func (u *uploader) upload(ctx context.Context) (*uploadResult, error) {
	u.cond = sync.NewCond(&u.mu)
	if u.uploadName == "" {
		u.uploadName = filepath.Base(u.filePath)
	}
	if u.workers < 1 {
		u.workers = UploadWorkers
	}
	if u.chunkSize < 1 {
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
	totalChunks := int((u.totalSize + u.chunkSize - 1) / u.chunkSize)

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

	if failed, ferr := u.getFailedErr(); failed {
		return nil, ferr
	}
	if uploadCtx.Err() != nil {
		return nil, uploadCtx.Err()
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
