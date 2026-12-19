package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/collector"
	"github.com/Love-AronaPlana/quotascan/internal/config"
	"github.com/Love-AronaPlana/quotascan/internal/events"
	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

type testEnv struct {
	srv    *httptest.Server
	client *http.Client
	csrf   string
	st     *store.Store
	server *Server
}

func newTestEnv(t *testing.T) *testEnv {
	return newTestEnvCfg(t, nil)
}

// newTestEnvCfg builds a test server, optionally adjusting the config first.
func newTestEnvCfg(t *testing.T, mutate func(*config.Config)) *testEnv {
	t.Helper()
	key, _ := secretbox.GenerateKey()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	cfg := &config.Config{
		Addr: "127.0.0.1:0", DataDir: t.TempDir(), CookieSecure: "false",
		UserAgent: "QuotaScan-test",
	}
	if mutate != nil {
		mutate(cfg)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hub := events.NewHub(8)
	col := collector.New(st, hub, log, cfg.UserAgent, "", cfg.AllowPrivateUpstream)
	s, err := New(cfg, st, col, hub, log, "test")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &testEnv{srv: ts, client: &http.Client{Jar: jar}, st: st, server: s}
}

// dbExec runs a statement against the test database.
func (e *testEnv) dbExec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.st.DB().Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// do sends a request without following redirects.
func (e *testEnv) do(t *testing.T, method, path string, body io.Reader, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := *e.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (e *testEnv) get(t *testing.T, path string) *http.Response {
	t.Helper()
	return e.do(t, http.MethodGet, path, nil, nil)
}

func (e *testEnv) postForm(t *testing.T, path string, form url.Values) *http.Response {
	t.Helper()
	return e.do(t, http.MethodPost, path, strings.NewReader(form.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

func (e *testEnv) postJSON(t *testing.T, path string, payload any, withCSRF bool) *http.Response {
	t.Helper()
	b, _ := json.Marshal(payload)
	h := map[string]string{"Content-Type": "application/json", "Accept": "application/json"}
	if withCSRF {
		h["X-CSRF-Token"] = e.csrf
	}
	return e.do(t, http.MethodPost, path, bytes.NewReader(b), h)
}

func (e *testEnv) putJSON(t *testing.T, path string, payload any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(payload)
	return e.do(t, http.MethodPut, path, bytes.NewReader(b), map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": e.csrf,
	})
}

func (e *testEnv) readJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("response is not JSON (%d): %s", resp.StatusCode, body)
	}
	return out
}

// setup creates the first administrator and leaves the client logged in.
func (e *testEnv) setup(t *testing.T) {
	t.Helper()
	resp := e.postForm(t, "/setup", url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"},
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("setup status = %d, want 303", resp.StatusCode)
	}
	resp.Body.Close()
	e.loadCSRF(t)
}

func (e *testEnv) loadCSRF(t *testing.T) {
	t.Helper()
	u, _ := url.Parse(e.srv.URL)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == csrfCookie || c.Name == hostCSRFCookie {
			e.csrf = c.Value
		}
	}
	if e.csrf == "" {
		t.Fatal("no csrf cookie issued")
	}
}

// mustCIDR parses CIDR blocks for a test config.
func mustCIDR(t *testing.T, blocks ...string) []*net.IPNet {
	t.Helper()
	out := make([]*net.IPNet, 0, len(blocks))
	for _, b := range blocks {
		_, n, err := net.ParseCIDR(b)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func TestUnauthenticatedAccessIsRefused(t *testing.T) {
	e := newTestEnv(t)

	// Before the first user exists, pages go to the setup flow.
	if resp := e.get(t, "/"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/setup" {
		t.Fatalf("GET / = %d %q, want 303 /setup", resp.StatusCode, resp.Header.Get("Location"))
	}
	e.setup(t)

	// A fresh client without cookies must be refused everywhere.
	jar, _ := cookiejar.New(nil)
	anon := &testEnv{srv: e.srv, client: &http.Client{Jar: jar}}
	if resp := anon.get(t, "/"); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("GET / = %d %q, want 303 /login", resp.StatusCode, resp.Header.Get("Location"))
	}
	for _, path := range []string{
		"/api/summary", "/api/status", "/api/accounts", "/api/accounts/1",
		"/api/accounts/1/history", "/api/accounts/1/snapshots", "/api/alerts",
		"/api/settings", "/api/channels", "/api/system", "/api/events",
	} {
		resp := anon.do(t, http.MethodGet, path, nil, map[string]string{"Accept": "application/json"})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET %s = %d, want 401", path, resp.StatusCode)
		}
		resp.Body.Close()
	}
	for _, path := range []string{"/status", "/settings", "/accounts/1"} {
		resp := anon.get(t, path)
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("GET %s = %d, want 303", path, resp.StatusCode)
		}
		resp.Body.Close()
	}
	for _, req := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/logout", ""},
		{http.MethodPost, "/api/accounts", `{}`},
		{http.MethodPut, "/api/accounts/1", `{}`},
		{http.MethodDelete, "/api/accounts/1", ""},
		{http.MethodPost, "/api/accounts/1/refresh", ""},
		{http.MethodPut, "/api/settings", `{}`},
		{http.MethodPost, "/api/channels", `{}`},
		{http.MethodPut, "/api/channels/1", `{}`},
		{http.MethodDelete, "/api/channels/1", ""},
		{http.MethodPost, "/api/channels/1/test", ""},
		{http.MethodPost, "/api/password", `{}`},
		{http.MethodPost, "/api/system/prune", ""},
	} {
		resp := anon.do(t, req.method, req.path, strings.NewReader(req.body),
			map[string]string{"Accept": "application/json", "Content-Type": "application/json"})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without a session = %d, want 401", req.method, req.path, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestSetupOnlyWorksOnce(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	resp := e.get(t, "/setup")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("GET /setup after setup = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
	resp = e.postForm(t, "/setup", url.Values{
		"username": {"intruder"}, "password": {"another password"}, "confirm": {"another password"},
	})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("POST /setup after setup = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
}

func TestRemoteSetupNeedsToken(t *testing.T) {
	const token = "one-time-setup-token"
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = true
		c.TrustedProxies = mustCIDR(t, "127.0.0.0/8", "::1/128")
		c.SetupToken = token
	})
	remote := map[string]string{"X-Forwarded-For": "203.0.113.9"}
	form := url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"},
	}

	// The setup page tells a remote visitor to enter the token.
	resp := e.do(t, http.MethodGet, "/setup", nil, remote)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "初始化令牌") {
		t.Fatal("setup page does not ask a remote visitor for the token")
	}

	// No token and a wrong token are both refused.
	for _, v := range []url.Values{form, mergeValues(form, "setup_token", "wrong")} {
		resp = e.do(t, http.MethodPost, "/setup", strings.NewReader(v.Encode()),
			mergeHeaders(map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, remote))
		if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "error=token") {
			t.Fatalf("remote setup without a valid token = %d %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		resp.Body.Close()
	}
	// Still no user, so the setup page is still available.
	if resp := e.get(t, "/setup"); resp.StatusCode != http.StatusOK {
		t.Fatalf("setup page after refused attempts = %d, want 200", resp.StatusCode)
	}

	// The right token completes the setup and logs the browser in.
	resp = e.do(t, http.MethodPost, "/setup", strings.NewReader(mergeValues(form, "setup_token", token).Encode()),
		mergeHeaders(map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, remote))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("setup with the right token = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
	if resp := e.get(t, "/api/summary"); resp.StatusCode != http.StatusOK {
		t.Fatalf("not logged in after setup: %d", resp.StatusCode)
	}
}

func TestRemoteSetupRefusedWithoutConfiguredToken(t *testing.T) {
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = true
		c.TrustedProxies = mustCIDR(t, "127.0.0.0/8", "::1/128")
	})
	resp := e.do(t, http.MethodPost, "/setup", strings.NewReader(url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"}, "setup_token": {"anything"},
	}.Encode()), map[string]string{
		"Content-Type":    "application/x-www-form-urlencoded",
		"X-Forwarded-For": "203.0.113.9",
	})
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "error=token") {
		t.Fatalf("remote setup with no configured token = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
}

func TestForgedForwardedForCannotSkipSetupToken(t *testing.T) {
	const token = "one-time-setup-token"
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = true
		c.TrustedProxies = mustCIDR(t, "127.0.0.0/8", "::1/128")
		c.SetupToken = token
	})
	fields := url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"},
	}
	// Claiming to come from loopback must not bypass the token check. The
	// request arrived through a listed proxy, so it is remote whatever the
	// header says.
	for _, claimed := range []string{"127.0.0.1", "::1", "localhost"} {
		resp := e.do(t, http.MethodPost, "/setup", strings.NewReader(fields.Encode()),
			map[string]string{
				"Content-Type":    "application/x-www-form-urlencoded",
				"X-Forwarded-For": claimed,
				"X-Real-IP":       claimed,
			})
		if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "error=token") {
			t.Fatalf("forged %q bypassed the token check: %d %q", claimed, resp.StatusCode, resp.Header.Get("Location"))
		}
		resp.Body.Close()
	}
	if resp := e.get(t, "/setup"); resp.StatusCode != http.StatusOK {
		t.Fatalf("setup page after refused attempts = %d, want 200", resp.StatusCode)
	}
}

func TestLoopbackSetupNeedsNoTokenWhenProxyIsNotTrusted(t *testing.T) {
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = false
		c.SetupToken = "one-time-setup-token"
	})
	// httptest serves over loopback, so no token is required.
	resp := e.postForm(t, "/setup", url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"},
	})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("loopback setup = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
}

func TestForwardedHeadersNeedAListedProxy(t *testing.T) {
	const token = "one-time-setup-token"
	fields := url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"},
	}
	// TRUST_PROXY is on but no proxy is listed. The test server is reached
	// directly over loopback, so the header is not from a proxy: the setup
	// must not ask for a token and a forged header must not change anything.
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = true
		c.SetupToken = token
	})
	resp := e.do(t, http.MethodGet, "/setup", nil, map[string]string{"X-Forwarded-For": "203.0.113.9"})
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "初始化令牌") {
		t.Fatal("a request that did not come through a listed proxy must not be treated as remote")
	}
	resp = e.do(t, http.MethodPost, "/setup", strings.NewReader(fields.Encode()), map[string]string{
		"Content-Type":    "application/x-www-form-urlencoded",
		"X-Forwarded-For": "203.0.113.9",
	})
	resp.Body.Close()
	if resp.Header.Get("Location") != "/" {
		t.Fatalf("direct loopback setup = %q, want it to complete", resp.Header.Get("Location"))
	}
}

func TestForwardedProtoNeedsAListedProxy(t *testing.T) {
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = true
		c.TrustedProxies = mustCIDR(t, "10.0.0.0/8") // the test client is not in it
	})
	e.setup(t)
	resp := e.do(t, http.MethodGet, "/login", nil, map[string]string{"X-Forwarded-Proto": "https"})
	resp.Body.Close()
	if got := resp.Header.Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("a header from an unlisted peer produced HSTS: %q", got)
	}
}

func mergeValues(v url.Values, key, value string) url.Values {
	out := url.Values{}
	for k, vals := range v {
		out[k] = append([]string(nil), vals...)
	}
	out.Set(key, value)
	return out
}

func mergeHeaders(base, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestLoginFlow(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)

	// Log out, then log back in with the right password.
	resp := e.postForm(t, "/logout", url.Values{"csrf_token": {e.csrf}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if resp := e.get(t, "/api/summary"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("after logout, API = %d, want 401", resp.StatusCode)
	}

	resp = e.postForm(t, "/login", url.Values{"username": {"admin"}, "password": {"wrong password"}})
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "error=invalid") {
		t.Fatalf("bad login = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()

	resp = e.postForm(t, "/login", url.Values{"username": {"admin"}, "password": {"correct horse battery"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("good login = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()
	e.loadCSRF(t)
	if resp := e.get(t, "/api/summary"); resp.StatusCode != http.StatusOK {
		t.Fatalf("after login, API = %d", resp.StatusCode)
	}
}

func TestCSRFIsRequiredForWrites(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)

	payload := map[string]any{
		"name": "x", "provider": "newapi", "base_url": "https://example.com",
		"secret": "sk-secret", "enabled": true,
	}
	resp := e.postJSON(t, "/api/accounts", payload, false)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("write without CSRF = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()

	// A wrong token is refused too.
	e.csrf = "not-the-token"
	resp = e.postJSON(t, "/api/accounts", payload, true)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("write with wrong CSRF = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()

	// A bodyless POST is accepted with the header, and refused without it.
	e.loadCSRF(t)
	resp = e.do(t, http.MethodPost, "/api/accounts/1/refresh", nil, map[string]string{
		"Accept": "application/json", "X-CSRF-Token": e.csrf,
	})
	if resp.StatusCode == http.StatusForbidden {
		t.Fatal("bodyless POST with a valid CSRF header must not be refused")
	}
	resp.Body.Close()
	resp = e.do(t, http.MethodPost, "/api/accounts/1/refresh", nil, map[string]string{"Accept": "application/json"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bodyless POST without CSRF = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestSecretsAreNeverReturned(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)

	// A synthetic key with the same shape as a real one. Never put a real
	// credential in a test.
	const secret = "sk-test-secret-not-real"
	const password = "panel-password-123"
	resp := e.postJSON(t, "/api/accounts", map[string]any{
		"name": "test", "provider": "sub2api", "base_url": "https://sub.example.com/v1",
		"secret": secret, "login_email": "a@b.c", "login_password": password, "enabled": true,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("create = %d: %s", resp.StatusCode, body)
	}
	created := e.readJSON(t, resp)
	acc := created["account"].(map[string]any)
	if acc["secret_hint"] != "sk-…real" {
		t.Fatalf("secret_hint = %v", acc["secret_hint"])
	}
	if _, ok := acc["secret"]; ok {
		t.Fatal("response must not contain a secret field")
	}

	// Listing must not leak it either.
	resp = e.get(t, "/api/accounts")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, needle := range []string{secret, password, "panel-password"} {
		if strings.Contains(string(body), needle) {
			t.Fatalf("list response leaked a secret: %s", body)
		}
	}

	// Updating without a new secret keeps the stored one and still hides it.
	resp = e.putJSON(t, "/api/accounts/1", map[string]any{
		"name": "renamed", "provider": "sub2api", "base_url": "https://sub.example.com/v1",
		"enabled": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d", resp.StatusCode)
	}
	updated := e.readJSON(t, resp)["account"].(map[string]any)
	if updated["secret_hint"] != "sk-…real" || updated["name"] != "renamed" {
		t.Fatalf("update lost the stored secret or name: %v", updated)
	}
}

func TestValidationErrors(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	cases := []map[string]any{
		{"name": "", "provider": "newapi", "base_url": "https://a.com", "secret": "s"},
		{"name": "x", "provider": "unknown", "base_url": "https://a.com", "secret": "s"},
		{"name": "x", "provider": "newapi", "base_url": "ftp://a.com", "secret": "s"},
		{"name": "x", "provider": "newapi", "base_url": "https://a.com"},
		{"name": "x", "provider": "newapi", "base_url": "https://a.com", "secret": "s", "interval_sec": 5},
		{"name": "x", "provider": "newapi", "base_url": "https://a.com", "secret": "s", "fx_mode": "custom"},
	}
	for i, c := range cases {
		resp := e.postJSON(t, "/api/accounts", c, true)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("case %d: status = %d, want 400", i, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := newTestEnv(t)
	resp := e.get(t, "/login")
	defer resp.Body.Close()
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	}
	for k, v := range want {
		if got := resp.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, needle := range []string{"default-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
		if !strings.Contains(csp, needle) {
			t.Errorf("CSP missing %q: %s", needle, csp)
		}
	}
}

func TestPageDataIsSafeJSON(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	resp := e.postJSON(t, "/api/accounts", map[string]any{
		"name": "x", "provider": "newapi", "base_url": "https://example.com",
		"secret": "sk-x", "enabled": true,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", resp.StatusCode)
	}
	resp.Body.Close()
	pageResp := e.get(t, "/accounts/1")
	body, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	page := string(body)

	// The block must hold exactly one JSON object and nothing that could
	// close the script element early.
	const open = `<script id="page-data" type="application/json">`
	i := strings.Index(page, open)
	if i < 0 {
		t.Fatal("page-data block not found")
	}
	rest := page[i+len(open):]
	j := strings.Index(rest, "</script>")
	if j < 0 {
		t.Fatal("page-data block is not closed")
	}
	payload := rest[:j]
	var parsed map[string]any
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		t.Fatalf("page-data is not valid JSON: %q (%v)", payload, err)
	}
	if parsed["accountId"] != float64(1) {
		t.Fatalf("accountId = %v, want 1", parsed["accountId"])
	}
	if parsed["currency"] != "CNY" {
		t.Fatalf("currency = %v, want CNY", parsed["currency"])
	}
	if parsed["route"] != "account" {
		t.Fatalf("route = %v, want account", parsed["route"])
	}
	if strings.Contains(payload, "</") || strings.Contains(payload, "<!--") {
		t.Fatalf("payload can break out of the script block: %q", payload)
	}
	// The page must load the application bundle and its stylesheet from the
	// embedded build output.
	for _, needle := range []string{
		`<link rel="stylesheet" href="/assets/app.css">`,
		`<script type="module" src="/assets/app.js"></script>`,
		`<meta name="csrf-token"`,
	} {
		if !strings.Contains(page, needle) {
			t.Fatalf("page is missing %q", needle)
		}
	}
}

func TestAppPagesRenderTheShell(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	cases := map[string]string{"/": "dashboard", "/settings": "settings"}
	for path, route := range cases {
		resp := e.get(t, path)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		page := string(body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d", path, resp.StatusCode)
		}
		if !strings.Contains(page, `<div id="root"></div>`) {
			t.Fatalf("%s does not render the application root", path)
		}
		if !strings.Contains(page, `"route":"`+route+`"`) {
			t.Fatalf("%s does not carry route %q: %s", path, route, page)
		}
		if strings.Contains(page, "page-data") == false {
			t.Fatalf("%s has no page-data block", path)
		}
	}
}

// The live status page exposes balances, so it must be as protected as the
// dashboard. An anonymous visitor gets the login redirect, and the JSON view
// answers 401.
func TestStatusPageRequiresLogin(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	jar, _ := cookiejar.New(nil)
	anon := &testEnv{srv: e.srv, client: &http.Client{Jar: jar}}

	resp := anon.get(t, "/status")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("anonymous /status = %d %q, want 303 /login",
			resp.StatusCode, resp.Header.Get("Location"))
	}
	resp.Body.Close()

	resp = anon.do(t, http.MethodGet, "/api/status", nil,
		map[string]string{"Accept": "application/json"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous /api/status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()

	// A signed-in session gets the page and the data.
	if resp := e.get(t, "/status"); resp.StatusCode != http.StatusOK {
		t.Fatalf("signed-in /status = %d, want 200", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	resp = e.do(t, http.MethodGet, "/api/status", nil,
		map[string]string{"Accept": "application/json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed-in /api/status = %d, want 200", resp.StatusCode)
	}
	body := e.readJSON(t, resp)
	if fields, ok := body["accounts"].([]any); !ok || fields == nil {
		t.Fatalf("status payload has no account list: %v", body)
	}
	if body["refresh_seconds"] != float64(10) {
		t.Fatalf("refresh_seconds = %v", body["refresh_seconds"])
	}
	// The payload must not carry a credential or an endpoint.
	raw, _ := json.Marshal(body)
	for _, needle := range []string{"secret", "sk-", "base_url"} {
		if strings.Contains(string(raw), needle) {
			t.Fatalf("status payload leaked %q: %s", needle, raw)
		}
	}
}

func TestStatusDataCountsEnabledWalletsAndHidesCredentials(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)

	first, err := e.st.CreateAccount(store.AccountInput{
		Name: "primary", Provider: "newapi", BaseURL: "https://one.example",
		Secret: "sk-primary-secret-key", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.st.CreateAccount(store.AccountInput{
		Name: "secondary", Provider: "sub2api", BaseURL: "https://two.example/v1",
		Secret: "sk-secondary-secret-key", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	paused, err := e.st.CreateAccount(store.AccountInput{
		Name: "paused", Provider: "newapi", BaseURL: "https://paused.example",
		Secret: "sk-paused-secret-key", Enabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	cny1, cny2 := 71.5, 14.3
	rate1, rate2 := 7.15, 7.15
	for _, sn := range []store.Snapshot{
		{AccountID: first.ID, At: 100, OK: true, Kind: "wallet", RemainingUSD: ptrFloat(10), CNYRate: &rate1, RemainingCNY: &cny1},
		{AccountID: second.ID, At: 100, OK: true, Kind: "wallet", RemainingUSD: ptrFloat(2), CNYRate: &rate2, RemainingCNY: &cny2},
		{AccountID: paused.ID, At: 100, OK: true, Kind: "wallet", RemainingUSD: ptrFloat(999)},
	} {
		if _, err := e.st.InsertSnapshot(sn); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.EvaluateAlert(store.AlertInput{
		AccountID: first.ID, Rule: store.RuleLowBalance, Firing: true, Message: "余额不足",
	}, 3600, true); err != nil {
		t.Fatal(err)
	}

	data, err := e.server.statusDataFor()
	if err != nil {
		t.Fatal(err)
	}
	if data.AccountCount != 2 || data.WalletCount != 2 {
		t.Fatalf("counts = accounts %d wallets %d, want 2 and 2", data.AccountCount, data.WalletCount)
	}
	if data.TotalUSD != 12 || data.TotalCNY != 85.8 {
		t.Fatalf("totals = $%v ¥%v, want $12 ¥85.8", data.TotalUSD, data.TotalCNY)
	}
	if len(data.Accounts) != 2 {
		t.Fatalf("status accounts = %d, want the two enabled accounts", len(data.Accounts))
	}
	if len(data.Alerts) != 1 || data.FiringAlerts != 1 {
		t.Fatalf("alerts = %d firing = %d, want one firing alert", len(data.Alerts), data.FiringAlerts)
	}
	raw, _ := json.Marshal(data)
	for _, needle := range []string{
		"sk-primary-secret-key", "sk-secondary-secret-key", "sk-paused-secret-key",
		"https://", "/v1", "secret", "base_url", "paused",
	} {
		if strings.Contains(string(raw), needle) {
			t.Fatalf("status payload leaked %q: %s", needle, raw)
		}
	}
}

func ptrFloat(v float64) *float64 { return &v }

func TestAssetsComeFromTheBuild(t *testing.T) {
	e := newTestEnv(t)
	for _, name := range []string{"app.js", "app.css", "theme.js", "favicon.svg"} {
		resp := e.get(t, "/assets/"+name)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET /assets/%s = %d, want 200", name, resp.StatusCode)
			resp.Body.Close()
			continue
		}
		if got := resp.Header.Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
			t.Errorf("%s CORP = %q", name, got)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if len(body) == 0 {
			t.Errorf("%s is empty", name)
		}
		if name == "app.js" && !strings.Contains(string(body), "createRoot") {
			t.Error("app.js is not the React bundle")
		}
	}
	// Only the four known files are served, and nothing escapes the
	// directory. Go's mux answers a path that needs cleaning with a redirect
	// to the cleaned path, which is then not under /assets/ and 404s.
	for _, path := range []string{
		"/assets/", "/assets/%2e%2e/go.mod",
		"/assets/templates/app.html", "/assets/sub/app.js", "/assets/app.js.map.txt",
	} {
		resp := e.get(t, path)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp := e.get(t, "/assets/../go.mod")
	loc := resp.Header.Get("Location")
	resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusMovedPermanently &&
		resp.StatusCode != http.StatusSeeOther {
		t.Errorf("GET /assets/../go.mod = %d, want a redirect", resp.StatusCode)
	}
	if strings.HasPrefix(loc, "/assets/") {
		t.Errorf("GET /assets/../go.mod redirected to %q, which is still under /assets/", loc)
	}
}

func TestForwardedProtoIsOnlyTrustedWhenEnabled(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)

	// With TrustProxy off, a forged header must not produce HSTS.
	resp := e.do(t, http.MethodGet, "/login", nil, map[string]string{"X-Forwarded-Proto": "https"})
	if got := resp.Header.Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("forged X-Forwarded-Proto produced HSTS: %q", got)
	}
	resp.Body.Close()

	// The session cookie must not gain the Secure flag from the forged header.
	jar, _ := cookiejar.New(nil)
	anon := &testEnv{srv: e.srv, client: &http.Client{Jar: jar}}
	resp = anon.postForm(t, "/login", url.Values{"username": {"admin"}, "password": {"correct horse battery"}})
	resp.Body.Close()
	u, _ := url.Parse(e.srv.URL)
	for _, c := range jar.Cookies(u) {
		if c.Name == sessionCookie && c.Secure {
			t.Fatal("session cookie is Secure on a plain connection")
		}
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	resp := e.get(t, "/api/settings")
	cur := e.readJSON(t, resp)["settings"].(map[string]any)
	cur["site_title"] = "我的额度"
	cur["default_fx"] = 7.15
	cur["display_currency"] = "USD"
	resp = e.putJSON(t, "/api/settings", cur)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("save settings = %d: %s", resp.StatusCode, body)
	}
	resp.Body.Close()
	resp = e.get(t, "/api/settings")
	saved := e.readJSON(t, resp)["settings"].(map[string]any)
	if saved["site_title"] != "我的额度" || saved["display_currency"] != "USD" {
		t.Fatalf("settings not persisted: %v", saved)
	}

	// Invalid values are refused.
	cur["default_fx"] = -1
	resp = e.putJSON(t, "/api/settings", cur)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative rate = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestChannelSecretHiddenAndKept(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	resp := e.postJSON(t, "/api/channels", map[string]any{
		"name": "hook", "kind": "webhook", "enabled": true,
		"endpoint": "https://hooks.example.com/abc123", "secret": "sign-key", "min_severity": "info",
	}, true)
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("create channel = %d: %s", resp.StatusCode, body)
	}
	ch := e.readJSON(t, resp)["channel"].(map[string]any)
	if !strings.Contains(ch["secret_hint"].(string), "…") {
		t.Fatalf("channel hint = %v", ch["secret_hint"])
	}
	if _, ok := ch["endpoint"]; ok {
		t.Fatal("channel response must not echo the endpoint")
	}

	// Empty endpoint on update keeps the stored one.
	resp = e.putJSON(t, "/api/channels/1", map[string]any{
		"name": "hook2", "kind": "webhook", "enabled": false, "min_severity": "warning",
	})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("update channel = %d: %s", resp.StatusCode, body)
	}
	updated := e.readJSON(t, resp)["channel"].(map[string]any)
	if updated["name"] != "hook2" || updated["enabled"] != false || updated["has_secret"] != true {
		t.Fatalf("unexpected channel after update: %v", updated)
	}
}

func TestPrivateUpstreamIsRefused(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	for _, base := range []string{
		"http://127.0.0.1:8080", "http://169.254.169.254/latest", "http://192.168.1.10",
		"http://[::1]:9000", "http://10.0.0.1",
	} {
		resp := e.postJSON(t, "/api/accounts", map[string]any{
			"name": "x", "provider": "newapi", "base_url": base, "secret": "s", "enabled": true,
		}, true)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("account with base_url %q = %d, want 400", base, resp.StatusCode)
		}
		resp.Body.Close()
		resp = e.postJSON(t, "/api/channels", map[string]any{
			"name": "hook", "kind": "webhook", "enabled": true, "endpoint": base,
		}, true)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("channel with endpoint %q = %d, want 400", base, resp.StatusCode)
		}
		resp.Body.Close()
	}
	// A public address is still accepted.
	resp := e.postJSON(t, "/api/accounts", map[string]any{
		"name": "x", "provider": "newapi", "base_url": "https://example.com", "secret": "s", "enabled": true,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("public account = %d, want 201", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestLoginLimiterIgnoresForwardedHeader(t *testing.T) {
	// No proxy is listed, so the limiter must count the transport peer and
	// ignore whatever the client claims.
	e := newTestEnv(t)
	e.setup(t)
	form := url.Values{"username": {"admin"}, "password": {"wrong password"}}
	// Every request claims a different client. With the limiter keyed on the
	// forwarding header the limit would never be reached.
	for i := 0; i < 60; i++ {
		resp := e.do(t, http.MethodPost, "/login", strings.NewReader(form.Encode()),
			map[string]string{
				"Content-Type":    "application/x-www-form-urlencoded",
				"X-Forwarded-For": fmt.Sprintf("203.0.113.%d", i%250),
			})
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if loc == "/login?error=rate_limited" {
			return
		}
	}
	t.Fatal("the login limiter never engaged")
}

func TestLimiterBehindAProxyUsesTheClientAddress(t *testing.T) {
	const token = "one-time-setup-token"
	e := newTestEnvCfg(t, func(c *config.Config) {
		c.TrustProxy = true
		c.TrustedProxies = mustCIDR(t, "127.0.0.0/8", "::1/128")
		c.SetupToken = token
	})
	// With a trusted proxy the setup always needs the token.
	resp := e.postForm(t, "/setup", url.Values{
		"username": {"admin"}, "password": {"correct horse battery"},
		"confirm": {"correct horse battery"}, "setup_token": {token},
	})
	resp.Body.Close()
	if resp.Header.Get("Location") != "/" {
		t.Fatalf("setup = %q", resp.Header.Get("Location"))
	}
	e.loadCSRF(t)
	form := url.Values{"username": {"admin"}, "password": {"wrong password"}}

	// One client failing five times locks that client, not the whole site.
	for i := 0; i < 5; i++ {
		resp := e.do(t, http.MethodPost, "/login", strings.NewReader(form.Encode()),
			map[string]string{
				"Content-Type":    "application/x-www-form-urlencoded",
				"X-Forwarded-For": "203.0.113.9",
			})
		resp.Body.Close()
	}
	resp = e.do(t, http.MethodPost, "/login", strings.NewReader(form.Encode()),
		map[string]string{
			"Content-Type":    "application/x-www-form-urlencoded",
			"X-Forwarded-For": "203.0.113.9",
		})
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/login?error=rate_limited" {
		t.Fatalf("the offending client = %q, want rate_limited", loc)
	}

	// A different client behind the same proxy can still log in.
	good := url.Values{"username": {"admin"}, "password": {"correct horse battery"}}
	resp = e.do(t, http.MethodPost, "/login", strings.NewReader(good.Encode()),
		map[string]string{
			"Content-Type":    "application/x-www-form-urlencoded",
			"X-Forwarded-For": "203.0.113.10",
		})
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("another client behind the proxy = %q, want it to log in", loc)
	}
}

func TestSessionEndsAtAbsoluteLifetime(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	// Move the session's creation time past the absolute lifetime.
	e.dbExec(t, `UPDATE sessions SET created_at = ?`, time.Now().Add(-sessionMaxLife-time.Hour).Unix())
	if resp := e.get(t, "/api/summary"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired session = %d, want 401", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

func TestSessionRenewalRefreshesCookie(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	// Make the stored expiry old enough to trigger a renewal.
	e.dbExec(t, `UPDATE sessions SET expires_at = ?`, time.Now().Add(time.Hour).Unix())
	resp := e.get(t, "/api/summary")
	resp.Body.Close()
	var maxAge int
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			maxAge = c.MaxAge
		}
	}
	if maxAge <= int(time.Hour.Seconds()) {
		t.Fatalf("cookie Max-Age = %d, want it extended to the session lifetime", maxAge)
	}
}

func TestTrailingJSONIsRefused(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	body := `{"name":"x","provider":"newapi","base_url":"https://a.com","secret":"s","enabled":true}{"more":1}`
	resp := e.do(t, http.MethodPost, "/api/accounts", strings.NewReader(body), map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": e.csrf,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("trailing data = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// An oversized body is refused before it is parsed.
	big := strings.Repeat("x", 70<<10)
	resp = e.do(t, http.MethodPost, "/api/accounts", strings.NewReader(`{"notes":"`+big+`"}`), map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-CSRF-Token": e.csrf,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestLoginFormIsSizeLimited(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	form := url.Values{"username": {"admin"}, "password": {strings.Repeat("x", 64<<10)}}
	resp := e.postForm(t, "/login", form)
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/login?error=bad_request" {
		t.Fatalf("oversized login form = %q, want bad_request", loc)
	}
}

func TestPrivateUpstreamOverride(t *testing.T) {
	e := newTestEnvCfg(t, func(c *config.Config) { c.AllowPrivateUpstream = true })
	e.setup(t)
	resp := e.postJSON(t, "/api/accounts", map[string]any{
		"name": "x", "provider": "newapi", "base_url": "http://127.0.0.1:8080",
		"secret": "s", "enabled": true,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("with the override = %d, want 201", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestPasswordChangeKeepsThePageUsable(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	oldCSRF := e.csrf
	resp := e.postJSON(t, "/api/password", map[string]any{
		"current": "correct horse battery",
		"new":     "another correct horse",
		"confirm": "another correct horse",
	}, true)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("change password = %d: %s", resp.StatusCode, body)
	}
	// The CSRF cookie is unchanged, so the open page can keep writing without
	// a reload.
	var newCSRF string
	for _, c := range resp.Cookies() {
		if c.Name == csrfCookie {
			newCSRF = c.Value
		}
	}
	resp.Body.Close()
	if newCSRF != oldCSRF {
		t.Fatalf("CSRF token changed from %q to %q; an open page would break", oldCSRF, newCSRF)
	}
	// The same token still works with the new session cookie.
	resp = e.postJSON(t, "/api/accounts", map[string]any{
		"name": "x", "provider": "newapi", "base_url": "https://example.com",
		"secret": "s", "enabled": true,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("write after the password change = %d, want 201", resp.StatusCode)
	}
	resp.Body.Close()
	// The old password no longer works.
	resp = e.postForm(t, "/login", url.Values{"username": {"admin"}, "password": {"correct horse battery"}})
	resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Location"), "error=invalid") {
		t.Fatalf("old password still accepted: %q", resp.Header.Get("Location"))
	}
}

func TestLostCSRFCookieIsReissuedOnPageLoad(t *testing.T) {
	e := newTestEnv(t)
	e.setup(t)
	// The browser still has the session cookie but lost the readable CSRF
	// cookie, for example because it was cleared by a privacy extension.
	u, _ := url.Parse(e.srv.URL)
	jar, _ := cookiejar.New(nil)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name != sessionCookie {
			continue
		}
		jar.SetCookies(u, []*http.Cookie{{Name: c.Name, Value: c.Value, Path: "/"}})
	}
	bare := &testEnv{srv: e.srv, client: &http.Client{Jar: jar}, st: e.st}

	resp := bare.get(t, "/")
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == csrfCookie && c.Value != "" {
			bare.csrf = c.Value
		}
	}
	if bare.csrf == "" {
		t.Fatal("a page load did not reissue the CSRF cookie")
	}
	// The reissued token works for a write.
	resp = bare.postJSON(t, "/api/accounts", map[string]any{
		"name": "x", "provider": "newapi", "base_url": "https://example.com",
		"secret": "s", "enabled": true,
	}, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("write with the reissued token = %d, want 201", resp.StatusCode)
	}
	resp.Body.Close()

	// An API call must not be able to obtain a token.
	jar2, _ := cookiejar.New(nil)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name != sessionCookie {
			continue
		}
		jar2.SetCookies(u, []*http.Cookie{{Name: c.Name, Value: c.Value, Path: "/"}})
	}
	apiOnly := &testEnv{srv: e.srv, client: &http.Client{Jar: jar2}, st: e.st}
	resp = apiOnly.do(t, http.MethodGet, "/api/summary", nil, map[string]string{"Accept": "application/json"})
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == csrfCookie {
			t.Fatal("an API response must not hand out a CSRF token")
		}
	}

	// A cross-origin frame or fetch must not be able to rotate the token of
	// a page that is already open.
	jar3, _ := cookiejar.New(nil)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name != sessionCookie {
			continue
		}
		jar3.SetCookies(u, []*http.Cookie{{Name: c.Name, Value: c.Value, Path: "/"}})
	}
	embed := &testEnv{srv: e.srv, client: &http.Client{Jar: jar3}, st: e.st}
	resp = embed.do(t, http.MethodGet, "/", nil, map[string]string{
		"Sec-Fetch-Dest": "iframe",
		"Sec-Fetch-Mode": "navigate",
	})
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == csrfCookie {
			t.Fatal("an embedded navigation must not hand out a CSRF token")
		}
	}
}
