package httpclient

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

const (
	DefaultTimeout    = 30
	HelpFetchTimeout  = 3
	MaxRequestRetries = 5
	TempDirName       = "share-renew-temp"
)

// SupportedProxySchemes enumerates accepted proxy URL schemes.
var SupportedProxySchemes = []string{"socks5h", "socks5", "socks4a", "socks4", "http", "https"}

// NormalizeProxyURL trims raw input, defaults bare host:port to socks5h://,
// and validates the scheme.
func NormalizeProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "socks5h://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("无效的代理地址 %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	ok := false
	for _, s := range SupportedProxySchemes {
		if scheme == s {
			ok = true
			break
		}
	}
	if !ok {
		return "", fmt.Errorf("不支持的代理协议 %q，支持: %s", scheme+"://", strings.Join(SupportedProxySchemes, ", "))
	}
	if u.Host == "" {
		return "", fmt.Errorf("代理地址缺少主机或端口: %q", raw)
	}
	u.Scheme = scheme
	return u.String(), nil
}

// NewHTTPClient creates an *http.Client with CookieJar, optional proxy, and
// connection/response-header timeouts that do not kill large streaming transfers.
func NewHTTPClient(proxyURL string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout * time.Second
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	baseDialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           baseDialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   24,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}

	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, fmt.Errorf("解析代理地址失败: %w", err)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			transport.Proxy = http.ProxyURL(u)
		case "socks5h", "socks5":
			transport.Proxy = nil
			var auth *proxy.Auth
			if u.User != nil {
				pw, _ := u.User.Password()
				auth = &proxy.Auth{
					User:     u.User.Username(),
					Password: pw,
				}
			}
			d, err := proxy.SOCKS5("tcp", u.Host, auth, baseDialer)
			if err != nil {
				return nil, fmt.Errorf("初始化 SOCKS5 代理失败: %w", err)
			}
			remoteDNS := strings.ToLower(u.Scheme) == "socks5h"
			if cd, ok := d.(proxy.ContextDialer); ok {
				transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					if !remoteDNS {
						addr, err = resolveHostLocally(ctx, addr)
						if err != nil {
							return nil, err
						}
					}
					return cd.DialContext(ctx, network, addr)
				}
			} else {
				transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					if !remoteDNS {
						addr, err = resolveHostLocally(ctx, addr)
						if err != nil {
							return nil, err
						}
					}
					return d.Dial(network, addr)
				}
			}
		case "socks4", "socks4a":
			transport.Proxy = nil
			userID := ""
			if u.User != nil {
				userID = u.User.Username()
			}
			d := &socks4Dialer{
				proxyAddr: u.Host,
				userID:    userID,
				remoteDNS: strings.ToLower(u.Scheme) == "socks4a",
				timeout:   timeout,
			}
			transport.DialContext = d.DialContext
		default:
			return nil, fmt.Errorf("不支持的代理协议: %s", u.Scheme)
		}
	}

	return &http.Client{
		Jar:       jar,
		Transport: transport,
	}, nil
}

func resolveHostLocally(ctx context.Context, addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	if net.ParseIP(host) != nil {
		return addr, nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return "", fmt.Errorf("本地解析域名 %s 失败: %w", host, err)
	}
	if len(ips) == 0 {
		return "", fmt.Errorf("未找到域名 %s 的 IP", host)
	}
	return net.JoinHostPort(ips[0].IP.String(), port), nil
}

// DoGetWithRetry performs an HTTP GET with bounded exponential backoff retries.
func DoGetWithRetry(ctx context.Context, client *http.Client, rawURL string, retries int) (*http.Response, error) {
	if retries < 0 {
		retries = 0
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if attempt < retries {
			wait := time.Duration(200*(1<<attempt)) * time.Millisecond
			if wait > 3*time.Second {
				wait = 3 * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return nil, lastErr
}

// BytesToSizeStr formats a byte count using base-1024 units.
func BytesToSizeStr(b int64) string {
	if b <= 0 {
		return "0B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	i := int(math.Floor(math.Log(float64(b)) / math.Log(1024)))
	if i >= len(units) {
		i = len(units) - 1
	}
	p := math.Pow(1024, float64(i))
	return fmt.Sprintf("%.2f %s", float64(b)/p, units[i])
}

// ParseSizeBytes parses a positive size string into bytes using base-1024 units
// (consistent with BytesToSizeStr). Whitespace is trimmed and matching is
// case-insensitive. A bare positive integer (e.g. "20") is interpreted as MiB.
// Supported suffixes: B, K, KB, KiB, M, MB, MiB, G, GB, GiB.
func ParseSizeBytes(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("大小不能为空")
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("无效的大小格式 %q（需为正整数，可选单位 B/K/KB/KiB/M/MB/MiB/G/GB/GiB）", raw)
	}
	numStr := s[:i]
	unit := strings.ToLower(strings.TrimSpace(s[i:]))

	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("无效的大小数值 %q: %w", raw, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("大小必须大于 0: %q", raw)
	}

	var mult int64
	switch unit {
	case "", "m", "mb", "mib":
		mult = 1024 * 1024
	case "b":
		mult = 1
	case "k", "kb", "kib":
		mult = 1024
	case "g", "gb", "gib":
		mult = 1024 * 1024 * 1024
	default:
		return 0, fmt.Errorf("不支持的大小单位 %q（支持 B/K/KB/KiB/M/MB/MiB/G/GB/GiB）", s[i:])
	}

	if n > math.MaxInt64/mult {
		return 0, fmt.Errorf("大小数值溢出: %q", raw)
	}
	return n * mult, nil
}

// FormatInts joins integer values with sep.
func FormatInts(values []int, sep string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fmt.Sprintf("%d", v)
	}
	return strings.Join(parts, sep)
}

// MaxInt returns the largest integer in values (0 when empty).
func MaxInt(values []int) int {
	if len(values) == 0 {
		return 0
	}
	m := values[0]
	for _, v := range values[1:] {
		if v > m {
			m = v
		}
	}
	return m
}

// ContainsInt reports whether target is present in values.
func ContainsInt(values []int, target int) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}
