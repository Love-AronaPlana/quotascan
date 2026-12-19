package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// newAPI reads New API and one-api style sites through the dashboard API.
//
// Both the current scoped access tokens (nap_…) and the legacy system access
// token authenticate the same way, so one request path covers old and new
// deployments. The legacy token is sent without the Bearer prefix on retry,
// because some older forks parse the header literally.
type newAPI struct{}

func (newAPI) Name() string        { return "newapi" }
func (newAPI) DisplayName() string { return "New API" }

const defaultQuotaPerUnit = 500000.0

func (newAPI) Fetch(ctx context.Context, hc *http.Client, t Target) (*Balance, error) {
	base := strings.TrimRight(t.BaseURL, "/")
	headers := map[string]string{"User-Agent": t.UserAgent}

	st, body, err := getJSON(ctx, hc, base+"/api/status", headers)
	if err != nil {
		return nil, fmt.Errorf("读取 /api/status 失败：%w", err)
	}
	if st != http.StatusOK {
		return nil, &StatusError{Status: st, Message: scrub(snippet(body), t.Secret)}
	}
	statusObj, err := decodeObject(body)
	if err != nil {
		return nil, fmt.Errorf("/api/status 返回的不是 JSON：%w", err)
	}
	if d, ok := sub(statusObj, "data"); ok {
		statusObj = d
	}

	quotaPerUnit := defaultQuotaPerUnit
	if v := num(statusObj, "quota_per_unit"); v != nil && *v > 0 {
		quotaPerUnit = *v
	}
	display := strings.ToUpper(str(statusObj, "quota_display_type"))
	if display == "" {
		if b, ok := statusObj["display_in_currency"].(bool); ok && b {
			display = "CNY"
		}
	}
	siteFX := num(statusObj, "usd_exchange_rate")
	if siteFX != nil && *siteFX <= 0 {
		siteFX = nil
	}

	self, err := fetchSelf(ctx, hc, base, t, headers)
	if err != nil {
		return nil, err
	}

	quota := num(self, "quota")
	if quota == nil {
		return nil, errors.New("/api/user/self 响应里没有 quota 字段，无法确认是 New API 站点")
	}
	used := num(self, "used_quota")

	raw := pickMap(self, "id", "username", "group", "quota", "used_quota",
		"request_count", "status")
	raw["quota_per_unit"] = quotaPerUnit
	raw["quota_display_type"] = display
	raw["usd_exchange_rate"] = siteFX
	bal := &Balance{
		Kind:   KindWallet,
		Unit:   "USD",
		SiteFX: siteFX,
		Label:  str(self, "username"),
		Raw:    encode(raw),
	}
	if strings.Contains(display, "TOKEN") {
		bal.Kind = KindTokens
		bal.Unit = "tokens"
		bal.Remaining = quota
		bal.Used = used
		bal.SiteFX = nil
		return bal, nil
	}
	remaining := *quota / quotaPerUnit
	bal.Remaining = &remaining
	if used != nil {
		u := *used / quotaPerUnit
		bal.Used = &u
	}
	return bal, nil
}

// fetchSelf calls /api/user/self, retrying with the raw header value when a
// Bearer token is rejected on an older deployment.
func fetchSelf(ctx context.Context, hc *http.Client, base string, t Target, headers map[string]string) (map[string]any, error) {
	mode := strings.ToLower(strings.TrimSpace(t.AuthMode))
	attempts := []string{"bearer", "raw"}
	switch mode {
	case "bearer", "raw":
		attempts = []string{mode}
	}

	var lastErr error
	for _, attempt := range attempts {
		h := make(map[string]string, len(headers)+1)
		for k, v := range headers {
			h[k] = v
		}
		if attempt == "bearer" {
			h["Authorization"] = "Bearer " + t.Secret
		} else {
			h["Authorization"] = t.Secret
		}
		st, body, err := getJSON(ctx, hc, base+"/api/user/self", h)
		if err != nil {
			return nil, fmt.Errorf("读取 /api/user/self 失败：%w", err)
		}
		if st == http.StatusUnauthorized || st == http.StatusForbidden {
			// The upstream body is not echoed: it can contain the submitted
			// token or account details, and this text is stored and notified.
			lastErr = &AuthError{Status: st, Message: "上游拒绝了凭据"}
			continue
		}
		if st != http.StatusOK {
			return nil, &StatusError{Status: st, Message: scrub(messageOf(body), t.Secret)}
		}
		obj, err := decodeObject(body)
		if err != nil {
			return nil, fmt.Errorf("/api/user/self 返回的不是 JSON：%s", scrub(snippet(body), t.Secret))
		}
		if ok, has := obj["success"].(bool); has && !ok {
			return nil, errors.New("/api/user/self 返回失败：" + scrub(messageOf(body), t.Secret))
		}
		if d, ok := sub(obj, "data"); ok {
			return d, nil
		}
		if _, ok := obj["quota"]; ok {
			return obj, nil
		}
		return nil, errors.New("/api/user/self 响应结构无法识别")
	}
	return nil, lastErr
}

func messageOf(body []byte) string {
	if obj, err := decodeObject(body); err == nil {
		if msg := str(obj, "message"); msg != "" {
			return msg
		}
		if errObj, ok := sub(obj, "error"); ok {
			if msg := str(errObj, "message"); msg != "" {
				return msg
			}
		}
	}
	return snippet(body)
}
