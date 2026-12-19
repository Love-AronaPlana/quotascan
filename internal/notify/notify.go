// Package notify delivers alert messages to the configured channels.
//
// The generic webhook is the primary channel. The other kinds exist so a site
// can be wired to a chat bot without an extra relay; each one only needs an
// endpoint and, for some, a secret.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/netguard"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// Event is one notification.
type Event struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	Severity string `json:"severity"`
	Rule     string `json:"rule"`
	Account  string `json:"account"`
	Site     string `json:"site"`
	At       int64  `json:"at"`
	Values   []KV   `json:"values,omitempty"`
	Link     string `json:"link,omitempty"`
	// StatusLink is the token-protected read-only page with the live
	// balances. It is a separate field so a channel that renders HTML can
	// offer a button without exposing the token inside the visible text.
	StatusLink string `json:"status_link,omitempty"`
}

// KV is one labelled value shown in the message.
type KV struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Sender delivers events to one channel.
type Sender struct {
	client       *http.Client
	allowPrivate bool
}

// New builds a Sender with a bounded HTTP client. allowPrivate permits
// channel endpoints on the machine itself or on a private network; it is off
// by default because such an endpoint turns the dashboard into a reader for
// internal services.
func New(timeout time.Duration, allowPrivate bool) *Sender {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Sender{
		client:       netguard.NewClient(netguard.NewTransport(allowPrivate), timeout),
		allowPrivate: allowPrivate,
	}
}

// Send delivers ev through the given channel configuration.
func (s *Sender) Send(ctx context.Context, ch store.Channel, sec store.ChannelSecrets, ev Event) error {
	if ev.At == 0 {
		ev.At = time.Now().Unix()
	}
	err := s.send(ctx, ch, sec, ev)
	if err != nil {
		// The error text is stored in the dashboard and written to the log,
		// so it must not carry a bot token, a signing key or any endpoint
		// query string.
		return fmt.Errorf("推送失败：%s", redact(err.Error(), sec))
	}
	return nil
}

func (s *Sender) send(ctx context.Context, ch store.Channel, sec store.ChannelSecrets, ev Event) error {
	switch ch.Kind {
	case store.ChannelWebhook:
		return s.sendWebhook(ctx, sec, ev)
	case store.ChannelTelegram:
		return s.sendTelegram(ctx, sec, ev)
	case store.ChannelFeishu:
		return s.sendFeishu(ctx, sec, ev)
	case store.ChannelDingTalk:
		return s.sendDingTalk(ctx, sec, ev)
	case store.ChannelWeCom:
		return s.sendWeCom(ctx, sec, ev)
	case store.ChannelBark:
		return s.sendBark(ctx, sec, ev)
	case store.ChannelGotify:
		return s.sendGotify(ctx, sec, ev)
	case store.ChannelSMTP:
		return s.sendSMTP(ctx, ch, sec, ev, s.allowPrivate)
	case store.ChannelWxPusher:
		return s.sendWxPusher(ctx, sec, ev)
	default:
		return fmt.Errorf("unsupported channel kind %q", ch.Kind)
	}
}

// redact removes every secret of a channel from a message.
func redact(msg string, sec store.ChannelSecrets) string {
	for _, secret := range []string{sec.Secret, sec.Endpoint} {
		// Anything shorter than four characters is not a credential and
		// replacing it would only mangle the message.
		if secret == "" || len(secret) < 4 {
			continue
		}
		msg = strings.ReplaceAll(msg, secret, "[已隐藏]")
	}
	// Catch URL-encoded and raw query values that were appended at send time.
	for _, key := range []string{"token", "access_token", "sign", "key", "bot_token", "api_key"} {
		for _, value := range queryValues(sec.Endpoint, key) {
			if len(value) >= 8 {
				msg = strings.ReplaceAll(msg, value, "[已隐藏]")
				msg = strings.ReplaceAll(msg, url.QueryEscape(value), "[已隐藏]")
			}
		}
	}
	return msg
}

// queryValues returns the values of one query parameter in a URL.
func queryValues(raw, key string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	return u.Query()[key]
}

// Text renders the event as a plain text message.
func (e Event) Text() string {
	var b strings.Builder
	b.WriteString(e.Title)
	if e.Account != "" {
		b.WriteString("\n账号：" + e.Account)
	}
	if e.Site != "" {
		b.WriteString("\n站点：" + e.Site)
	}
	if e.Body != "" {
		b.WriteString("\n" + e.Body)
	}
	for _, kv := range e.Values {
		b.WriteString("\n" + kv.Label + "：" + kv.Value)
	}
	b.WriteString("\n时间：" + time.Unix(e.At, 0).Format("2006-01-02 15:04:05"))
	return b.String()
}

func (s *Sender) post(ctx context.Context, endpoint, contentType string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		// The endpoint may embed a token, so the parse error is not echoed.
		return errors.New("推送地址无法解析，请检查渠道配置")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "QuotaScan/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			// The URL may carry a bot token or an access token, so only the
			// host and the underlying cause are reported.
			return fmt.Errorf("请求 %s 失败：%w", req.URL.Host, ue.Err)
		}
		return fmt.Errorf("请求失败：%w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, compact(respBody, 200))
	}
	// Chat platforms answer 200 with an error code in the body.
	if code, msg, ok := platformError(respBody); ok && code != 0 {
		return fmt.Errorf("平台返回错误 %d: %s", code, msg)
	}
	return nil
}

func platformError(body []byte) (int, string, bool) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return 0, "", false
	}
	for _, key := range []string{"code", "errcode", "error_code"} {
		v, ok := obj[key]
		if !ok {
			continue
		}
		n, ok := toInt(v)
		if !ok {
			continue
		}
		msg := ""
		for _, mk := range []string{"message", "errmsg", "msg", "error"} {
			if s, ok := obj[mk].(string); ok && s != "" {
				msg = s
				break
			}
		}
		// Feishu and DingTalk use 0 for success, Gotify uses 200.
		if key == "code" && n == 200 {
			return 0, "", false
		}
		return n, msg, true
	}
	return 0, "", false
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		if x == math.Trunc(x) {
			return int(x), true
		}
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err == nil {
			return n, true
		}
	case json.Number:
		n, err := x.Int64()
		if err == nil {
			return int(n), true
		}
	}
	return 0, false
}

func compact(b []byte, max int) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if s == "" {
		return "(空响应)"
	}
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

func (s *Sender) sendWebhook(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	headers := map[string]string{}
	if sec.Secret != "" {
		// The signature lets the receiver verify the message came from us.
		mac := hmac.New(sha256.New, []byte(sec.Secret))
		mac.Write([]byte(strconv.FormatInt(ev.At, 10)))
		mac.Write([]byte("."))
		mac.Write(body)
		headers["X-QuotaScan-Signature"] = "sha256=" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		headers["X-QuotaScan-Timestamp"] = strconv.FormatInt(ev.At, 10)
	}
	return s.post(ctx, sec.Endpoint, "application/json; charset=utf-8", body, headers)
}

func (s *Sender) sendTelegram(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	if sec.Target == "" {
		return fmt.Errorf("Telegram 需要填写 chat id")
	}
	if sec.Secret == "" {
		return fmt.Errorf("Telegram 需要填写 Bot Token")
	}
	// The endpoint is the API base; the bot token goes in the path, as the
	// official API and its relays expect.
	endpoint := strings.TrimRight(sec.Endpoint, "/") + "/bot" + sec.Secret + "/sendMessage"
	body, err := json.Marshal(map[string]any{
		"chat_id":                  sec.Target,
		"text":                     ev.Text(),
		"disable_web_page_preview": true,
	})
	if err != nil {
		return err
	}
	return s.post(ctx, endpoint, "application/json", body, nil)
}

func (s *Sender) sendFeishu(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	payload := map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": ev.Text()},
	}
	if sec.Secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(ts+"\n"+sec.Secret))
		mac.Write(nil)
		payload["timestamp"] = ts
		payload["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	body, _ := json.Marshal(payload)
	return s.post(ctx, sec.Endpoint, "application/json", body, nil)
}

func (s *Sender) sendDingTalk(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	payload := map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": ev.Text()},
	}
	endpoint := sec.Endpoint
	if sec.Secret != "" {
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha256.New, []byte(sec.Secret))
		mac.Write([]byte(ts + "\n" + sec.Secret))
		sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		u, err := url.Parse(endpoint)
		if err != nil {
			return err
		}
		q := u.Query()
		q.Set("timestamp", ts)
		q.Set("sign", sign)
		u.RawQuery = q.Encode()
		endpoint = u.String()
	}
	body, _ := json.Marshal(payload)
	return s.post(ctx, endpoint, "application/json", body, nil)
}

func (s *Sender) sendWeCom(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	payload := map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": ev.Text()},
	}
	body, _ := json.Marshal(payload)
	return s.post(ctx, sec.Endpoint, "application/json", body, nil)
}

func (s *Sender) sendBark(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	payload := map[string]any{
		"title": ev.Title,
		"body":  ev.Body,
		"group": "QuotaScan",
	}
	if ev.Link != "" {
		payload["url"] = ev.Link
	}
	body, _ := json.Marshal(payload)
	return s.post(ctx, sec.Endpoint, "application/json", body, nil)
}

func (s *Sender) sendGotify(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	if sec.Secret == "" {
		return fmt.Errorf("Gotify 需要填写应用 token")
	}
	u, err := url.Parse(sec.Endpoint)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("token", sec.Secret)
	u.RawQuery = q.Encode()
	priority := 5
	switch ev.Severity {
	case store.SeverityCritical:
		priority = 8
	case store.SeverityWarning:
		priority = 6
	}
	payload := map[string]any{
		"title":    ev.Title,
		"message":  ev.Text(),
		"priority": priority,
	}
	body, _ := json.Marshal(payload)
	return s.post(ctx, u.String(), "application/json", body, nil)
}
