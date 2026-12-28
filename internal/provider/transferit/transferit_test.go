package transferit

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/LidoCKT/Share-Renew/internal/provider"
)

func TestCryptoRoundTripAndMAC(t *testing.T) {
	aesKey, _ := randomBytes(16)
	nonce, _ := randomBytes(8)
	plain := append(bytes.Repeat([]byte("hello-transferit-"), 80000), []byte("tail")...)

	// Attrs round-trip
	encAttr, err := EncryptAttrs(aesKey, map[string]any{"n": "中文测试.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	decAttr, err := DecryptAttrs(aesKey, encAttr)
	if err != nil || decAttr["n"] != "中文测试.mkv" {
		t.Fatalf("attrs mismatch: %+v (%v)", decAttr, err)
	}

	// CTR encrypt / decrypt at offset
	enc := append([]byte(nil), plain...)
	cs, err := CTRStream(aesKey, nonce, 0)
	if err != nil {
		t.Fatal(err)
	}
	cs.XORKeyStream(enc, enc)
	dec := append([]byte(nil), enc...)
	cs2, _ := CTRStream(aesKey, nonce, 0)
	cs2.XORKeyStream(dec, dec)
	if !bytes.Equal(dec, plain) {
		t.Fatal("CTR round-trip mismatch")
	}

	// Empty file checksum is zero
	emptyMac, _ := NewMegaMAC(aesKey, nonce)
	if sum := emptyMac.Sum(); sum != [8]byte{} {
		t.Fatalf("expected zero MAC for empty file, got %x", sum)
	}

	// Non-empty MAC deterministic across streaming writes
	m1, _ := NewMegaMAC(aesKey, nonce)
	_, _ = m1.Write(plain)
	m2, _ := NewMegaMAC(aesKey, nonce)
	_, _ = m2.Write(plain[:50000])
	_, _ = m2.Write(plain[50000:300000])
	_, _ = m2.Write(plain[300000:])
	if m1.Sum() != m2.Sum() {
		t.Fatalf("streaming MAC mismatch: %x vs %x", m1.Sum(), m2.Sum())
	}

	// Pack / unpack file key
	s := m1.Sum()
	full := PackFileKey(aesKey, nonce, s[:])
	ak2, nn2, csOut, err := FileKeyParts(full)
	if err != nil || !bytes.Equal(ak2, aesKey) || !bytes.Equal(nn2, nonce) || !bytes.Equal(csOut, s[:]) {
		t.Fatalf("file key pack/unpack mismatch")
	}

	// Transfer password derivation deterministic
	pw1, err := DeriveTransferPassword("AbCdEfGhIjKl", "  secret  ")
	pw2, err2 := DeriveTransferPassword("AbCdEfGhIjKl", "secret")
	if err != nil || err2 != nil || pw1 != pw2 || pw1 == "" {
		t.Fatalf("password derivation mismatch: %q %q %v %v", pw1, pw2, err, err2)
	}
}

func TestFullRenewAndZipFastPathFakeServer(t *testing.T) {
	origEndpoint := APIEndpoint
	defer func() { APIEndpoint = origEndpoint }()

	// Build two sample files + one folder + one empty file
	file1 := bytes.Repeat([]byte("ALPHA"), 60000)
	file2 := []byte{}
	oldXH := "AbCdEfGhIjKl"
	oldPW, _ := DeriveTransferPassword(oldXH, "oldpass")

	makeNode := func(h, p string, content []byte, name string) (rawNode, []byte) {
		k, _ := randomBytes(16)
		n, _ := randomBytes(8)
		m, _ := NewMegaMAC(k, n)
		_, _ = m.Write(content)
		sum := m.Sum()
		fk := PackFileKey(k, n, sum[:])
		at, _ := EncryptAttrs(k, map[string]any{"n": name})
		return rawNode{H: h, P: p, T: 0, A: at, K: b64Encode(fk), S: int64(len(content))}, content
	}

	rootKey, _ := randomBytes(16)
	rootAt, _ := EncryptAttrs(rootKey, map[string]any{"n": "MyTransfer"})
	rootNode := rawNode{H: "ROOT", P: "", T: 1, A: rootAt, K: b64Encode(rootKey)}

	dirKey, _ := randomBytes(16)
	dirAt, _ := EncryptAttrs(dirKey, map[string]any{"n": "docs"})
	dirNode := rawNode{H: "DIR1", P: "ROOT", T: 1, A: dirAt, K: b64Encode(dirKey)}

	emptyDirKey, _ := randomBytes(16)
	emptyDirAt, _ := EncryptAttrs(emptyDirKey, map[string]any{"n": "empty_dir"})
	emptyDirNode := rawNode{H: "DIR2", P: "ROOT", T: 1, A: emptyDirAt, K: b64Encode(emptyDirKey)}

	n1, c1 := makeNode("F1", "DIR1", file1, "alpha.bin")
	n2, c2 := makeNode("F2", "ROOT", file2, "empty.txt")

	// Build uncompressed store-mode server ZIP
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	addZip := func(name string, data []byte) {
		hdr := &zip.FileHeader{Name: name, Method: zip.Store}
		w, _ := zw.CreateHeader(hdr)
		_, _ = w.Write(data)
	}
	addZip("MyTransfer/docs/alpha.bin", c1)
	addZip("MyTransfer/empty.txt", c2)
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()

	type storedTransfer struct {
		title   string
		message string
		pw      string
		expire  int64
		closed  bool
		deleted bool
		files   map[string]int64
	}
	var mu sync.Mutex
	transfers := map[string]*storedTransfer{}
	uploads := map[string][]byte{}
	var lastMaster []byte
	nextXH := "NewHandle123"
	var srvURL string

	mux := http.NewServeMux()
	mux.HandleFunc("/cs", func(w http.ResponseWriter, r *http.Request) {
		var cmds []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&cmds); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		q := r.URL.Query()
		out := make([]any, len(cmds))

		mu.Lock()
		defer mu.Unlock()
		for i, c := range cmds {
			switch c["a"].(string) {
			case "xi":
				xh := c["xh"].(string)
				if q.Get("x") != "" {
					// With x=, enforce pw
					if xh == oldXH && q.Get("pw") != oldPW {
						_, _ = w.Write([]byte("-14"))
						return
					}
				}
				if xh == oldXH {
					out[i] = map[string]any{
						"t":    b64Encode([]byte("Original Title")),
						"m":    b64Encode([]byte("Original Message")),
						"pw":   1,
						"size": []int64{int64(len(c1) + len(c2)), 2, 2, 0, 0},
						"z":    "ZIPNODE",
						"zp":   65536,
					}
				} else if tr, ok := transfers[xh]; ok {
					var total int64
					for _, sz := range tr.files {
						total += sz
					}
					out[i] = map[string]any{
						"t":    b64Encode([]byte(tr.title)),
						"m":    b64Encode([]byte(tr.message)),
						"size": []int64{total, int64(len(tr.files)), 2, 0, 0},
					}
				} else {
					out[i] = -9
				}
			case "f":
				if q.Get("x") == oldXH && q.Get("pw") != oldPW {
					_, _ = w.Write([]byte("-14"))
					return
				}
				out[i] = map[string]any{"f": []rawNode{rootNode, dirNode, emptyDirNode, n1, n2}}
			case "g":
				nh := c["n"].(string)
				switch nh {
				case "ZIPNODE":
					out[i] = map[string]any{"g": srvURL + "/dl/zip", "s": int64(len(zipBytes))}
				case "F1":
					out[i] = map[string]any{"g": srvURL + "/dl/f1", "s": int64(len(c1))}
				case "F2":
					out[i] = map[string]any{"g": srvURL + "/dl/f2", "s": int64(len(c2))}
				default:
					out[i] = -9
				}
			case "up":
				// Save master key encrypted dummy verification
				out[i] = "XGUEST00001"
			case "us":
				// Build valid 43-byte tsid: cannot invert random pwKey, so generate directly in test via helper
				tsid := make([]byte, 43)
				if lastMaster != nil {
					tail, _ := encryptECB(lastMaster, tsid[0:16])
					copy(tsid[27:43], tail)
				}
				out[i] = map[string]any{"tsid": b64Encode(tsid)}
			case "xn":
				transfers[nextXH] = &storedTransfer{files: map[string]int64{}}
				out[i] = []string{nextXH, "NEWROOT"}
			case "xp":
				nodes := c["n"].([]any)
				created := make([]map[string]any, len(nodes))
				for j, item := range nodes {
					nm := item.(map[string]any)
					h := nm["h"].(string)
					if int(nm["t"].(float64)) == 1 {
						created[j] = map[string]any{"h": fmt.Sprintf("NEWDIR%d", len(transfers[nextXH].files)+j)}
					} else {
						sz := int64(len(uploads[h]))
						transfers[nextXH].files[h] = sz
						created[j] = map[string]any{"h": "ATTACHED_" + h}
					}
				}
				out[i] = map[string]any{"f": created}
			case "u":
				id := fmt.Sprintf("UP%d", len(uploads)+1)
				uploads[id] = nil
				out[i] = map[string]any{"p": srvURL + "/ul/" + id}
			case "xm":
				tr := transfers[c["xh"].(string)]
				if tVal, ok := c["t"].(string); ok {
					dec, _ := b64Decode(tVal)
					tr.title = string(dec)
				}
				if mVal, ok := c["m"].(string); ok {
					dec, _ := b64Decode(mVal)
					tr.message = string(dec)
				}
				if pwVal, ok := c["pw"].(string); ok {
					tr.pw = pwVal
				}
				if eVal, ok := c["e"].(float64); ok {
					tr.expire = int64(eVal)
				}
				out[i] = 0
			case "xc":
				transfers[c["xh"].(string)].closed = true
				out[i] = 0
			case "xd":
				transfers[c["xh"].(string)].deleted = true
				out[i] = 0
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})

	serveRange := func(w http.ResponseWriter, r *http.Request, data []byte) {
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			spec := strings.TrimPrefix(rng, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end := int64(len(data)) - 1
			if parts[1] != "" {
				end, _ = strconv.ParseInt(parts[1], 10, 64)
			}
			if end >= int64(len(data)) {
				end = int64(len(data)) - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[start : end+1])
			return
		}
		_, _ = w.Write(data)
	}

	mux.HandleFunc("/dl/zip", func(w http.ResponseWriter, r *http.Request) { serveRange(w, r, zipBytes) })
	mux.HandleFunc("/dl/f1", func(w http.ResponseWriter, r *http.Request) { serveRange(w, r, c1) })
	mux.HandleFunc("/dl/f2", func(w http.ResponseWriter, r *http.Request) { serveRange(w, r, c2) })
	mux.HandleFunc("/ul/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/ul/")
		parts := strings.SplitN(rest, "/", 2)
		id := parts[0]
		off, _ := strconv.ParseInt(parts[1], 10, 64)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		buf := uploads[id]
		need := int(off) + len(body)
		if need > len(buf) {
			nb := make([]byte, need)
			copy(nb, buf)
			buf = nb
		}
		copy(buf[off:], body)
		uploads[id] = buf
		mu.Unlock()
		_, _ = w.Write([]byte(id))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL
	APIEndpoint = srv.URL + "/cs"

	client := srv.Client()
	p := New()

	// 1. Anonymous xi peek works WITHOUT password
	src, err := p.Peek(context.Background(), client, "https://transfer.it/t/"+oldXH)
	if err != nil {
		t.Fatalf("peek failed: %v", err)
	}
	if src.Title != "Original Title" || src.Message != "Original Message" || !src.HasPassword || !src.HasZip {
		t.Fatalf("unexpected peek: %+v", src)
	}

	// 2. Wrong password returns ErrInvalidPassword
	if _, err := p.ListFiles(context.Background(), client, src, "wrong", nil); err == nil {
		t.Fatal("expected error on wrong password")
	}

	// 3. Correct password lists full tree including empty folder
	src, err = p.ListFiles(context.Background(), client, src, "oldpass", nil)
	if err != nil || len(src.Files) != 2 || len(src.Folders) != 2 {
		t.Fatalf("list files failed: files=%d folders=%d err=%v", len(src.Files), len(src.Folders), err)
	}

	// 4. Download using server-side ZIP Range fast path + verify CBC-MAC
	workDir := t.TempDir()
	items, err := p.Download(context.Background(), client, src, workDir, provider.DownloadOptions{
		Password:   "oldpass",
		UseZipFast: true,
	})
	if err != nil || len(items) != 2 {
		t.Fatalf("zip fast download failed: %v (%+v)", err, items)
	}
	if got, _ := os.ReadFile(items[0].LocalPath); !bytes.Equal(got, c1) {
		t.Fatal("downloaded alpha.bin content mismatch")
	}
	if _, err := os.Stat(filepath.Join(workDir, "content", "empty_dir")); err != nil {
		t.Fatalf("expected empty_dir to be preserved: %v", err)
	}

	// 5. Upload using pre-authenticated MEGA session (testing metadata preservation & no password inheritance)
	outcome, err := p.Upload(context.Background(), client, items, src.Folders, provider.UploadOptions{
		Lifetime:    90,
		Title:       src.Title,
		Message:     src.Message,
		NewPassword: "", // do NOT inherit old password
		UseAccount:  true,
		MegaEmail:   "me@example.com",
		MegaSession: "fake-sid",
	})
	if err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	if outcome.Items[0].URL != "https://transfer.it/t/"+nextXH {
		t.Fatalf("unexpected outcome URL: %+v", outcome)
	}
	mu.Lock()
	tr := transfers[nextXH]
	mu.Unlock()
	if !tr.closed || tr.title != "Original Title" || tr.message != "Original Message" || tr.pw != "" || tr.expire != 90*86400 {
		t.Fatalf("unexpected stored transfer metadata: %+v", tr)
	}

	// 6. Verify succeeds
	if err := p.Verify(context.Background(), client, outcome, items, nil); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
}
