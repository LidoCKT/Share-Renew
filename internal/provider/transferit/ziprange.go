package transferit

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type zipEntry struct {
	RelPath         string
	LocalHeaderOff  uint64
	UncompSize      uint64
	CompMethod      uint16
}

func fetchRange(ctx context.Context, client *http.Client, rawURL string, start, end int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ZIP Range 返回 HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// readZipEntries parses the Central Directory of a server-packed store-mode ZIP (supporting ZIP64)
// using HTTP Range requests only.
func readZipEntries(ctx context.Context, client *http.Client, zipURL string, zipSize int64) ([]zipEntry, error) {
	if zipSize < 22 {
		return nil, errors.New("ZIP 文件过小")
	}
	tailLen := int64(65536 + 22)
	if tailLen > zipSize {
		tailLen = zipSize
	}
	tailStart := zipSize - tailLen
	tail, err := fetchRange(ctx, client, zipURL, tailStart, zipSize-1)
	if err != nil {
		return nil, err
	}

	eocdIdx := bytes.LastIndex(tail, []byte{0x50, 0x4b, 0x05, 0x06})
	if eocdIdx < 0 || eocdIdx+22 > len(tail) {
		return nil, errors.New("未找到 ZIP EOCD 记录")
	}

	cdSize := uint64(binary.LittleEndian.Uint32(tail[eocdIdx+12 : eocdIdx+16]))
	cdOffset := uint64(binary.LittleEndian.Uint32(tail[eocdIdx+16 : eocdIdx+20]))
	totalEntries := uint64(binary.LittleEndian.Uint16(tail[eocdIdx+10 : eocdIdx+12]))

	// Handle ZIP64 when any field is 0xffffffff / 0xffff.
	if cdSize == 0xffffffff || cdOffset == 0xffffffff || totalEntries == 0xffff {
		if eocdIdx < 20 {
			return nil, errors.New("ZIP64 Locator 缺失")
		}
		locIdx := eocdIdx - 20
		if binary.LittleEndian.Uint32(tail[locIdx:locIdx+4]) != 0x07064b50 {
			return nil, errors.New("ZIP64 Locator 签名无效")
		}
		zip64Off := int64(binary.LittleEndian.Uint64(tail[locIdx+8 : locIdx+16]))
		z64, err := fetchRange(ctx, client, zipURL, zip64Off, zip64Off+55)
		if err != nil || len(z64) < 56 || binary.LittleEndian.Uint32(z64[0:4]) != 0x06064b50 {
			return nil, errors.New("ZIP64 EOCD 无效")
		}
		totalEntries = binary.LittleEndian.Uint64(z64[32:40])
		cdSize = binary.LittleEndian.Uint64(z64[40:48])
		cdOffset = binary.LittleEndian.Uint64(z64[48:56])
	}

	if cdSize == 0 || cdSize > 64*1024*1024 {
		return nil, errors.New("ZIP Central Directory 大小异常")
	}
	cd, err := fetchRange(ctx, client, zipURL, int64(cdOffset), int64(cdOffset+cdSize-1))
	if err != nil {
		return nil, err
	}

	entries := make([]zipEntry, 0, totalEntries)
	pos := 0
	for uint64(len(entries)) < totalEntries && pos+46 <= len(cd) {
		if binary.LittleEndian.Uint32(cd[pos:pos+4]) != 0x02014b50 {
			break
		}
		method := binary.LittleEndian.Uint16(cd[pos+10 : pos+12])
		uncomp := uint64(binary.LittleEndian.Uint32(cd[pos+24 : pos+28]))
		nameLen := int(binary.LittleEndian.Uint16(cd[pos+28 : pos+30]))
		extraLen := int(binary.LittleEndian.Uint16(cd[pos+30 : pos+32]))
		commentLen := int(binary.LittleEndian.Uint16(cd[pos+32 : pos+34]))
		localOff := uint64(binary.LittleEndian.Uint32(cd[pos+42 : pos+46]))
		if pos+46+nameLen+extraLen+commentLen > len(cd) {
			break
		}
		rawName := string(cd[pos+46 : pos+46+nameLen])
		extra := cd[pos+46+nameLen : pos+46+nameLen+extraLen]

		// Parse ZIP64 extended info extra field (header ID 0x0001)
		if uncomp == 0xffffffff || localOff == 0xffffffff {
			ep := 0
			for ep+4 <= len(extra) {
				hid := binary.LittleEndian.Uint16(extra[ep : ep+2])
				dsz := int(binary.LittleEndian.Uint16(extra[ep+2 : ep+4]))
				ep += 4
				if ep+dsz > len(extra) {
					break
				}
				field := extra[ep : ep+dsz]
				if hid == 0x0001 {
					fp := 0
					if uncomp == 0xffffffff && fp+8 <= len(field) {
						uncomp = binary.LittleEndian.Uint64(field[fp : fp+8])
						fp += 8
					}
					if fp+8 <= len(field) {
						// skip compressed size if present as 0xffffffff
						comp := binary.LittleEndian.Uint32(cd[pos+20 : pos+24])
						if comp == 0xffffffff {
							fp += 8
						}
					}
					if localOff == 0xffffffff && fp+8 <= len(field) {
						localOff = binary.LittleEndian.Uint64(field[fp : fp+8])
					}
				}
				ep += dsz
			}
		}

		pos += 46 + nameLen + extraLen + commentLen
		if strings.HasSuffix(rawName, "/") {
			continue // skip directory entries
		}
		// Strip top-level "<title>/" prefix and decode %2f per transfer.it server ZIP format.
		rel := rawName
		if slash := strings.IndexByte(rel, '/'); slash >= 0 {
			rel = rel[slash+1:]
		}
		if decoded, err := url.PathUnescape(rel); err == nil {
			rel = decoded
		}
		entries = append(entries, zipEntry{
			RelPath:        rel,
			LocalHeaderOff: localOff,
			UncompSize:     uncomp,
			CompMethod:     method,
		})
	}
	return entries, nil
}

func openZipEntryStream(ctx context.Context, client *http.Client, zipURL string, e zipEntry) (io.ReadCloser, error) {
	if e.CompMethod != 0 {
		return nil, fmt.Errorf("ZIP 条目使用压缩方法 %d（仅支持 store=0）", e.CompMethod)
	}
	hdr, err := fetchRange(ctx, client, zipURL, int64(e.LocalHeaderOff), int64(e.LocalHeaderOff+29))
	if err != nil || len(hdr) < 30 || binary.LittleEndian.Uint32(hdr[0:4]) != 0x04034b50 {
		return nil, errors.New("ZIP Local File Header 无效")
	}
	nameLen := int64(binary.LittleEndian.Uint16(hdr[26:28]))
	extraLen := int64(binary.LittleEndian.Uint16(hdr[28:30]))
	dataStart := int64(e.LocalHeaderOff) + 30 + nameLen + extraLen
	if e.UncompSize == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	dataEnd := dataStart + int64(e.UncompSize) - 1
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, zipURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", dataStart, dataEnd))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("ZIP 条目 Range 返回 HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
