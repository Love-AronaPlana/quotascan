// Package server exposes the dashboard, the JSON API and the login flow.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/auth"
	"github.com/Love-AronaPlana/quotascan/internal/collector"
	"github.com/Love-AronaPlana/quotascan/internal/config"
	"github.com/Love-AronaPlana/quotascan/internal/events"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

const (
	// Plain names are used on a cleartext connection, where a __Host- prefix
	// would be rejected by the browser.
	sessionCookie = "qs_session"
	csrfCookie    = "qs_csrf"
	// Host-prefixed names are used over HTTPS. They are accepted only with
	// Secure and Path=/ and no Domain, so a sibling subdomain cannot overwrite
	// them.
	hostSessionCookie = "__Host-qs_session"
	hostCSRFCookie    = "__Host-qs_csrf"
	sessionTTL        = 7 * 24 * time.Hour
	// sessionMaxLife caps how long a session can be kept alive by using it.
	// Without a cap, logging in once every six days would renew it forever.
	sessionMaxLife = 30 * 24 * time.Hour
	// maxSessionsPerUser bounds how many live sessions one account keeps.
	maxSessionsPerUser = 5
)

// Server wires the HTTP handlers.
type Server struct {
	cfg       *config.Config
	st        *store.Store
	col       *collector.Collector
	hub       *events.Hub
	log       *slog.Logger
	limiter   *auth.LoginLimiter
	startedAt time.Time
	version   string

	// firstRun is true until the first administrator exists.
	firstRun atomic.Bool

	// health caches the last database check so the unauthenticated endpoint
	// cannot be used to hammer the single database connection.
	healthMu      sync.Mutex
	healthChecked time.Time
	healthOK      bool
}

// New builds a Server. version is shown in the UI footer.
func New(cfg *config.Config, st *store.Store, col *collector.Collector, hub *events.Hub,
	log *slog.Logger, version string) (*Server, error) {
	n, err := st.UserCount()
	if err != nil {
		return nil, err
	}
	if dummyPasswordHash == "" {
		hash, err := auth.HashPassword(randomPassword())
		if err != nil {
			return nil, err
		}
		dummyPasswordHash = hash
	}
	s := &Server{
		cfg:       cfg,
		st:        st,
		col:       col,
		hub:       hub,
		log:       log,
		limiter:   auth.NewLoginLimiter(5, 15*time.Minute),
		startedAt: time.Now(),
		version:   version,
	}
	s.firstRun.Store(n == 0)
	return s, nil
}

// dummyPasswordHash is verified when the username does not exist, so a
// missing user and a wrong password take the same time. It is generated with
// the real parameters at startup, never written by hand.
var dummyPasswordHash string

func randomPassword() string {
	token, err := auth.NewToken()
	if err != nil {
		// A failed random source is fatal for a security-sensitive value.
		panic("quotascan: cannot read random bytes: " + err.Error())
	}
	return token
}

// FirstRun reports whether the database has no user yet.
func (s *Server) FirstRun() bool { return s.firstRun.Load() }

// Prune drops login-attempt records that have aged out.
func (s *Server) Prune() { s.limiter.Prune() }

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public pages.
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("GET /setup", s.handleSetupPage)
	mux.HandleFunc("POST /setup", s.handleSetup)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /assets/", s.handleAsset)

	// Authenticated pages.
	mux.Handle("GET /{$}", s.requireAuth(http.HandlerFunc(s.handleDashboard)))
	mux.Handle("GET /status", s.requireAuth(http.HandlerFunc(s.handleStatusPage)))
	mux.Handle("GET /accounts/{id}", s.requireAuth(http.HandlerFunc(s.handleAccountDetail)))
	mux.Handle("GET /settings", s.requireAuth(http.HandlerFunc(s.handleSettingsPage)))
	mux.Handle("POST /logout", s.requireAuth(http.HandlerFunc(s.handleLogout)))

	// JSON API.
	mux.Handle("GET /api/summary", s.requireAuth(http.HandlerFunc(s.apiSummary)))
	mux.Handle("GET /api/status", s.requireAuth(http.HandlerFunc(s.apiStatus)))
	mux.Handle("GET /api/accounts", s.requireAuth(http.HandlerFunc(s.apiAccounts)))
	mux.Handle("GET /api/accounts/{id}", s.requireAuth(http.HandlerFunc(s.apiAccount)))
	mux.Handle("POST /api/accounts", s.requireAuth(http.HandlerFunc(s.apiCreateAccount)))
	mux.Handle("PUT /api/accounts/{id}", s.requireAuth(http.HandlerFunc(s.apiUpdateAccount)))
	mux.Handle("DELETE /api/accounts/{id}", s.requireAuth(http.HandlerFunc(s.apiDeleteAccount)))
	mux.Handle("POST /api/accounts/{id}/refresh", s.requireAuth(http.HandlerFunc(s.apiRefreshAccount)))
	mux.Handle("GET /api/accounts/{id}/history", s.requireAuth(http.HandlerFunc(s.apiHistory)))
	mux.Handle("GET /api/accounts/{id}/snapshots", s.requireAuth(http.HandlerFunc(s.apiSnapshots)))
	mux.Handle("GET /api/alerts", s.requireAuth(http.HandlerFunc(s.apiAlerts)))
	mux.Handle("GET /api/settings", s.requireAuth(http.HandlerFunc(s.apiGetSettings)))
	mux.Handle("PUT /api/settings", s.requireAuth(http.HandlerFunc(s.apiSaveSettings)))
	mux.Handle("GET /api/channels", s.requireAuth(http.HandlerFunc(s.apiChannels)))
	mux.Handle("POST /api/channels", s.requireAuth(http.HandlerFunc(s.apiCreateChannel)))
	mux.Handle("PUT /api/channels/{id}", s.requireAuth(http.HandlerFunc(s.apiUpdateChannel)))
	mux.Handle("DELETE /api/channels/{id}", s.requireAuth(http.HandlerFunc(s.apiDeleteChannel)))
	mux.Handle("POST /api/channels/{id}/test", s.requireAuth(http.HandlerFunc(s.apiTestChannel)))
	mux.Handle("POST /api/password", s.requireAuth(http.HandlerFunc(s.apiChangePassword)))
	mux.Handle("GET /api/system", s.requireAuth(http.HandlerFunc(s.apiSystem)))
	mux.Handle("POST /api/system/prune", s.requireAuth(http.HandlerFunc(s.apiPrune)))
	mux.Handle("GET /api/events", s.requireAuth(http.HandlerFunc(s.apiEvents)))

	return s.securityHeaders(mux)
}

// securityHeaders applies the headers that protect every response.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
				"connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; "+
				"form-action 'self'; frame-ancestors 'none'")
		if s.isHTTPS(r) {
			// No includeSubDomains: a self-hosted dashboard often shares a
			// domain with plain-HTTP services that must keep working.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// fromTrustedProxy reports whether the request arrived from a reverse proxy
// the operator listed. Without a list every request is treated as coming
// straight from the client, so no header can be forged.
func (s *Server) fromTrustedProxy(r *http.Request) bool {
	if !s.cfg.TrustProxy || len(s.cfg.TrustedProxies) == 0 {
		return false
	}
	return s.isTrustedProxyIP(net.ParseIP(peerIP(r)))
}

// isTrustedProxyIP reports whether an address is one of the listed reverse
// proxies.
func (s *Server) isTrustedProxyIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range s.cfg.TrustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// isHTTPS reports whether the request reached the client over TLS. The
// forwarding header is only believed when the request came from a listed
// proxy, so a client cannot claim HTTPS on a plain connection.
func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !s.fromTrustedProxy(r) {
		return false
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		return false
	}
	// The right-most value is the one the closest proxy wrote. A proxy that
	// appends to the header instead of overwriting it leaves the client's own
	// value on the left, so the left-most one must not be trusted.
	parts := strings.Split(proto, ",")
	return strings.EqualFold(strings.TrimSpace(parts[len(parts)-1]), "https")
}

// clientIP returns the address of the client that sent the request, using the
// forwarding header only when the request came through a listed proxy. It is
// used for the audit trail and for the limiter key behind a proxy.
func (s *Server) clientIP(r *http.Request) string {
	if s.fromTrustedProxy(r) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			// Walk from the right and take the first address that is not one
			// of our own proxies. A proxy that appends leaves the client's
			// own value on the left, which must not be trusted.
			parts := strings.Split(xff, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				candidate := strings.TrimSpace(parts[i])
				ip := net.ParseIP(candidate)
				if ip == nil {
					continue
				}
				if !s.isTrustedProxyIP(ip) {
					return candidate
				}
			}
		}
		if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(xr) != nil {
			return xr
		}
	}
	return peerIP(r)
}

// limiterKey returns the address the login limiter counts against.
//
// Behind a listed reverse proxy every client shares the proxy's own address,
// so one person typing a wrong password five times would lock everybody out.
// In that case the forwarded client address is used, and it cannot be forged
// because the request is known to have come through the proxy. Without a
// listed proxy the transport peer is used, so a client cannot pick its own
// bucket by sending a header.
func (s *Server) limiterKey(r *http.Request) string {
	if s.fromTrustedProxy(r) {
		if ip := s.clientIP(r); ip != "" {
			return ip
		}
	}
	return peerIP(r)
}

func isLoopback(addr string) bool {
	ip := net.ParseIP(addr)
	return ip != nil && ip.IsLoopback()
}

// peerIP returns the address the request actually came from, ignoring any
// forwarding header. Security decisions that grant extra trust must use this,
// because X-Forwarded-For is supplied by the client unless a trusted proxy
// rewrites it.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// secureCookies decides whether cookies carry the Secure flag.
func (s *Server) secureCookies(r *http.Request) bool {
	switch s.cfg.CookieSecure {
	case "true":
		return true
	case "false":
		return false
	default:
		return s.isHTTPS(r)
	}
}

// --- session helpers -------------------------------------------------------

type sessionContext struct {
	UserID   int64
	Username string
	CSRF     string
	// CSRFRaw is the token the browser sent, when it had one. A page render
	// uses it instead of reading the cookie again, so the token in the page
	// always matches the session even if two cookie names are present.
	CSRFRaw string
	Hash    string
}

type ctxKey int

const sessionKey ctxKey = 1

func sessionFrom(r *http.Request) *sessionContext {
	v, _ := r.Context().Value(sessionKey).(*sessionContext)
	return v
}

// requireAuth rejects requests without a valid session.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.firstRun.Load() {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		sess, err := s.currentSession(w, r)
		if err != nil || sess == nil {
			if wantsJSON(r) {
				writeError(w, http.StatusUnauthorized, "登录已过期，请重新登录")
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		// State-changing requests must carry the CSRF token in a header.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			token := r.Header.Get("X-CSRF-Token")
			if token == "" {
				// Plain HTML forms cannot set a header, so they post the
				// token in a field instead.
				ct := r.Header.Get("Content-Type")
				if strings.HasPrefix(ct, "application/x-www-form-urlencoded") ||
					strings.HasPrefix(ct, "multipart/form-data") {
					if err := parseForm(w, r); err == nil {
						token = r.FormValue("csrf_token")
					}
				}
			}
			if token == "" || !auth.Equal(auth.HashToken(token), sess.CSRF) {
				writeError(w, http.StatusForbidden, "CSRF 校验失败，请刷新页面后重试")
				return
			}
		}
		ctx := context.WithValue(r.Context(), sessionKey, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// currentSession resolves the session cookie. When w is not nil and the
// session is renewed, the cookies are refreshed too, so the browser lifetime
// follows the database one.
func (s *Server) currentSession(w http.ResponseWriter, r *http.Request) (*sessionContext, error) {
	token := ""
	csrfToken := ""
	hostOnly := false
	for _, name := range []string{hostSessionCookie, sessionCookie} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			token = c.Value
			hostOnly = name == hostSessionCookie
			break
		}
	}
	// A browser only sends the host-prefixed CSRF cookie over a secure
	// request, so it is preferred. The plain name is read only when the
	// session itself arrived under the plain name, which keeps a cookie
	// planted by a sibling subdomain from being used with a plain session.
	if hostOnly {
		if c, err := r.Cookie(hostCSRFCookie); err == nil {
			csrfToken = c.Value
		}
	} else if c, err := r.Cookie(csrfCookie); err == nil {
		csrfToken = c.Value
	}
	if token == "" {
		return nil, nil
	}
	hash := auth.HashToken(token)
	sess, err := s.st.SessionByHash(hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	// Slide the expiry forward once a day, but never past the absolute
	// lifetime measured from the first login.
	now := time.Now()
	hardLimit := time.Unix(sess.CreatedAt, 0).Add(sessionMaxLife)
	if now.After(hardLimit) {
		_ = s.st.DeleteSession(hash)
		return nil, nil
	}
	if remaining := time.Until(time.Unix(sess.ExpiresAt, 0)); remaining < sessionTTL-24*time.Hour {
		expires := now.Add(sessionTTL)
		if expires.After(hardLimit) {
			expires = hardLimit
		}
		if err := s.st.ExtendSession(hash, expires.Unix()); err != nil {
			s.log.Warn("extend session", "err", err)
		} else if w != nil {
			// The browser cookie was issued with a fixed lifetime, so it has
			// to be refreshed as well or the session would end after seven
			// days no matter what the database says.
			s.writeSessionCookies(w, r, token, csrfToken, expires)
		}
	} else if w != nil && csrfToken == "" && isDocumentNavigation(r) {
		// The session is valid but the browser has no CSRF cookie, so the
		// page it is about to render would have no token to send and every
		// write would be refused. The new cookie is only issued for a
		// top-level navigation to a document, which a cross-origin page
		// cannot read, so this cannot be used to rotate the token of a page
		// that is already open.
		if fresh, err := auth.NewToken(); err == nil {
			if err := s.st.SetSessionCSRF(hash, auth.HashToken(fresh)); err != nil {
				s.log.Warn("reissue csrf token", "err", err)
			} else {
				sess.CSRFToken = auth.HashToken(fresh)
				csrfToken = fresh
				s.writeSessionCookies(w, r, token, fresh, time.Unix(sess.ExpiresAt, 0))
			}
		}
	}
	return &sessionContext{
		UserID: sess.UserID, Username: sess.Username, CSRF: sess.CSRFToken,
		CSRFRaw: csrfToken, Hash: hash,
	}, nil
}

// cookieNames returns the session and CSRF cookie names for this request.
func (s *Server) cookieNames(r *http.Request) (session, csrf string) {
	if s.secureCookies(r) {
		return hostSessionCookie, hostCSRFCookie
	}
	return sessionCookie, csrfCookie
}

// isDocumentNavigation reports whether the request is a top-level navigation
// to a document, as far as the browser tells us. Browsers that do not send
// the Fetch Metadata headers fall back to a plain GET that does not ask for
// JSON.
func isDocumentNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet || wantsJSON(r) {
		return false
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	mode := r.Header.Get("Sec-Fetch-Mode")
	if dest == "" && mode == "" {
		return true
	}
	return dest == "document" && mode == "navigate"
}

// writeSessionCookies sets both cookies. The CSRF cookie is readable by the
// page script so it can attach the token header; the session cookie is not.
// An empty csrf is left out, so a refresh never replaces a token the page
// script already holds with an empty value.
func (s *Server) writeSessionCookies(w http.ResponseWriter, r *http.Request, token, csrf string, expires time.Time) {
	session, csrfName := s.cookieNames(r)
	secure := s.secureCookies(r)
	maxAge := int(time.Until(expires).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	http.SetCookie(w, &http.Cookie{
		Name: session, Value: token, Path: "/", HttpOnly: true,
		Secure: secure, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge,
	})
	if csrf == "" {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: csrfName, Value: csrf, Path: "/", HttpOnly: false,
		Secure: secure, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge,
	})
}

func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	token, err := auth.NewToken()
	if err != nil {
		return err
	}
	csrf, err := auth.NewToken()
	if err != nil {
		return err
	}
	expires := time.Now().Add(sessionTTL)
	if err := s.st.CreateSession(auth.HashToken(token), auth.HashToken(csrf), userID,
		expires.Unix(), s.clientIP(r), r.UserAgent()); err != nil {
		return err
	}
	// Keep the table bounded: a new login pushes out the oldest one.
	if err := s.st.KeepNewestSessions(userID, maxSessionsPerUser); err != nil {
		s.log.Warn("trim sessions", "err", err)
	}
	// The other pair of names is expired, so a browser that moved from plain
	// HTTP to HTTPS does not keep sending a stale cookie.
	s.clearCookies(w, r, sessionCookie, csrfCookie)
	s.writeSessionCookies(w, r, token, csrf, expires)
	return nil
}

func (s *Server) clearSession(w http.ResponseWriter, r *http.Request) {
	if sess := sessionFrom(r); sess != nil {
		_ = s.st.DeleteSession(sess.Hash)
	}
	s.clearCookies(w, r, hostSessionCookie, hostCSRFCookie, sessionCookie, csrfCookie)
}

// clearCookies expires the named cookies.
func (s *Server) clearCookies(w http.ResponseWriter, r *http.Request, names ...string) {
	secure := s.secureCookies(r)
	for _, name := range names {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: "", Path: "/",
			HttpOnly: name == sessionCookie || name == hostSessionCookie,
			Secure:   secure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
		})
	}
}

// --- helpers ---------------------------------------------------------------

func wantsJSON(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/") ||
		strings.Contains(r.Header.Get("Accept"), "application/json")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

// maxJSONBody bounds a JSON request body.
const maxJSONBody = 64 << 10

// readJSON decodes a request body, rejecting unknown fields, large bodies
// and anything that follows the JSON value.
func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
	if err != nil {
		return errors.New("读取请求体失败")
	}
	if len(body) > maxJSONBody {
		return fmt.Errorf("请求体超过 %d KB 上限", maxJSONBody>>10)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求体不是合法的 JSON：%w", err)
	}
	// A body must hold exactly one JSON value. Anything after it is
	// ambiguous and is refused instead of silently ignored.
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("请求体在 JSON 之后还有多余内容")
	}
	return nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("无效的 ID")
	}
	return id, nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	// The endpoint is public because the container health check uses it, so
	// the database is only pinged every few seconds and the last answer is
	// reused in between.
	const healthInterval = 3 * time.Second
	s.healthMu.Lock()
	fresh := time.Since(s.healthChecked) < healthInterval
	ok := s.healthOK
	s.healthMu.Unlock()
	if !fresh {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		err := s.st.DB().PingContext(ctx)
		cancel()
		ok = err == nil
		s.healthMu.Lock()
		s.healthChecked, s.healthOK = time.Now(), ok
		s.healthMu.Unlock()
	}
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "数据库不可用")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
