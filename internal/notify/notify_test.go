package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/store"
)

func TestWebhookPayloadAndSignature(t *testing.T) {
	var got Event
	var sig, ts string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sig = r.Header.Get("X-QuotaScan-Signature")
		ts = r.Header.Get("X-QuotaScan-Timestamp")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("payload is not the documented JSON: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	s := New(0, true)
	ev := Event{Title: "余额不足", Body: "低于阈值", Severity: store.SeverityWarning, Account: "example", Site: "example.com", At: 1700000000}
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelWebhook},
		store.ChannelSecrets{Endpoint: srv.URL, Secret: "sign-key"},
		ev)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != ev.Title || got.Account != "example" || got.Severity != store.SeverityWarning {
		t.Fatalf("unexpected payload %+v", got)
	}
	if !strings.HasPrefix(sig, "sha256=") || ts != "1700000000" {
		t.Fatalf("signature headers missing: sig=%q ts=%q", sig, ts)
	}
}

func TestPlatformErrorInBodyIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":19021,"message":"sign match fail"}`))
	}))
	defer srv.Close()

	s := New(0, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelFeishu},
		store.ChannelSecrets{Endpoint: srv.URL},
		Event{Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "19021") {
		t.Fatalf("platform error must fail the send, got %v", err)
	}
}

func TestEventText(t *testing.T) {
	ev := Event{Title: "余额不足", Account: "a", Site: "s", Body: "b", At: 1700000000,
		Values: []KV{{Label: "剩余", Value: "$1.00"}}}
	text := ev.Text()
	for _, want := range []string{"余额不足", "账号：a", "站点：s", "剩余：$1.00"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text missing %q: %s", want, text)
		}
	}
}

func TestSendErrorDoesNotLeakSecrets(t *testing.T) {
	const botToken = "1234567890:AAFsecretbottokenvalue"
	sec := store.ChannelSecrets{
		// An unreachable port makes the request fail with the full URL.
		Endpoint: "http://127.0.0.1:1",
		Secret:   botToken,
		Target:   "42",
	}
	s := New(0, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelTelegram}, sec, Event{Title: "t"})
	if err == nil {
		t.Fatal("expected a delivery error")
	}
	if strings.Contains(err.Error(), botToken) {
		t.Fatalf("error leaked the bot token: %s", err.Error())
	}
}

func TestSendErrorDoesNotLeakQueryTokens(t *testing.T) {
	const hookKey = "test-hook-key-not-real"
	sec := store.ChannelSecrets{
		// A closed local port, so the request fails without leaving the host.
		Endpoint: "http://127.0.0.1:1/robot/send?access_token=" + hookKey,
		Secret:   "SECsigningkey",
	}
	s := New(0, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelDingTalk}, sec, Event{Title: "t"})
	if err == nil {
		t.Fatal("expected a delivery error")
	}
	for _, needle := range []string{hookKey, "SECsigningkey"} {
		if strings.Contains(err.Error(), needle) {
			t.Fatalf("error leaked %q: %s", needle, err.Error())
		}
	}
}

func TestRedact(t *testing.T) {
	sec := store.ChannelSecrets{
		Endpoint: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test-webhook-key-not-real",
		Secret:   "plain-secret-value",
	}
	got := redact("post https://x?key=test-webhook-key-not-real failed: plain-secret-value", sec)
	if strings.Contains(got, "test-webhook-key-not-real") || strings.Contains(got, "plain-secret-value") {
		t.Fatalf("redact left a secret: %s", got)
	}
}

func TestSplitHostPort(t *testing.T) {
	cases := map[string][2]string{
		"smtp.example.com:587": {"smtp.example.com", "587"},
		"smtp.example.com":     {"smtp.example.com", "587"},
		"smtp.example.com:465": {"smtp.example.com", "465"},
		"smtp://mail.test:25":  {"mail.test", "25"},
	}
	for in, want := range cases {
		host, port := splitHostPort(in)
		if host != want[0] || strconvItoa(port) != want[1] {
			t.Errorf("splitHostPort(%q) = %q,%d want %v", in, host, port, want)
		}
	}
}

func TestPrivateEndpointIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// The test server listens on loopback. With the guard on, a channel that
	// points at it must be refused even though the URL looks fine.
	s := New(2*time.Second, false)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelWebhook},
		store.ChannelSecrets{Endpoint: srv.URL},
		Event{Title: "t"})
	if err == nil {
		t.Fatal("a loopback endpoint must be refused")
	}
	if !strings.Contains(err.Error(), "拒绝连接") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWxPusherSimplePush(t *testing.T) {
	var path string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = w.Write([]byte(`{"code":1000,"msg":"处理成功","success":true}`))
	}))
	defer srv.Close()

	s := New(2*time.Second, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelWxPusher},
		store.ChannelSecrets{Endpoint: srv.URL, Secret: "SPT_abc123"},
		Event{Title: "余额不足", Body: "低于阈值", Account: "example", At: 1700000000,
			Link: "https://quota.example.com/"})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/api/send/message/simple-push" {
		t.Fatalf("path = %q", path)
	}
	list, _ := payload["sptList"].([]any)
	if len(list) != 1 || list[0] != "SPT_abc123" {
		t.Fatalf("sptList = %v", payload["sptList"])
	}
	if payload["summary"] != "余额不足" {
		t.Fatalf("summary = %v", payload["summary"])
	}
	content, _ := payload["content"].(string)
	if !strings.Contains(content, "example") {
		t.Fatalf("content = %v", payload["content"])
	}
	if payload["contentType"] != float64(2) {
		t.Fatalf("contentType = %v, want the rich card", payload["contentType"])
	}
	if !strings.Contains(content, "打开控制台") || !strings.Contains(content, `href="https://quota.example.com/"`) {
		t.Fatalf("card has no home button: %s", content)
	}
}

func TestWxPusherStandardPush(t *testing.T) {
	var path string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = w.Write([]byte(`{"code":1000,"msg":"处理成功","success":true}`))
	}))
	defer srv.Close()

	s := New(2*time.Second, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelWxPusher},
		store.ChannelSecrets{
			Endpoint: srv.URL,
			Secret:   "AT_exampletoken",
			Target:   "UID_one,UID_two, 42",
		},
		Event{Title: "t", Body: "b", At: 1700000000})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/api/send/message" {
		t.Fatalf("path = %q", path)
	}
	if payload["appToken"] != "AT_exampletoken" {
		t.Fatalf("appToken = %v", payload["appToken"])
	}
	uids, _ := payload["uids"].([]any)
	if len(uids) != 2 {
		t.Fatalf("uids = %v", payload["uids"])
	}
	topics, _ := payload["topicIds"].([]any)
	if len(topics) != 1 || topics[0] != float64(42) {
		t.Fatalf("topicIds = %v", payload["topicIds"])
	}
}

func TestWxPusherBusinessErrorIsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// HTTP 200 with a business error is a failure, not a success.
		_, _ = w.Write([]byte(`{"code":1001,"msg":"SPT_abc123 无效","success":false}`))
	}))
	defer srv.Close()

	s := New(2*time.Second, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelWxPusher},
		store.ChannelSecrets{Endpoint: srv.URL, Secret: "SPT_abc123"},
		Event{Title: "t"})
	if err == nil {
		t.Fatal("a non-1000 code must fail")
	}
	if !strings.Contains(err.Error(), "1001") {
		t.Fatalf("error should carry the code: %v", err)
	}
}

func TestWxPusherRejectsBadRecipients(t *testing.T) {
	s := New(2*time.Second, true)
	cases := []store.ChannelSecrets{
		{},
		{Secret: "AT_token"},
		{Secret: "AT_token", Target: "not-a-recipient"},
	}
	for _, sec := range cases {
		err := s.Send(context.Background(),
			store.Channel{Kind: store.ChannelWxPusher}, sec, Event{Title: "t"})
		if err == nil {
			t.Errorf("credentials %+v must be rejected", sec)
		}
	}
}

func TestWxPusherCardEscapesUserText(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = w.Write([]byte(`{"code":1000,"msg":"处理成功","success":true}`))
	}))
	defer srv.Close()

	s := New(2*time.Second, true)
	err := s.Send(context.Background(),
		store.Channel{Kind: store.ChannelWxPusher},
		store.ChannelSecrets{Endpoint: srv.URL, Secret: "SPT_abc123"},
		Event{
			Title:   "余额不足",
			Body:    `<script>alert(1)</script>`,
			Account: `"><img src=x onerror=alert(1)>`,
			At:      1700000000,
		})
	if err != nil {
		t.Fatal(err)
	}
	content, _ := payload["content"].(string)
	if strings.Contains(content, "<script") || strings.Contains(content, "<img") {
		t.Fatalf("the card injected raw markup: %s", content)
	}
	if !strings.Contains(content, "&lt;script&gt;") {
		t.Fatalf("the card did not escape the body: %s", content)
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
