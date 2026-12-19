package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// defaultWxPusherBase is the official host. A channel may override it to use
// a mirror or a local test server.
const defaultWxPusherBase = "https://wxpusher.zjiecode.com"

// wxPusherTarget is one parsed recipient expression.
//
// Two credentials exist and cannot be exchanged: a personal SPT sends only to
// its owner, while an AppToken sends to UIDs or topic IDs that subscribed to
// the application. The prefix decides which API is used.
type wxPusherTarget struct {
	base     string
	appToken string
	sptList  []string
	uids     []string
	topics   []int64
}

// parseWxPusher splits the stored secret and recipient list.
//
// The secret is the credential. Users commonly paste several entries joined
// by commas or newlines, so a list is accepted here as well.
func parseWxPusher(sec store.ChannelSecrets) (*wxPusherTarget, error) {
	base := strings.TrimRight(strings.TrimSpace(sec.Endpoint), "/")
	if base == "" {
		base = defaultWxPusherBase
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("WxPusher 推送地址无效")
	}
	t := &wxPusherTarget{base: base}
	for _, token := range splitWxPusherList(sec.Secret) {
		switch {
		case strings.HasPrefix(token, "SPT_"):
			t.sptList = append(t.sptList, token)
		case strings.HasPrefix(token, "UID_"):
			t.uids = append(t.uids, token)
		case t.appToken == "":
			t.appToken = token
		default:
			return nil, fmt.Errorf("WxPusher 只能填一个 AppToken")
		}
	}
	// Recipients may be kept apart from the credential, which is how the
	// channel dialog stores them.
	for _, item := range splitWxPusherList(sec.Target) {
		switch {
		case strings.HasPrefix(item, "UID_"):
			t.uids = append(t.uids, item)
		case strings.HasPrefix(item, "SPT_"):
			t.sptList = append(t.sptList, item)
		default:
			var id int64
			if _, err := fmt.Sscan(item, &id); err != nil || id <= 0 {
				return nil, fmt.Errorf("无法识别的 WxPusher 收件人 %q，请填 UID、SPT 或 Topic ID", item)
			}
			t.topics = append(t.topics, id)
		}
	}
	if t.appToken == "" && len(t.sptList) == 0 {
		return nil, fmt.Errorf("WxPusher 需要填写 AppToken 或 SPT")
	}
	if t.appToken != "" && len(t.uids) == 0 && len(t.topics) == 0 {
		return nil, fmt.Errorf("用 AppToken 推送时需要填写 UID 或 Topic ID")
	}
	// The documented limits keep a single request sane.
	if len(t.sptList) > 10 {
		return nil, fmt.Errorf("WxPusher 一次最多发送 10 个 SPT")
	}
	if len(t.uids) > 2000 {
		return nil, fmt.Errorf("WxPusher 一次最多发送 2000 个 UID")
	}
	if len(t.topics) > 5 {
		return nil, fmt.Errorf("WxPusher 一次最多发送 5 个 Topic")
	}
	return t, nil
}

func splitWxPusherList(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' ||
			r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// sendWxPusher delivers one event. The simple-push endpoint needs only a
// personal token, so it is used when the channel holds an SPT and no app
// credentials.
func (s *Sender) sendWxPusher(ctx context.Context, sec store.ChannelSecrets, ev Event) error {
	t, err := parseWxPusher(sec)
	if err != nil {
		return err
	}
	summary := ev.Title
	if summary == "" {
		summary = "QuotaScan 通知"
	}
	if runes := []rune(summary); len(runes) > 100 {
		summary = string(runes[:100])
	}
	// WxPusher renders contentType 2 as rich text, so the message shows a
	// card with the values a person actually reads at a glance.
	content := wxPusherHTML(ev)
	contentType := 2
	if len([]rune(content)) > 40000 || len(content) > 65535 {
		// The upstream counts characters and bytes. Trimming on a rune
		// boundary keeps the payload valid while staying inside both limits.
		r := []rune(content)
		if len(r) > 8000 {
			r = r[:8000]
		}
		content = string(r) + "…"
	}

	if t.appToken == "" {
		return s.wxPusherSimple(ctx, t, content, summary, ev.Link, contentType)
	}
	return s.wxPusherStandard(ctx, t, content, summary, ev.Link, contentType)
}

func (s *Sender) wxPusherSimple(ctx context.Context, t *wxPusherTarget, content, summary, link string,
	contentType int) error {
	payload := map[string]any{
		"sptList":     t.sptList,
		"content":     content,
		"contentType": contentType,
		"summary":     summary,
	}
	if link != "" {
		payload["url"] = link
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.wxPusherPost(ctx, t.base+"/api/send/message/simple-push", body)
}

func (s *Sender) wxPusherStandard(ctx context.Context, t *wxPusherTarget, content, summary, link string,
	contentType int) error {
	payload := map[string]any{
		"appToken":    t.appToken,
		"content":     content,
		"contentType": contentType,
		"summary":     summary,
	}
	if len(t.uids) > 0 {
		payload["uids"] = t.uids
	}
	if len(t.topics) > 0 {
		payload["topicIds"] = t.topics
	}
	if link != "" {
		payload["url"] = link
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.wxPusherPost(ctx, t.base+"/api/send/message", body)
}

// wxPusherPost sends the request and checks the business code. WxPusher
// answers HTTP 200 with code 1000 on success, so the status alone is not
// enough. The body can echo an SPT, so only the code and message are kept.
func (s *Sender) wxPusherPost(ctx context.Context, endpoint string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("WxPusher 推送地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "QuotaScan/1.0")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 %s 失败：%w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("WxPusher 返回 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("WxPusher 返回的不是 JSON")
	}
	if out.Code != 1000 {
		msg := strings.TrimSpace(out.Msg)
		if len([]rune(msg)) > 120 {
			msg = string([]rune(msg)[:120])
		}
		if msg == "" {
			msg = "未知错误"
		}
		return fmt.Errorf("WxPusher 返回错误 %d：%s", out.Code, msg)
	}
	return nil
}
