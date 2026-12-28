package transferit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	PlatformName = "transferit"
)

var (
	// APIEndpoint points to transfer.it's MEGA backend API (overrideable in unit tests).
	APIEndpoint = "https://bt7.api.mega.co.nz/cs"

	// URLPattern matches https://transfer.it/t/<handle>.
	URLPattern = regexp.MustCompile(`(?i)^https?://(?:www\.)?transfer\.it/t/([A-Za-z0-9_-]+)/?$`)

	// GuestLifetimes are the standard expiry days for anonymous guest transfers.
	GuestLifetimes = []int{7, 30, 90}

	// AccountLifetimes include extended expiry options (0 = omit 'e' field, server default/unlimited).
	AccountLifetimes = []int{7, 30, 90, 180, 365, 0}

	// ErrInvalidPassword indicates missing or wrong transfer password (-14).
	ErrInvalidPassword = errors.New("密码错误或缺失（-14）")
	// ErrTransferNotFound indicates transfer does not exist or is not closed yet (-9).
	ErrTransferNotFound = errors.New("链接不存在、已过期或尚未完成上传（-9）")
	// ErrSessionExpired indicates the saved MEGA session is invalid (-15).
	ErrSessionExpired = errors.New("MEGA 会话已过期，请重新登录（-15）")
	// ErrMFARequired indicates the account requires a 2FA code (-26).
	ErrMFARequired = errors.New("该 MEGA 账号开启了二步验证（MFA），请提供验证码")
)

type apiError int

func (e apiError) Error() string {
	switch int(e) {
	case -2:
		return "请求参数无效（-2）"
	case -3:
		return "服务端忙，请稍后重试（-3）"
	case -9:
		return ErrTransferNotFound.Error()
	case -11:
		return "访问被拒绝（-11）"
	case -14:
		return ErrInvalidPassword.Error()
	case -15:
		return ErrSessionExpired.Error()
	case -17:
		return "当前网络流量配额已用尽（-17），请稍后重试"
	case -26:
		return ErrMFARequired.Error()
	default:
		return fmt.Sprintf("transfer.it API 错误: %d", int(e))
	}
}

func mapAPIError(code int) error {
	switch code {
	case -9:
		return ErrTransferNotFound
	case -14:
		return ErrInvalidPassword
	case -15:
		return ErrSessionExpired
	case -26:
		return ErrMFARequired
	default:
		return apiError(code)
	}
}

// API wraps batch JSON requests to transfer.it's /cs endpoint.
type API struct {
	client *http.Client
	sid    string
	seq    atomic.Int64
}

func NewAPI(client *http.Client, sid string) *API {
	a := &API{client: client, sid: sid}
	a.seq.Store(time.Now().UnixNano() & 0x7fffffff)
	return a
}

// Call sends one or more commands in a single JSON array request.
// When xh is non-empty it is attached as ?x=<xh> (do NOT pass xh for anonymous xi peeks!).
func (a *API) Call(ctx context.Context, cmds []map[string]any, xh, pwToken string) ([]json.RawMessage, error) {
	bodyBytes, err := json.Marshal(cmds)
	if err != nil {
		return nil, err
	}

	const maxAttempts = 6
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		q := url.Values{}
		q.Set("id", strconv.FormatInt(a.seq.Add(1), 10))
		if a.sid != "" {
			q.Set("sid", a.sid)
		}
		if xh != "" {
			q.Set("x", xh)
		}
		if pwToken != "" {
			q.Set("pw", pwToken)
		}
		endpoint := APIEndpoint + "?" + q.Encode()

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(len(bodyBytes))

		resp, err := a.client.Do(req)
		if err == nil {
			respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
			_ = resp.Body.Close()
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				err = fmt.Errorf("HTTP %d", resp.StatusCode)
			} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, fmt.Errorf("API 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
			} else {
				trimmed := bytes.TrimSpace(respBytes)
				// Global bare integer error (e.g. -3, -14, -15)
				if code, convErr := strconv.Atoi(string(trimmed)); convErr == nil {
					if code == -3 {
						err = apiError(code)
					} else {
						return nil, mapAPIError(code)
					}
				} else {
					var arr []json.RawMessage
					if je := json.Unmarshal(trimmed, &arr); je != nil {
						return nil, fmt.Errorf("解析 API 响应失败: %w", je)
					}
					return arr, nil
				}
			}
		}
		lastErr = err
		if attempt < maxAttempts-1 {
			wait := time.Duration(300*(1<<attempt)) * time.Millisecond
			if wait > 5*time.Second {
				wait = 5 * time.Second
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

// CreateGuestSession spins up an anonymous ephemeral MEGA account and returns (sid, masterKey).
func CreateGuestSession(ctx context.Context, client *http.Client) (string, []byte, error) {
	masterKey, err := randomBytes(16)
	if err != nil {
		return "", nil, err
	}
	pwKey, err := randomBytes(16)
	if err != nil {
		return "", nil, err
	}
	check, err := randomBytes(16)
	if err != nil {
		return "", nil, err
	}
	encK, err := encryptECB(pwKey, masterKey)
	if err != nil {
		return "", nil, err
	}
	encCheck, err := encryptECB(masterKey, check)
	if err != nil {
		return "", nil, err
	}
	ts := append(append([]byte(nil), check...), encCheck...)

	api := NewAPI(client, "")
	res, err := api.Call(ctx, []map[string]any{{
		"a":  "up",
		"k":  b64Encode(encK),
		"ts": b64Encode(ts),
	}}, "", "")
	if err != nil || len(res) == 0 {
		return "", nil, fmt.Errorf("创建匿名会话失败: %w", err)
	}
	var handle string
	if err := json.Unmarshal(res[0], &handle); err != nil {
		var code int
		if json.Unmarshal(res[0], &code) == nil {
			return "", nil, mapAPIError(code)
		}
		return "", nil, fmt.Errorf("解析匿名账户句柄失败: %w", err)
	}

	res2, err := api.Call(ctx, []map[string]any{{
		"a":    "us",
		"user": handle,
	}}, "", "")
	if err != nil || len(res2) == 0 {
		return "", nil, fmt.Errorf("登录匿名会话失败: %w", err)
	}
	var loginResp struct {
		TSID string `json:"tsid"`
	}
	if err := json.Unmarshal(res2[0], &loginResp); err != nil {
		var code int
		if json.Unmarshal(res2[0], &code) == nil {
			return "", nil, mapAPIError(code)
		}
		return "", nil, fmt.Errorf("解析匿名会话响应失败: %w", err)
	}
	tsidRaw, err := b64Decode(loginResp.TSID)
	if err != nil || len(tsidRaw) != 43 {
		return "", nil, errors.New("匿名会话 tsid 格式无效")
	}
	expectTail, err := encryptECB(masterKey, tsidRaw[0:16])
	if err != nil || !bytes.Equal(expectTail, tsidRaw[27:43]) {
		return "", nil, errors.New("匿名会话校验失败")
	}
	return loginResp.TSID, masterKey, nil
}

// LoginAccount authenticates a MEGA account (supporting v2 and legacy v1 + MFA).
// Returns (sid, masterKey, error).
func LoginAccount(ctx context.Context, client *http.Client, email, password, mfa string) (string, []byte, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return "", nil, errors.New("邮箱和密码不能为空")
	}
	api := NewAPI(client, "")
	res0, err := api.Call(ctx, []map[string]any{{
		"a":    "us0",
		"user": strings.ToLower(email),
	}}, "", "")
	if err != nil || len(res0) == 0 {
		return "", nil, fmt.Errorf("查询 MEGA 登录方式失败: %w", err)
	}
	var info struct {
		V int    `json:"v"`
		S string `json:"s"`
	}
	if err := json.Unmarshal(res0[0], &info); err != nil {
		var code int
		if json.Unmarshal(res0[0], &code) == nil {
			return "", nil, mapAPIError(code)
		}
		return "", nil, fmt.Errorf("解析 us0 响应失败: %w", err)
	}

	var pwKey []byte
	var uh string
	if info.V == 2 {
		pwKey, uh, err = DeriveLoginV2(password, info.S)
	} else {
		pwKey, uh, err = DeriveLoginV1(email, password)
	}
	if err != nil {
		return "", nil, err
	}

	cmd := map[string]any{
		"a":    "us",
		"user": strings.ToLower(email),
		"uh":   uh,
	}
	if strings.TrimSpace(mfa) != "" {
		cmd["mfa"] = strings.TrimSpace(mfa)
	}
	res1, err := api.Call(ctx, []map[string]any{cmd}, "", "")
	if err != nil || len(res1) == 0 {
		return "", nil, err
	}
	var code int
	if json.Unmarshal(res1[0], &code) == nil {
		return "", nil, mapAPIError(code)
	}
	var login struct {
		K     string `json:"k"`
		PrivK string `json:"privk"`
		CSID  string `json:"csid"`
	}
	if err := json.Unmarshal(res1[0], &login); err != nil {
		return "", nil, fmt.Errorf("解析 MEGA 登录响应失败: %w", err)
	}
	encMK, err := b64Decode(login.K)
	if err != nil {
		return "", nil, err
	}
	masterKey, err := decryptECB(pwKey, encMK)
	if err != nil {
		return "", nil, err
	}
	sid, err := DecryptSessionCSID(masterKey, login.PrivK, login.CSID)
	if err != nil {
		return "", nil, err
	}
	return sid, masterKey, nil
}

// TransferMeta holds decoded metadata returned by anonymous xi peek.
type TransferMeta struct {
	Title       string
	Message     string
	HasPassword bool
	TotalBytes  int64
	FileCount   int
	FolderCount int
	ZipHandle   string
	ZipProgress int
}

// FetchTransferMeta executes the anonymous xi peek (NO x= query param!).
func (a *API) FetchTransferMeta(ctx context.Context, xh string) (*TransferMeta, error) {
	res, err := a.Call(ctx, []map[string]any{{
		"a":  "xi",
		"xh": xh,
	}}, "", "")
	if err != nil || len(res) == 0 {
		return nil, err
	}
	var code int
	if json.Unmarshal(res[0], &code) == nil {
		return nil, mapAPIError(code)
	}
	var raw struct {
		T    string  `json:"t"`
		M    string  `json:"m"`
		PW   any     `json:"pw"`
		Size []int64 `json:"size"`
		Z    string  `json:"z"`
		ZP   int     `json:"zp"`
	}
	if err := json.Unmarshal(res[0], &raw); err != nil {
		return nil, fmt.Errorf("解析 xi 响应失败: %w", err)
	}
	meta := &TransferMeta{
		HasPassword: isTruthy(raw.PW),
		ZipHandle:   raw.Z,
		ZipProgress: raw.ZP,
	}
	if raw.T != "" {
		if dec, err := b64Decode(raw.T); err == nil {
			meta.Title = string(dec)
		} else {
			meta.Title = raw.T
		}
	}
	if raw.M != "" {
		if dec, err := b64Decode(raw.M); err == nil {
			meta.Message = string(dec)
		} else {
			meta.Message = raw.M
		}
	}
	if len(raw.Size) >= 3 {
		meta.TotalBytes = raw.Size[0]
		meta.FileCount = int(raw.Size[1])
		meta.FolderCount = int(raw.Size[2])
	}
	return meta, nil
}

func isTruthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		return t != "" && t != "0"
	default:
		return false
	}
}

type rawNode struct {
	H string `json:"h"`
	P string `json:"p"`
	T int    `json:"t"` // 0=file, 1=folder
	A string `json:"a"`
	K string `json:"k"`
	S int64  `json:"s"`
}

func (a *API) ListNodes(ctx context.Context, xh, pwToken string) ([]rawNode, error) {
	res, err := a.Call(ctx, []map[string]any{{
		"a": "f",
		"c": 1,
		"r": 1,
	}}, xh, pwToken)
	if err != nil || len(res) == 0 {
		return nil, err
	}
	var code int
	if json.Unmarshal(res[0], &code) == nil {
		return nil, mapAPIError(code)
	}
	var body struct {
		F []rawNode `json:"f"`
	}
	if err := json.Unmarshal(res[0], &body); err != nil {
		return nil, fmt.Errorf("解析节点列表失败: %w", err)
	}
	return body.F, nil
}

func (a *API) GetDownloadURL(ctx context.Context, nodeHandle, xh, pwToken string) (string, int64, error) {
	urls, sizes, err := a.GetDownloadURLsBatch(ctx, []string{nodeHandle}, xh, pwToken)
	if err != nil {
		return "", 0, err
	}
	return urls[0], sizes[0], nil
}

func (a *API) GetDownloadURLsBatch(ctx context.Context, handles []string, xh, pwToken string) ([]string, []int64, error) {
	cmds := make([]map[string]any, len(handles))
	for i, h := range handles {
		cmds[i] = map[string]any{
			"a":   "g",
			"n":   h,
			"g":   1,
			"pt":  1,
			"ssl": 1,
		}
	}
	res, err := a.Call(ctx, cmds, xh, pwToken)
	if err != nil {
		return nil, nil, err
	}
	if len(res) != len(handles) {
		return nil, nil, fmt.Errorf("批量获取下载链接数量不匹配: %d vs %d", len(res), len(handles))
	}
	urls := make([]string, len(handles))
	sizes := make([]int64, len(handles))
	for i, raw := range res {
		var code int
		if json.Unmarshal(raw, &code) == nil {
			return nil, nil, mapAPIError(code)
		}
		var gResp struct {
			G string `json:"g"`
			S int64  `json:"s"`
		}
		if err := json.Unmarshal(raw, &gResp); err != nil {
			return nil, nil, fmt.Errorf("解析 g 响应失败: %w", err)
		}
		urls[i] = gResp.G
		sizes[i] = gResp.S
	}
	return urls, sizes, nil
}
