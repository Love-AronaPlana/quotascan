package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestNormalizeBaseURL(t *testing.T) {
	ok := map[string]string{
		"example.com":                       "https://example.com",
		"https://example.com/":              "https://example.com",
		"https://api.example.com/v1":        "https://api.example.com/v1",
		"http://192.168.1.10:3000":         "http://192.168.1.10:3000",
		" https://example.com/path/?a=1#x ": "https://example.com/path",
	}
	for in, want := range ok {
		got, err := NormalizeBaseURL(in)
		if err != nil {
			t.Errorf("NormalizeBaseURL(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"", "ftp://x", "https://", "https://u:p@host"} {
		if _, err := NormalizeBaseURL(in); err == nil {
			t.Errorf("NormalizeBaseURL(%q) expected error", in)
		}
	}
}

func newTestClient() *http.Client { return &http.Client{} }

func TestNewAPIWallet(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota_per_unit":500000,"quota_display_type":"USD","usd_exchange_rate":7.3}}`))
		case "/api/user/self":
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":4286,"username":"ltl","quota":244781207,"used_quota":11456550178,"group":"default","access_token":"should-not-be-stored"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f, _ := Get("newapi")
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("first attempt should use Bearer, got %q", gotAuth)
	}
	if bal.Kind != KindWallet || bal.Unit != "USD" {
		t.Fatalf("kind=%q unit=%q", bal.Kind, bal.Unit)
	}
	if bal.Remaining == nil || *bal.Remaining != 489.562414 {
		t.Fatalf("remaining = %v", bal.Remaining)
	}
	if bal.Used == nil || *bal.Used != 22913.100356 {
		t.Fatalf("used = %v", bal.Used)
	}
	if bal.SiteFX == nil || *bal.SiteFX != 7.3 {
		t.Fatalf("site fx = %v", bal.SiteFX)
	}
	if strings.Contains(string(bal.Raw), "should-not-be-stored") {
		t.Fatalf("raw payload leaked a field it should not keep: %s", bal.Raw)
	}
}

func TestNewAPILegacyRawTokenRetry(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		case "/api/user/self":
			auth := r.Header.Get("Authorization")
			seen = append(seen, auth)
			if strings.HasPrefix(auth, "Bearer ") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"success":false,"message":"invalid"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":1,"quota":500000,"used_quota":0}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f, _ := Get("newapi")
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != "Bearer legacy" || seen[1] != "legacy" {
		t.Fatalf("expected bearer then raw, got %#v", seen)
	}
	if bal.Remaining == nil || *bal.Remaining != 1 {
		t.Fatalf("remaining = %v", bal.Remaining)
	}
}

func TestNewAPIAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"success":false,"message":"Unauthorized, invalid access token"}`))
	}))
	defer srv.Close()

	f, _ := Get("newapi")
	_, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "bad"})
	if !IsAuth(err) {
		t.Fatalf("expected auth error, got %v", err)
	}
}

func TestUpstreamEchoOfCredentialIsScrubbed(t *testing.T) {
	const token = "nap-supersecrettokenvalue"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		// A hostile or careless relay echoes the submitted token back.
		_, _ = w.Write([]byte(`{"message":"token ` + token + ` is not allowed"}`))
	}))
	defer srv.Close()

	f, _ := Get("newapi")
	_, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: token})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("the upstream echo leaked the credential: %s", err)
	}
}

func TestPanelPasswordEchoIsScrubbed(t *testing.T) {
	const password = "panel-password-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/usage":
			_, _ = w.Write([]byte(`{"mode":"quota_limited","quota":{"remaining":3}}`))
		case "/api/v1/auth/login":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"wrong password ` + password + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	_, err := f.Fetch(context.Background(), newTestClient(), Target{
		BaseURL: srv.URL, Secret: "sk-x", LoginEmail: "a@b.c", LoginPassword: password,
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), password) {
		t.Fatalf("the upstream echo leaked the panel password: %s", err)
	}
}

func TestNewAPITokenDisplay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"quota_display_type":"TOKENS"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"id":1,"quota":123456,"used_quota":7}}`))
	}))
	defer srv.Close()

	f, _ := Get("newapi")
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if bal.Kind != KindTokens || bal.Unit != "tokens" || bal.Remaining == nil || *bal.Remaining != 123456 {
		t.Fatalf("unexpected balance %+v", bal)
	}
	if bal.SiteFX != nil {
		t.Fatal("token balances must not carry a currency rate")
	}
}

func TestSub2APIWallet(t *testing.T) {
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"mode":"unrestricted","isValid":true,"planName":"钱包余额","remaining":9933.30614987,"balance":9933.30614987,"unit":"USD","usage":{"today":{"cost":0}}}`))
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL + "/v1", Secret: "sk-x"})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/usage" {
		t.Fatalf("path = %q", path)
	}
	if auth != "Bearer sk-x" {
		t.Fatalf("auth = %q", auth)
	}
	if bal.Kind != KindWallet || bal.Remaining == nil || *bal.Remaining != 9933.30614987 {
		t.Fatalf("unexpected balance %+v", bal)
	}
}

func TestSub2APISubscription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"mode":"unrestricted","planName":"Pro","remaining":12.5,"unit":"USD","subscription":{"daily_usage_usd":7.5,"daily_limit_usd":20}}`))
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "sk-x"})
	if err != nil {
		t.Fatal(err)
	}
	if bal.Kind != KindSubscription || bal.Remaining == nil || *bal.Remaining != 12.5 {
		t.Fatalf("unexpected balance %+v", bal)
	}
}

func TestSub2APIQuotaLimitedIsNotAccountBalance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"mode":"quota_limited","status":"active","remaining":3,"unit":"USD","quota":{"limit":10,"used":7,"remaining":3,"unit":"USD"}}`))
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "sk-x"})
	if err != nil {
		t.Fatal(err)
	}
	if bal.Kind != KindKeyQuota {
		t.Fatalf("quota_limited must not be reported as the account wallet, got %q", bal.Kind)
	}
}

func TestSub2APIQuotaLimitedFallsBackToPanelLogin(t *testing.T) {
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/usage":
			_, _ = w.Write([]byte(`{"mode":"quota_limited","quota":{"remaining":3}}`))
		case "/api/v1/auth/login":
			logins++
			if r.Method != http.MethodPost {
				t.Errorf("login should be POST, got %s", r.Method)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"jwt","token_type":"Bearer","user":{"id":1}}}`))
		case "/api/v1/auth/me":
			if r.Header.Get("Authorization") != "Bearer jwt" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":33,"username":"u","balance":42.5,"frozen_balance":0,"total_recharged":50}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	cache := &sync.Map{}
	target := Target{BaseURL: srv.URL, Secret: "sk-x", LoginEmail: "a@b.c",
		LoginPassword: "pw", SessionCache: cache}
	bal, err := f.Fetch(context.Background(), newTestClient(), Target{
		BaseURL: srv.URL, Secret: "sk-x", LoginEmail: "a@b.c", LoginPassword: "pw", SessionCache: cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	if bal.Kind != KindWallet || bal.Remaining == nil || *bal.Remaining != 42.5 {
		t.Fatalf("unexpected balance %+v", bal)
	}

	// A second fetch with the same cache reuses the token: signing in on
	// every poll would trip the login rate limit of a panel.
	if _, err := f.Fetch(context.Background(), newTestClient(), target); err != nil {
		t.Fatal(err)
	}
	if logins != 1 {
		t.Fatalf("panel logins = %d, want 1", logins)
	}
}

func TestSub2APIPanelTokenIsRefreshedAfterRejection(t *testing.T) {
	logins := 0
	// The first two sessions are refused, so one fetch cannot succeed.
	reject := 2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/usage":
			_, _ = w.Write([]byte(`{"mode":"quota_limited","quota":{"remaining":3}}`))
		case "/api/v1/auth/login":
			logins++
			_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"jwt-` +
				strconv.Itoa(logins) + `"}}`))
		case "/api/v1/auth/me":
			if reject > 0 {
				reject--
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"id":1,"balance":7}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	cache := &sync.Map{}
	target := Target{BaseURL: srv.URL, Secret: "sk-x", LoginEmail: "a@b.c",
		LoginPassword: "pw", SessionCache: cache}
	// The cached token is refused. The adapter signs in once more, is refused
	// again, and reports the failure instead of looping.
	if _, err := f.Fetch(context.Background(), newTestClient(), target); err == nil {
		t.Fatal("a rejected panel session must be reported")
	}
	if _, ok := cache.Load("token"); ok {
		t.Fatal("a rejected panel token must be dropped from the cache")
	}
	if logins != 2 {
		t.Fatalf("panel logins in one fetch = %d, want exactly one retry (2)", logins)
	}
	// The next fetch signs in again and succeeds.
	if _, err := f.Fetch(context.Background(), newTestClient(), target); err != nil {
		t.Fatal(err)
	}
	if logins != 3 {
		t.Fatalf("panel logins = %d, want 3", logins)
	}
}

func TestSub2APIAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"API_KEY_REQUIRED","message":"API key is required"}`))
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	_, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: ""})
	if !IsAuth(err) {
		t.Fatalf("expected auth error, got %v", err)
	}
}

func TestSub2APIUnknownMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"mode":"something_new","remaining":1}`))
	}))
	defer srv.Close()

	f, _ := Get("sub2api")
	if _, err := f.Fetch(context.Background(), newTestClient(), Target{BaseURL: srv.URL, Secret: "k"}); err == nil {
		t.Fatal("unknown mode must fail instead of guessing a balance")
	}
}
