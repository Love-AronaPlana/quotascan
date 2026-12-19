package netguard

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "::1", "0.0.0.0", "::",
		"10.0.0.5", "172.16.3.4", "192.168.1.10",
		"169.254.169.254", "fe80::1", "fc00::1", "fd12:3456::1",
		"100.64.0.1", "192.0.0.1", "198.18.0.1", "240.0.0.1",
		"::ffff:127.0.0.1", "224.0.0.1",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("test address %q does not parse", s)
		}
		if !BlockedIP(ip) {
			t.Errorf("%s must be blocked", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "203.0.113.9", "2606:4700::1111", "172.32.0.1", "100.128.0.1"}
	for _, s := range allowed {
		if BlockedIP(net.ParseIP(s)) {
			t.Errorf("%s must be allowed", s)
		}
	}
	if !BlockedIP(nil) {
		t.Error("a nil address must be blocked")
	}
}

func TestCheckURL(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:8080", "https://169.254.169.254/latest/meta-data",
		"http://[::1]:9000", "10.1.2.3", "http://192.168.0.1/",
	} {
		if err := CheckURL(raw, false); err == nil {
			t.Errorf("CheckURL(%q) must refuse a private address", raw)
		}
		if err := CheckURL(raw, true); err != nil {
			t.Errorf("CheckURL(%q) with the override must pass: %v", raw, err)
		}
	}
	for _, raw := range []string{"https://example.com", "https://api.example.com/v1", "https://8.8.8.8"} {
		if err := CheckURL(raw, false); err != nil {
			t.Errorf("CheckURL(%q) must pass: %v", raw, err)
		}
	}
	if err := CheckURL("", false); err == nil {
		t.Error("an empty URL must be refused")
	}
}

func TestTransportRefusesLoopbackName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("internal service"))
	}))
	defer srv.Close()
	// The test server listens on loopback. A name that resolves to it must
	// be refused even though the name itself looks public.
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	_ = host
	client := NewClient(NewTransport(false), 5*time.Second)
	req, _ := http.NewRequest(http.MethodGet, "http://localhost:"+port+"/", nil)
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("the transport connected to a loopback address")
	}
	if !strings.Contains(err.Error(), "拒绝连接") {
		t.Fatalf("unexpected error: %v", err)
	}
	// With the override the same request succeeds.
	ok := NewClient(NewTransport(true), 5*time.Second)
	resp, err = ok.Do(req)
	if err != nil {
		t.Fatalf("override should allow loopback: %v", err)
	}
	resp.Body.Close()
}

func TestSameHostRedirect(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://a.example/x", nil)
	same, _ := http.NewRequest(http.MethodGet, "https://a.example/y", nil)
	if err := SameHostRedirect(same, []*http.Request{first}); err != nil {
		t.Fatalf("same host must be allowed: %v", err)
	}
	other, _ := http.NewRequest(http.MethodGet, "https://b.example/y", nil)
	if err := SameHostRedirect(other, []*http.Request{first}); err == nil {
		t.Fatal("another host must be refused")
	}
	downgrade, _ := http.NewRequest(http.MethodGet, "http://a.example/y", nil)
	if err := SameHostRedirect(downgrade, []*http.Request{first}); err == nil {
		t.Fatal("a scheme change must be refused")
	}
	many := make([]*http.Request, 5)
	for i := range many {
		many[i] = first
	}
	if err := SameHostRedirect(same, many); err == nil {
		t.Fatal("too many redirects must be refused")
	}
}

func TestTransportRefusesPrivateLiteral(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no listener available")
	}
	defer ln.Close()
	client := NewClient(NewTransport(false), 2*time.Second)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"http://"+ln.Addr().String()+"/", nil)
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("the transport connected to a loopback literal")
	}
}
