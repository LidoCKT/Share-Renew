package gigafile

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/LidoCKT/Share-Renew/internal/httpclient"
)

const (
	PlatformName    = "gigafile"
	ChunkCopySize   = 1024 * 1024
	UploadChunkSize = 10 * 1024 * 1024
	UploadWorkers   = 8
	MaxChunkRetries = 5
)

var (
	SiteHomepages     = []string{"https://gigafile.nu/", "https://gigafile.jp/"}
	FallbackLifetimes = []int{5, 7, 14, 30, 60, 100, 150}
	URLPattern        = regexp.MustCompile(`(?i)^https?://\d+\.gigafile\.(?:jp|nu)/([a-z0-9-]+)/?$`)

	reServerVar    = regexp.MustCompile(`var\s+server\s*=\s*"([^"]+)"`)
	reMeterScript  = regexp.MustCompile(`(?i)<script[^>]+src=["']([^"']*gf_meter\.js[^"']*)["']`)
	reListsArray   = regexp.MustCompile(`(?s)lists\s*:\s*\[([^\]]+)\]`)
	reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reLineComment  = regexp.MustCompile(`//[^\r\n]*`)
	rePositiveInt  = regexp.MustCompile(`\b\d+\b`)
)

// StripJSComments removes /* ... */ block comments and // line comments.
func StripJSComments(code string) string {
	code = reBlockComment.ReplaceAllString(code, "")
	code = reLineComment.ReplaceAllString(code, "")
	return code
}

// ParseLifetimesFromJS extracts sorted, deduplicated positive day counts from gf_meter.js.
func ParseLifetimesFromJS(jsText string) []int {
	m := reListsArray.FindStringSubmatch(jsText)
	if len(m) < 2 {
		return nil
	}
	body := StripJSComments(m[1])
	seen := make(map[int]struct{})
	var values []int
	for _, token := range rePositiveInt.FindAllString(body, -1) {
		v, err := strconv.Atoi(token)
		if err != nil || v <= 0 {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		values = append(values, v)
	}
	if len(values) == 0 {
		return nil
	}
	sort.Ints(values)
	return values
}

// SiteConfig holds live upload server and retention options scraped from gigafile.
type SiteConfig struct {
	Server        string
	Lifetimes     []int
	LifetimesLive bool
	Homepage      string
}

func FetchSiteConfig(ctx context.Context, client *http.Client) SiteConfig {
	cfg := SiteConfig{
		Lifetimes: append([]int(nil), FallbackLifetimes...),
	}
	var meterURL string

	for _, candidate := range SiteHomepages {
		resp, err := httpclient.DoGetWithRetry(ctx, client, candidate, 1)
		if err != nil {
			continue
		}
		bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		html := string(bodyBytes)
		finalURL := candidate
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		cfg.Homepage = finalURL

		if m := reServerVar.FindStringSubmatch(html); len(m) >= 2 {
			cfg.Server = m[1]
		}
		if m := reMeterScript.FindStringSubmatch(html); len(m) >= 2 {
			if base, err := url.Parse(finalURL); err == nil {
				if ref, err := url.Parse(m[1]); err == nil {
					meterURL = base.ResolveReference(ref).String()
				}
			}
		}
		if cfg.Server != "" || meterURL != "" {
			break
		}
	}

	if meterURL != "" {
		resp, err := httpclient.DoGetWithRetry(ctx, client, meterURL, 1)
		if err == nil {
			jsBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
			_ = resp.Body.Close()
			if readErr == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if parsed := ParseLifetimesFromJS(string(jsBytes)); len(parsed) > 0 {
					cfg.Lifetimes = parsed
					cfg.LifetimesLive = true
				}
			}
		}
	}
	return cfg
}

// FetchLifetimesForHelp does a short-timeout best-effort lookup for CLI --help.
func FetchLifetimesForHelp(rawProxy string) ([]int, bool) {
	proxyURL := ""
	if rawProxy != "" {
		var err error
		proxyURL, err = httpclient.NormalizeProxyURL(rawProxy)
		if err != nil {
			return append([]int(nil), FallbackLifetimes...), false
		}
	}
	client, err := httpclient.NewHTTPClient(proxyURL, httpclient.HelpFetchTimeout*time.Second)
	if err != nil {
		return append([]int(nil), FallbackLifetimes...), false
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpclient.HelpFetchTimeout*time.Second)
	defer cancel()
	cfg := FetchSiteConfig(ctx, client)
	return cfg.Lifetimes, cfg.LifetimesLive
}
