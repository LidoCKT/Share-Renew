package gigafile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/provider"
)

func TestParseLifetimesFromJS(t *testing.T) {
	js := `var gf_lifetime = { lists : [ // 3,
		5, /* 99 */ 7, 14, // 21,
		30, 60, 100, 150, ] };`
	got := ParseLifetimesFromJS(js)
	want := []int{5, 7, 14, 30, 60, 100, 150}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseContentDispositionAndDownloadURL(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{`attachment; filename*=UTF-8''%E6%B5%8B%E8%AF%95.txt`, "测试.txt"},
		{`attachment; filename="real.txt"`, "real.txt"},
		{`attachment; filename=test.bin`, "test.bin"},
		{`filename="start.bin"`, "start.bin"},
		{`attachment; filename=""`, ""},
		{`attachment; filename=`, ""},
		{`attachment; x-filename=test.bin`, ""},
		{`attachment; x-filename="test.bin"`, ""},
		{`attachment; x-filename*=UTF-8''test.bin`, ""},
		{`attachment; x-filename=evil.bin; filename="good.bin"`, "good.bin"},
	}
	for _, tc := range cases {
		if got := ParseContentDispositionFilename(tc.header); got != tc.want {
			t.Errorf("ParseContentDispositionFilename(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}

	dl, err := BuildDownloadURL("https://39.gigafile.nu/0301-test", "0301-test", "a&b=c")
	if err != nil || dl != "https://39.gigafile.nu/download.php?dlkey=a%26b%3Dc&file=0301-test" {
		t.Fatalf("unexpected dl URL: %q (%v)", dl, err)
	}
}

func TestStreamingMultipartMatchesStandardWriter(t *testing.T) {
	dir := t.TempDir()
	payload := bytes.Repeat([]byte("0123456789abcdef"), 5000) // 80,000 bytes
	payload = append(payload, []byte("tail-bytes")...)
	fp := filepath.Join(dir, "sample.bin")
	if err := os.WriteFile(fp, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	u := &uploader{
		filePath:   fp,
		uploadName: `weird "name" 测试.bin`,
		lifetime:   100,
		token:      "deadbeef0123456789",
		chunkSize:  32768,
		totalSize:  int64(len(payload)),
		cond:       sync.NewCond(&sync.Mutex{}),
	}
	const boundary = "TestBoundary1234567890"
	totalChunks := int((u.totalSize + u.chunkSize - 1) / u.chunkSize)

	for _, bufSize := range []int{1, 17, 4096, 1024 * 1024} {
		for chunkNo := 0; chunkNo < totalChunks; chunkNo++ {
			start := int64(chunkNo) * u.chunkSize
			chunkLen := u.chunkSize
			if rem := u.totalSize - start; rem < chunkLen {
				chunkLen = rem
			}

			// Standard multipart.Writer reference output.
			var refBuf bytes.Buffer
			mw := multipart.NewWriter(&refBuf)
			if err := mw.SetBoundary(boundary); err != nil {
				t.Fatal(err)
			}
			for _, kv := range [][2]string{
				{"id", u.token},
				{"name", u.uploadName},
				{"chunk", strconv.Itoa(chunkNo)},
				{"chunks", strconv.Itoa(totalChunks)},
				{"lifetime", strconv.Itoa(u.lifetime)},
			} {
				if err := mw.WriteField(kv[0], kv[1]); err != nil {
					t.Fatal(err)
				}
			}
			h := make(textproto.MIMEHeader)
			h.Set("Content-Disposition", `form-data; name="file"; filename="blob"`)
			h.Set("Content-Type", "application/octet-stream")
			part, err := mw.CreatePart(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(payload[start : start+chunkLen]); err != nil {
				t.Fatal(err)
			}
			if err := mw.Close(); err != nil {
				t.Fatal(err)
			}

			u.currentChunk = chunkNo
			u.totalSent.Store(0)
			sr, ct, err := newStreamingChunkReader(context.Background(), u, chunkNo, totalChunks, boundary)
			if err != nil {
				t.Fatal(err)
			}
			if ct != mw.FormDataContentType() {
				_ = sr.Close()
				t.Fatalf("Content-Type mismatch: got %q, want %q", ct, mw.FormDataContentType())
			}
			if sr.totalLen != int64(refBuf.Len()) {
				_ = sr.Close()
				t.Fatalf("Content-Length mismatch (chunk=%d): got %d, want %d", chunkNo, sr.totalLen, refBuf.Len())
			}

			var got bytes.Buffer
			tmp := make([]byte, bufSize)
			for {
				n, rerr := sr.Read(tmp)
				if n > 0 {
					got.Write(tmp[:n])
				}
				if errors.Is(rerr, io.EOF) {
					break
				}
				if rerr != nil {
					_ = sr.Close()
					t.Fatalf("read error (bufSize=%d chunk=%d): %v", bufSize, chunkNo, rerr)
				}
			}
			_ = sr.Close()

			if !bytes.Equal(got.Bytes(), refBuf.Bytes()) {
				t.Fatalf("byte mismatch (bufSize=%d chunk=%d): got %d bytes, want %d bytes", bufSize, chunkNo, got.Len(), refBuf.Len())
			}
			if u.totalSent.Load() != chunkLen {
				t.Fatalf("totalSent mismatch (bufSize=%d chunk=%d): got %d, want %d", bufSize, chunkNo, u.totalSent.Load(), chunkLen)
			}
		}
	}
}

func TestLastByteBarrierBufferSizes(t *testing.T) {
	dir := t.TempDir()
	payload := bytes.Repeat([]byte("Z"), 4096)
	fp := filepath.Join(dir, "barrier.bin")
	if err := os.WriteFile(fp, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, bufSize := range []int{1, 64, 1024 * 1024} {
		u := &uploader{
			filePath:     fp,
			uploadName:   "barrier.bin",
			lifetime:     10,
			token:        "tok",
			chunkSize:    2048,
			totalSize:    int64(len(payload)),
			currentChunk: 0, // chunk 1 must wait at last 1 byte
		}
		u.cond = sync.NewCond(&u.mu)

		sr, _, err := newStreamingChunkReader(context.Background(), u, 1, 2, "BarrierBnd")
		if err != nil {
			t.Fatal(err)
		}
		defer sr.Close()

		var got bytes.Buffer
		tmp := make([]byte, bufSize)
		lastByteStarted := make(chan struct{})
		done := make(chan error, 1)

		go func() {
			signaled := false
			for {
				if !signaled && sr.sentTotal == sr.totalLen-1 {
					signaled = true
					close(lastByteStarted)
				}
				n, rerr := sr.Read(tmp)
				if n > 0 {
					got.Write(tmp[:n])
				}
				if errors.Is(rerr, io.EOF) {
					done <- nil
					return
				}
				if rerr != nil {
					done <- rerr
					return
				}
			}
		}()

		select {
		case <-lastByteStarted:
		case <-time.After(2 * time.Second):
			t.Fatalf("bufSize=%d: reader did not reach last byte in time", bufSize)
		}

		// Confirm it stays blocked until currentChunk advances to 1.
		select {
		case err := <-done:
			t.Fatalf("bufSize=%d: reader bypassed last-byte barrier (err=%v)", bufSize, err)
		case <-time.After(40 * time.Millisecond):
		}

		u.mu.Lock()
		u.currentChunk = 1
		u.cond.Broadcast()
		u.mu.Unlock()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("bufSize=%d: unexpected error after release: %v", bufSize, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("bufSize=%d: reader did not finish after barrier release", bufSize)
		}
		if int64(got.Len()) != sr.totalLen {
			t.Fatalf("bufSize=%d: got %d bytes, want %d", bufSize, got.Len(), sr.totalLen)
		}
	}
}

func TestStrictChunkOrderWithContentLength(t *testing.T) {
	dir := t.TempDir()
	chunkSize := int64(32 * 1024)
	totalChunks := 8
	payload := make([]byte, 0, int(chunkSize)*totalChunks)
	for i := 0; i < totalChunks; i++ {
		payload = append(payload, bytes.Repeat([]byte{byte('A' + i)}, int(chunkSize))...)
	}
	fp := filepath.Join(dir, "ordered.bin")
	if err := os.WriteFile(fp, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var order []int
	var assembled []byte

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		chunkNo := -1
		var chunkData []byte
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			d, _ := io.ReadAll(p)
			if p.FormName() == "chunk" {
				chunkNo = int(d[0] - '0')
			} else if p.FormName() == "file" {
				chunkData = d
			}
		}
		if chunkNo <= 2 {
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		order = append(order, chunkNo)
		assembled = append(assembled, chunkData...)
		mu.Unlock()
		res := uploadResult{Status: 0}
		if chunkNo == totalChunks-1 {
			res.URL = "https://50.gigafile.nu/final"
			res.DelKey = "1234"
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer srv.Close()

	u := &uploader{
		filePath:   fp,
		uploadName: "ordered.bin",
		client:     srv.Client(),
		lifetime:   150,
		server:     strings.TrimPrefix(srv.URL, "https://"),
		workers:    4,
		chunkSize:  chunkSize,
	}
	res, err := u.upload(context.Background())
	if err != nil || res.URL != "https://50.gigafile.nu/final" {
		t.Fatalf("upload failed: %v (%+v)", err, res)
	}
	if want := []int{0, 1, 2, 3, 4, 5, 6, 7}; !reflect.DeepEqual(order, want) {
		t.Fatalf("chunks out of order: got %v, want %v", order, want)
	}
	if !bytes.Equal(assembled, payload) {
		t.Fatalf("assembled bytes mismatch")
	}
	if u.totalSent.Load() != int64(len(payload)) {
		t.Fatalf("totalSent mismatch: got %d, want %d", u.totalSent.Load(), len(payload))
	}
}

func TestStreamingUploadRetrySafety(t *testing.T) {
	dir := t.TempDir()
	chunkSize := int64(16 * 1024)
	totalChunks := 4
	payload := make([]byte, 0, int(chunkSize)*totalChunks)
	for i := 0; i < totalChunks; i++ {
		payload = append(payload, bytes.Repeat([]byte{byte('0' + i)}, int(chunkSize))...)
	}
	fp := filepath.Join(dir, "retry.bin")
	if err := os.WriteFile(fp, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	chunk2Attempts := 0
	chunks := make(map[int][]byte)
	var negativeProgress atomic.Bool

	client := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			// On first attempt for chunk 2, read halfway through then fail with transport error.
			var buf bytes.Buffer
			mr, err := req.MultipartReader()
			if err != nil {
				return nil, err
			}
			chunkNo := -1
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					return nil, err
				}
				if p.FormName() == "chunk" {
					d, _ := io.ReadAll(p)
					chunkNo, _ = strconv.Atoi(string(d))
				} else if p.FormName() == "file" {
					if chunkNo == 2 {
						mu.Lock()
						chunk2Attempts++
						attempt := chunk2Attempts
						mu.Unlock()
						if attempt == 1 {
							_, _ = io.CopyN(&buf, p, chunkSize/2)
							return nil, errors.New("simulated mid-chunk disconnect")
						}
					}
					_, _ = io.Copy(&buf, p)
				}
			}
			mu.Lock()
			chunks[chunkNo] = buf.Bytes()
			mu.Unlock()
			res := uploadResult{Status: 0}
			if chunkNo == totalChunks-1 {
				res.URL = "https://50.gigafile.nu/retry-ok"
				res.DelKey = "5678"
			}
			b, _ := json.Marshal(res)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(b)),
				Request:    req,
			}, nil
		}),
	}

	var lastProgress atomic.Int64
	u := &uploader{
		filePath:   fp,
		uploadName: "retry.bin",
		client:     client,
		lifetime:   100,
		server:     "50.gigafile.nu",
		workers:    2,
		chunkSize:  chunkSize,
		onProgress: func(phase, label string, current, total int64) {
			if current < 0 {
				negativeProgress.Store(true)
			}
			lastProgress.Store(current)
		},
	}

	res, err := u.upload(context.Background())
	if err != nil || res.URL != "https://50.gigafile.nu/retry-ok" {
		t.Fatalf("retry upload failed: %v (%+v)", err, res)
	}
	if chunk2Attempts != 2 {
		t.Fatalf("expected 2 attempts for chunk 2, got %d", chunk2Attempts)
	}
	if negativeProgress.Load() {
		t.Fatal("onProgress reported a negative byte count")
	}
	var assembled []byte
	for i := 0; i < totalChunks; i++ {
		assembled = append(assembled, chunks[i]...)
	}
	if !bytes.Equal(assembled, payload) {
		t.Fatalf("assembled bytes mismatch after retry")
	}
	if got := u.totalSent.Load(); got != int64(len(payload)) {
		t.Fatalf("totalSent mismatch after retry: got %d, want %d", got, len(payload))
	}
	if got := lastProgress.Load(); got != int64(len(payload)) {
		t.Fatalf("last progress mismatch: got %d, want %d", got, len(payload))
	}
}

func TestStreamingUploadContextCancelUnblocksWaiter(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "cancel.bin")
	if err := os.WriteFile(fp, bytes.Repeat([]byte("X"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	u := &uploader{
		filePath:     fp,
		uploadName:   "cancel.bin",
		lifetime:     10,
		token:        "tok-cancel",
		chunkSize:    2048,
		totalSize:    4096,
		currentChunk: 0, // chunk 1 stays blocked at last byte
	}
	u.cond = sync.NewCond(&u.mu)

	stopWake := context.AfterFunc(ctx, func() {
		u.mu.Lock()
		u.cond.Broadcast()
		u.mu.Unlock()
	})
	defer stopWake()

	sr, _, err := newStreamingChunkReader(ctx, u, 1, 2, "CancelBnd")
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()

	blocked := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024*1024)
		signaled := false
		for {
			if !signaled && sr.sentTotal == sr.totalLen-1 {
				signaled = true
				close(blocked)
			}
			_, rerr := sr.Read(buf)
			if rerr != nil {
				done <- rerr
				return
			}
		}
	}()

	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("reader did not reach barrier")
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("context cancellation did not unblock waiting worker")
	}
}

func TestStreamingReaderCloseUnblocksWaiter(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "close_wake.bin")
	if err := os.WriteFile(fp, bytes.Repeat([]byte("Y"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	u := &uploader{
		filePath:     fp,
		uploadName:   "close_wake.bin",
		lifetime:     10,
		token:        "tok-close",
		chunkSize:    2048,
		totalSize:    4096,
		currentChunk: 0, // chunk 1 waits at last byte
	}
	u.cond = sync.NewCond(&u.mu)

	sr, _, err := newStreamingChunkReader(context.Background(), u, 1, 2, "CloseBnd")
	if err != nil {
		t.Fatal(err)
	}
	blocked := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024*1024)
		signaled := false
		for {
			if !signaled && sr.sentTotal == sr.totalLen-1 {
				signaled = true
				close(blocked)
			}
			_, rerr := sr.Read(buf)
			if rerr != nil {
				done <- rerr
				return
			}
		}
	}()

	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		_ = sr.Close()
		t.Fatal("reader did not reach barrier")
	}
	// Give the goroutine a moment to enter cond.Wait().
	time.Sleep(25 * time.Millisecond)
	_ = sr.Close()

	select {
	case err := <-done:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("expected os.ErrClosed, got %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Close() did not unblock waiting worker")
	}
}

func TestDownloadCacheReuse(t *testing.T) {
	workDir := t.TempDir()
	itemDir := filepath.Join(workDir, "01")
	_ = os.MkdirAll(itemDir, 0o755)
	_ = os.WriteFile(filepath.Join(itemDir, "cached.bin"), []byte("cached-content"), 0o644)

	var hits int32
	client := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			atomic.AddInt32(&hits, 1)
			h := make(http.Header)
			h.Set("Content-Disposition", `attachment; filename="cached.bin"`)
			h.Set("Content-Length", "14")
			return &http.Response{
				StatusCode: 200,
				Header:     h,
				Body:       io.NopCloser(errReader{}),
				Request:    req,
			}, nil
		}),
	}
	p := New()
	src := &provider.SourceHandle{
		Platform: PlatformName,
		PageURL:  "https://28.gigafile.nu/test",
		Files:    []provider.RemoteFile{{Index: 0, ID: "f1", Name: "cached.bin", SizeStr: "14 B"}},
	}
	items, err := p.Download(context.Background(), client, src, workDir, provider.DownloadOptions{})
	if err != nil || len(items) != 1 || items[0].Name != "cached.bin" || atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("unexpected reuse result: items=%+v hits=%d err=%v", items, hits, err)
	}
}

func TestRejectHTTPErrorHTMLAndMissingHeaders(t *testing.T) {
	makeClient := func(headers map[string]string, body string) *http.Client {
		return &http.Client{
			Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
				h := make(http.Header)
				for k, v := range headers {
					h.Set(k, v)
				}
				return &http.Response{
					StatusCode: 200,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			}),
		}
	}

	// 1. HTTP 200 text/html without attachment must fail.
	htmlClient := makeClient(map[string]string{
		"Content-Type":   "text/html; charset=UTF-8",
		"Content-Length": "19",
	}, "<html>error!</html>")
	dest := filepath.Join(t.TempDir(), "movie.mkv")
	if _, _, err := downloadOneFile(context.Background(), htmlClient, "https://28.gigafile.nu/x", "x", "", dest, "movie.mkv", nil); err == nil {
		t.Fatal("expected HTML error page to be rejected")
	}

	// 2. Real .html, .txt, and .json files with attachment disposition must pass.
	validAttachments := []struct {
		name string
		ct   string
		body string
	}{
		{"page.html", "text/html; charset=UTF-8", "<h1>ok</h1>\n"},
		{"note.txt", "text/plain; charset=utf-8", "hello world\n"},
		{"data.json", "application/json", `{"ok":true}`},
	}
	for _, tc := range validAttachments {
		c := makeClient(map[string]string{
			"Content-Type":        tc.ct,
			"Content-Disposition": `attachment; filename="` + tc.name + `"`,
			"Content-Length":      strconv.Itoa(len(tc.body)),
		}, tc.body)
		d := filepath.Join(t.TempDir(), tc.name)
		name, sz, err := downloadOneFile(context.Background(), c, "https://28.gigafile.nu/x", "x", "", d, tc.name, nil)
		if err != nil || name != tc.name || sz != int64(len(tc.body)) {
			t.Fatalf("expected valid %s attachment to pass: name=%q sz=%d err=%v", tc.name, name, sz, err)
		}
	}

	// 2b. Non-RFC2045 raw UTF-8/spaces Content-Disposition attachment with text/plain must still pass.
	rawCDClient := makeClient(map[string]string{
		"Content-Type":        "text/plain; charset=utf-8",
		"Content-Disposition": "attachment; filename=日本語 文件.txt",
		"Content-Length":      "5",
	}, "hello")
	rawDest := filepath.Join(t.TempDir(), "raw.txt")
	if name, sz, err := downloadOneFile(context.Background(), rawCDClient, "https://28.gigafile.nu/x", "x", "", rawDest, "raw.txt", nil); err != nil || name == "" || sz != 5 {
		t.Fatalf("expected non-RFC2045 attachment to pass: name=%q sz=%d err=%v", name, sz, err)
	}

	// 3. Reject non-attachment text/plain and application/json (even with inline filename).
	rejectCases := []struct {
		desc    string
		headers map[string]string
		body    string
	}{
		{
			"non-attachment text/plain",
			map[string]string{"Content-Type": "text/plain; charset=utf-8", "Content-Length": "5"},
			"error",
		},
		{
			"inline text/plain",
			map[string]string{"Content-Type": "text/plain", "Content-Disposition": `inline; filename="err.txt"`, "Content-Length": "5"},
			"error",
		},
		{
			"non-attachment application/json",
			map[string]string{"Content-Type": "application/json", "Content-Length": "13"},
			`{"err":"bad"}`,
		},
		{
			"empty filename=\"\"",
			map[string]string{"Content-Type": "application/octet-stream", "Content-Disposition": `attachment; filename=""`, "Content-Length": "4"},
			"data",
		},
		{
			"x-filename prefix spoof",
			map[string]string{"Content-Type": "application/octet-stream", "Content-Disposition": `attachment; x-filename=test.bin`, "Content-Length": "4"},
			"data",
		},
		{
			"missing Content-Disposition with Content-Length present",
			map[string]string{"Content-Type": "application/octet-stream", "Content-Length": "4"},
			"data",
		},
		{
			"missing both Content-Length and Content-Disposition",
			map[string]string{},
			"mystery",
		},
	}
	for _, tc := range rejectCases {
		c := makeClient(tc.headers, tc.body)
		if _, _, err := probeRemoteFile(context.Background(), c, "https://28.gigafile.nu/x", "x", "", "file.bin"); err == nil {
			t.Errorf("expected rejection for %s", tc.desc)
		}
	}

	// 4. HTTP 200 text/html without Content-Disposition must be rejected even when fallbackName is index.html.
	destIndex := filepath.Join(t.TempDir(), "index.html")
	if _, _, err := downloadOneFile(context.Background(), htmlClient, "https://28.gigafile.nu/x", "x", "", destIndex, "index.html", nil); err == nil {
		t.Fatal("expected HTML error page without Content-Disposition to be rejected even for index.html fallbackName")
	}

	// 5. verifySingleHeader must report missing Content-Length clearly when Content-Disposition is present (and for invalid negative Content-Length).
	for _, clVal := range []string{"", "-5", "not-a-number"} {
		hdrs := map[string]string{"Content-Disposition": `attachment; filename="file.bin"`}
		if clVal != "" {
			hdrs["Content-Length"] = clVal
		}
		err := verifySingleHeader(context.Background(), makeClient(hdrs, "mystery"), "https://28.gigafile.nu/x", "x", "file.bin", 7)
		if err == nil || !strings.Contains(err.Error(), "响应缺少 Content-Length，无法校验大小") {
			t.Fatalf("cl=%q: expected missing Content-Length error, got: %v", clVal, err)
		}
	}
}

func TestProviderUploadUsesOptions(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "opts.bin")
	if err := os.WriteFile(fp, bytes.Repeat([]byte("A"), 10000), 0o644); err != nil {
		t.Fatal(err)
	}

	var seenChunks int32
	client := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			mr, err := req.MultipartReader()
			if err != nil {
				return nil, err
			}
			chunkNo, totalChunks := -1, -1
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					return nil, err
				}
				d, _ := io.ReadAll(p)
				switch p.FormName() {
				case "chunk":
					chunkNo, _ = strconv.Atoi(string(d))
				case "chunks":
					totalChunks, _ = strconv.Atoi(string(d))
				}
			}
			atomic.AddInt32(&seenChunks, 1)
			res := uploadResult{Status: 0}
			if chunkNo == totalChunks-1 {
				res.URL = "https://50.gigafile.nu/opts-ok"
			}
			b, _ := json.Marshal(res)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(b)),
				Request:    req,
			}, nil
		}),
	}

	p := New()
	out, err := p.Upload(context.Background(), client, []provider.LocalItem{
		{Index: 0, LocalPath: fp, Name: "opts.bin", Size: 10000},
	}, nil, provider.UploadOptions{
		Server:    "50.gigafile.nu",
		Lifetime:  10,
		ChunkSize: 2500, // 4 chunks
		Workers:   2,
	})
	if err != nil || len(out.Items) != 1 || out.Items[0].URL != "https://50.gigafile.nu/opts-ok" {
		t.Fatalf("unexpected upload outcome: out=%+v err=%v", out, err)
	}
	if got := atomic.LoadInt32(&seenChunks); got != 4 {
		t.Fatalf("expected 4 chunks with ChunkSize=2500, got %d", got)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
