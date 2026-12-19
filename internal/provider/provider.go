// Package provider reads the account balance of an upstream relay site.
//
// Every adapter answers one question: how much money is left on the whole
// account. Per-key quotas are reported with their own kind so they are never
// mistaken for the account balance.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/netguard"
)

// Balance kinds.
const (
	KindWallet       = "wallet"       // prepaid money on the account
	KindSubscription = "subscription" // resetting allowance of a plan
	KindKeyQuota     = "key_quota"    // limit of one API key, not the account
	KindTokens       = "tokens"       // native token units, no money value
)

// Target describes one account on one site.
type Target struct {
	BaseURL       string
	Secret        string
	LoginEmail    string
	LoginPassword string
	AuthMode      string // auto | bearer | raw
	UserAgent     string
	// SessionCache lets an adapter keep a short-lived session between
	// fetches, so a panel login is not repeated on every poll. It belongs to
	// one account; nil disables caching.
	SessionCache *sync.Map
}

// Balance is the normalized result of one fetch.
type Balance struct {
	Kind      string          `json:"kind"`
	Remaining *float64        `json:"remaining"`
	Used      *float64        `json:"used"`
	Unit      string          `json:"unit"`
	SiteFX    *float64        `json:"site_fx"`
	Label     string          `json:"label"`
	Raw       json.RawMessage `json:"raw"`
}

// Fetcher is implemented by every site adapter.
type Fetcher interface {
	Name() string
	DisplayName() string
	Fetch(ctx context.Context, hc *http.Client, t Target) (*Balance, error)
}

// AuthError means the credential was rejected and will stay rejected until a
// human replaces it.
type AuthError struct {
	Status  int
	Message string
}

func (e *AuthError) Error() string {
	return fmt.Sprintf("凭据被拒绝（HTTP %d）：%s", e.Status, e.Message)
}

// StatusError is any other unexpected upstream answer.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("上游返回 HTTP %d：%s", e.Status, e.Message)
}

// IsAuth reports whether err is a credential failure.
func IsAuth(err error) bool {
	var a *AuthError
	return errors.As(err, &a)
}

var fetchers = map[string]Fetcher{
	"newapi":  newAPI{},
	"sub2api": sub2API{},
}

// Get returns the adapter registered under name.
func Get(name string) (Fetcher, error) {
	f, ok := fetchers[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", name)
	}
	return f, nil
}

// Names lists the supported provider identifiers.
func Names() []string { return []string{"newapi", "sub2api"} }

// NormalizeBaseURL validates a site address and returns it without a query,
// fragment or trailing slash. A missing scheme defaults to https.
func NormalizeBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("站点地址不能为空")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("站点地址无法解析：%w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("站点地址必须是 http 或 https")
	}
	if u.Host == "" {
		return "", errors.New("站点地址缺少主机名")
	}
	if u.User != nil {
		return "", errors.New("站点地址不能包含用户名或密码")
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// Host returns the host part of a normalized base URL, for grouping.
func Host(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

func getJSON(ctx context.Context, hc *http.Client, rawURL string, headers map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	return do(hc, req, headers)
}

func postJSON(ctx context.Context, hc *http.Client, rawURL string, payload any, headers map[string]string) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(string(body)))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return do(hc, req, headers)
}

func do(hc *http.Client, req *http.Request, headers map[string]string) (int, []byte, error) {
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	client := hc
	if client == nil {
		client = netguard.NewClient(netguard.NewTransport(false), 30*time.Second)
	}
	if client.CheckRedirect == nil {
		// Copy the client and install our policy, so a caller that passes a
		// plain client cannot make credentials follow a redirect elsewhere.
		c := *client
		c.CheckRedirect = netguard.SameHostRedirect
		client = &c
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			// The URL may carry a credential, so only the host is reported.
			return 0, nil, fmt.Errorf("请求 %s 失败：%w", req.URL.Host, ue.Err)
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func decodeObject(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("empty JSON object")
	}
	return obj, nil
}

func num(m map[string]any, key string) *float64 {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return nil
		}
		return &f
	case float64:
		return &x
	case string:
		// The whole string must be a number. A loose parse would accept
		// "12abc" and turn an unknown balance into a wrong one.
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return &f
		}
	}
	return nil
}

func str(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func sub(m map[string]any, key string) (map[string]any, bool) {
	v, ok := m[key].(map[string]any)
	return v, ok
}

func snippet(body []byte) string {
	s := strings.Join(strings.Fields(string(body)), " ")
	if s == "" {
		return "(空响应)"
	}
	// Cut on a rune boundary so a multi-byte character is never split.
	r := []rune(s)
	if len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// scrub removes a credential from text that came from an upstream response.
// A relay site can echo the submitted token or password in an error body, and
// that text is stored, shown and sent to notification channels.
func scrub(s string, secrets ...string) string {
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if len(secret) < 4 {
			continue
		}
		s = strings.ReplaceAll(s, secret, "[已隐藏]")
		s = strings.ReplaceAll(s, url.QueryEscape(secret), "[已隐藏]")
	}
	return s
}

// pickMap copies the listed keys into a new object, skipping missing ones, so
// stored raw payloads never carry unrelated personal data.
func pickMap(m map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

// pick is pickMap followed by JSON encoding.
func pick(m map[string]any, keys ...string) json.RawMessage {
	return encode(pickMap(m, keys...))
}

// encode marshals a map whose values came from decoded JSON.
func encode(m map[string]any) json.RawMessage {
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}
