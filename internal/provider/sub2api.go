package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// sub2API reads the wallet balance through the gateway endpoint /v1/usage,
// which authenticates with an ordinary API key and skips billing checks, so
// it keeps answering when the balance is zero or the key has expired.
type sub2API struct{}

func (sub2API) Name() string        { return "sub2api" }
func (sub2API) DisplayName() string { return "Sub2API" }

type panelSession struct {
	token   string
	expires time.Time
	// key is the site and login the token was issued for. A token is never
	// reused for another site or another panel account.
	key string
}

// panelTokenTTL is how long a cached panel token is reused. Panel tokens are
// usually valid for hours, so a short window collapses a burst of fetches
// into one login while limiting how long a revoked token stays in use.
const panelTokenTTL = 10 * time.Minute

func (sub2API) Fetch(ctx context.Context, hc *http.Client, t Target) (*Balance, error) {
	root := strings.TrimRight(t.BaseURL, "/")
	// Accept the OpenAI-style base URL that ends in /v1.
	root = strings.TrimSuffix(root, "/v1")
	headers := map[string]string{
		"User-Agent":    t.UserAgent,
		"Authorization": "Bearer " + t.Secret,
	}

	st, body, err := getJSON(ctx, hc, root+"/v1/usage?days=1", headers)
	if err != nil {
		return nil, fmt.Errorf("读取 /v1/usage 失败：%w", err)
	}
	switch st {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &AuthError{Status: st, Message: "上游拒绝了凭据"}
	case http.StatusNotFound:
		return nil, &StatusError{Status: st, Message: "没有 /v1/usage 接口，请确认这是 Sub2API 站点"}
	case http.StatusOK:
	default:
		return nil, &StatusError{Status: st, Message: scrub(messageOf(body), t.Secret)}
	}

	obj, err := decodeObject(body)
	if err != nil {
		return nil, fmt.Errorf("/v1/usage 返回的不是 JSON：%s", scrub(snippet(body), t.Secret))
	}
	bal := &Balance{
		Unit: "USD",
		Raw: pick(obj, "mode", "isValid", "status", "planName", "remaining", "balance",
			"unit", "quota", "subscription", "expires_at"),
	}

	switch mode := str(obj, "mode"); mode {
	case "unrestricted":
		if balance := num(obj, "balance"); balance != nil {
			bal.Kind = KindWallet
			bal.Remaining = balance
			if rem := num(obj, "remaining"); rem != nil {
				bal.Remaining = rem
			}
			bal.Label = str(obj, "planName")
			return bal, nil
		}
		if _, ok := sub(obj, "subscription"); ok {
			bal.Kind = KindSubscription
			bal.Label = str(obj, "planName")
			// -1 means no limit is configured on any window.
			if rem := num(obj, "remaining"); rem != nil && *rem >= 0 {
				bal.Remaining = rem
			}
			return bal, nil
		}
		if rem := num(obj, "remaining"); rem != nil && *rem >= 0 {
			bal.Kind = KindWallet
			bal.Remaining = rem
			return bal, nil
		}
		return nil, errors.New("/v1/usage 返回 unrestricted，但没有 balance 或 subscription 字段")

	case "quota_limited":
		// The key carries its own quota or rate limit, so /v1/usage reports
		// the key, not the account. Fall back to the panel login when the
		// account has one configured.
		if t.LoginEmail != "" && t.LoginPassword != "" {
			return fetchViaPanelLogin(ctx, hc, root, t, t.SessionCache)
		}
		bal.Kind = KindKeyQuota
		bal.Label = "单个 Key 的配额（不是账户余额）"
		if q, ok := sub(obj, "quota"); ok {
			bal.Remaining = num(q, "remaining")
		}
		return bal, nil

	default:
		return nil, fmt.Errorf("/v1/usage 返回了未知的 mode：%q", mode)
	}
}

// fetchViaPanelLogin signs in to the panel and reads the wallet balance.
// It is only used when the API key cannot see the account balance.
func fetchViaPanelLogin(ctx context.Context, hc *http.Client, root string, t Target, cache *sync.Map) (*Balance, error) {
	key := root + "\x00" + t.LoginEmail
	token := cachedPanelToken(cache, key)
	if token == "" {
		var err error
		token, err = panelLogin(ctx, hc, root, t)
		if err != nil {
			return nil, err
		}
		storePanelToken(cache, key, token)
	}
	bal, err := fetchPanelBalance(ctx, hc, root, t, token)
	if err != nil && IsAuth(err) {
		// Only a rejected session is worth signing in for again. A network
		// failure or a cancelled request would just double the load on a
		// panel that may be rate limiting its logins.
		fresh, loginErr := panelLogin(ctx, hc, root, t)
		if loginErr != nil {
			clearPanelToken(cache)
			return nil, loginErr
		}
		storePanelToken(cache, key, fresh)
		bal, err = fetchPanelBalance(ctx, hc, root, t, fresh)
		if err != nil {
			clearPanelToken(cache)
		}
		return bal, err
	}
	return bal, err
}

// storePanelToken remembers a panel token for one account. A nil cache, used
// by tests and one-off calls, simply stores nothing.
func storePanelToken(cache *sync.Map, key, token string) {
	if cache == nil {
		return
	}
	cache.Store("token", panelSession{
		token: token, key: key, expires: time.Now().Add(panelTokenTTL),
	})
}

func clearPanelToken(cache *sync.Map) {
	if cache == nil {
		return
	}
	cache.Delete("token")
}

// cachedPanelToken returns the stored token only when it was issued for the
// same site and the same panel login. After an edit of either, the old token
// is dropped instead of being sent to the new destination.
func cachedPanelToken(cache *sync.Map, key string) string {
	if cache == nil {
		return ""
	}
	v, ok := cache.Load("token")
	if !ok {
		return ""
	}
	s, ok := v.(panelSession)
	if !ok || s.key != key || time.Now().After(s.expires) {
		cache.Delete("token")
		return ""
	}
	return s.token
}

func panelLogin(ctx context.Context, hc *http.Client, root string, t Target) (string, error) {
	headers := map[string]string{"User-Agent": t.UserAgent}
	st, body, err := postJSON(ctx, hc, root+"/api/v1/auth/login", map[string]string{
		"email":    t.LoginEmail,
		"password": t.LoginPassword,
	}, headers)
	if err != nil {
		return "", fmt.Errorf("面板登录失败：%w", err)
	}
	if st == http.StatusUnauthorized || st == http.StatusForbidden {
		return "", &AuthError{Status: st, Message: "面板账号或密码被拒绝"}
	}
	if st != http.StatusOK {
		return "", &StatusError{Status: st, Message: "面板登录失败"}
	}
	obj, err := decodeObject(body)
	if err != nil {
		return "", fmt.Errorf("面板登录返回的不是 JSON：%s",
			scrub(snippet(body), t.LoginEmail, t.LoginPassword))
	}
	data, _ := sub(obj, "data")
	if data == nil {
		data = obj
	}
	if flag, ok := data["requires_2fa"].(bool); ok && flag {
		return "", errors.New("面板账号开启了两步验证，无法自动登录；请改用不带额度限制的 API Key")
	}
	token := str(data, "access_token")
	if token == "" {
		return "", errors.New("面板登录响应里没有 access_token")
	}
	return token, nil
}

func fetchPanelBalance(ctx context.Context, hc *http.Client, root string, t Target, token string) (*Balance, error) {
	h := map[string]string{"User-Agent": t.UserAgent, "Authorization": "Bearer " + token}
	st, body, err := getJSON(ctx, hc, root+"/api/v1/auth/me", h)
	if err != nil {
		return nil, fmt.Errorf("读取 /api/v1/auth/me 失败：%w", err)
	}
	if st == http.StatusUnauthorized || st == http.StatusForbidden {
		return nil, &AuthError{Status: st, Message: "面板会话已失效"}
	}
	if st != http.StatusOK {
		return nil, &StatusError{Status: st,
			Message: "/api/v1/auth/me 返回：" + scrub(messageOf(body), t.Secret, t.LoginPassword, token)}
	}
	me, err := decodeObject(body)
	if err != nil {
		return nil, fmt.Errorf("/api/v1/auth/me 返回的不是 JSON：%s",
			scrub(snippet(body), t.Secret, t.LoginPassword, token))
	}
	if d, ok := sub(me, "data"); ok {
		me = d
	}
	balance := num(me, "balance")
	if balance == nil {
		return nil, errors.New("/api/v1/auth/me 响应里没有 balance 字段")
	}
	return &Balance{
		Kind:      KindWallet,
		Unit:      "USD",
		Remaining: balance,
		Label:     str(me, "username"),
		Raw:       pick(me, "id", "username", "balance", "frozen_balance", "total_recharged", "status"),
	}, nil
}
