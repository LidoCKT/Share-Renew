package gigafile

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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
	if got := ParseContentDispositionFilename(`attachment; filename*=UTF-8''%E6%B5%8B%E8%AF%95.txt`); got != "测试.txt" {
		t.Fatalf("got %q", got)
	}
	dl, err := BuildDownloadURL("https://39.gigafile.nu/0301-test", "0301-test", "a&b=c")
	if err != nil || dl != "https://39.gigafile.nu/download.php?dlkey=a%26b%3Dc&file=0301-test" {
		t.Fatalf("unexpected dl URL: %q (%v)", dl, err)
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
	// 1. HTTP 200 text/html without attachment must fail.
	htmlClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Content-Type", "text/html; charset=UTF-8")
			h.Set("Content-Length", "19")
			return &http.Response{
				StatusCode: 200,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("<html>error!</html>")),
				Request:    req,
			}, nil
		}),
	}
	dest := filepath.Join(t.TempDir(), "movie.mkv")
	if _, _, err := downloadOneFile(context.Background(), htmlClient, "https://28.gigafile.nu/x", "x", "", dest, "movie.mkv", nil); err == nil {
		t.Fatal("expected HTML error page to be rejected")
	}

	// 2. Real .html file with attachment disposition must be allowed.
	attClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Content-Type", "text/html; charset=UTF-8")
			h.Set("Content-Disposition", `attachment; filename="page.html"`)
			h.Set("Content-Length", "12")
			return &http.Response{
				StatusCode: 200,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("<h1>ok</h1>\n")),
				Request:    req,
			}, nil
		}),
	}
	destHTML := filepath.Join(t.TempDir(), "page.html")
	if name, sz, err := downloadOneFile(context.Background(), attClient, "https://28.gigafile.nu/x", "x", "", destHTML, "page.html", nil); err != nil || name != "page.html" || sz != 12 {
		t.Fatalf("expected valid html attachment to pass: name=%q sz=%d err=%v", name, sz, err)
	}

	// 3. Missing both Content-Length and Content-Disposition must fail.
	emptyHdrClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("mystery")),
				Request:    req,
			}, nil
		}),
	}
	if _, _, err := probeRemoteFile(context.Background(), emptyHdrClient, "https://28.gigafile.nu/x", "x", "", "file.bin"); err == nil {
		t.Fatal("expected response missing both headers to be rejected")
	}

	// 4. HTTP 200 text/html without Content-Disposition must be rejected even when fallbackName is index.html.
	destIndex := filepath.Join(t.TempDir(), "index.html")
	if _, _, err := downloadOneFile(context.Background(), htmlClient, "https://28.gigafile.nu/x", "x", "", destIndex, "index.html", nil); err == nil {
		t.Fatal("expected HTML error page without Content-Disposition to be rejected even for index.html fallbackName")
	}

	// 5. verifySingleHeader must report missing Content-Length clearly when Content-Disposition is present.
	noCLClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Content-Disposition", `attachment; filename="file.bin"`)
			return &http.Response{
				StatusCode: 200,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("mystery")),
				Request:    req,
			}, nil
		}),
	}
	err := verifySingleHeader(context.Background(), noCLClient, "https://28.gigafile.nu/x", "x", "file.bin", 7)
	if err == nil || !strings.Contains(err.Error(), "响应缺少 Content-Length，无法校验大小") {
		t.Fatalf("expected missing Content-Length error, got: %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
