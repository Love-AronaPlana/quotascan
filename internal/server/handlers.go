package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/auth"
	"github.com/Love-AronaPlana/quotascan/internal/collector"
	"github.com/Love-AronaPlana/quotascan/internal/netguard"
	"github.com/Love-AronaPlana/quotascan/internal/provider"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// maxFormBody bounds a form post. The default of net/http is 10 MB, which is
// far more than a login form needs.
const maxFormBody = 8 << 10

// parseForm reads a form body with a size limit.
func parseForm(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	return r.ParseForm()
}

// safeLabel makes an attacker-supplied value safe to write to the log: it
// keeps only the first few characters and drops control characters.
func safeLabel(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 32 {
			break
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// --- public pages ----------------------------------------------------------

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.firstRun.Load() {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if sess, _ := s.currentSession(nil, r); sess != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	settings, _ := s.st.LoadSettings()
	s.render(w, r, "login", map[string]any{
		"Title": "登录", "SiteTitle": settings.SiteTitle,
		"Error": r.URL.Query().Get("error"),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.firstRun.Load() {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if err := parseForm(w, r); err != nil {
		http.Redirect(w, r, "/login?error=bad_request", http.StatusSeeOther)
		return
	}
	// The limiter is keyed on the transport peer, unless the request came
	// through a listed proxy. In that case every client shares the proxy's
	// address, so the key is the forwarded client address, which the proxy
	// controls and a client cannot forge.
	ip := s.limiterKey(r)
	if wait, ok := s.limiter.RetryAfter(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Redirect(w, r, "/login?error=rate_limited", http.StatusSeeOther)
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	user, err := s.st.UserByUsername(username)
	// Always run a hash comparison so a missing user and a wrong password
	// take the same time.
	hash := dummyPasswordHash
	if err == nil {
		hash = user.PasswordHash
	}
	ok, verr := auth.VerifyPassword(hash, password)
	if err != nil || verr != nil || !ok {
		s.limiter.Fail(ip)
		s.log.Warn("login failed", "user", safeLabel(username), "ip", ip)
		http.Redirect(w, r, "/login?error=invalid", http.StatusSeeOther)
		return
	}
	s.limiter.Reset(ip)
	if err := s.st.TouchLogin(user.ID); err != nil {
		s.log.Error("touch login", "err", err)
	}
	if err := s.issueSession(w, r, user.ID); err != nil {
		s.log.Error("issue session", "err", err)
		http.Redirect(w, r, "/login?error=server", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	if !s.firstRun.Load() {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, r, "setup", map[string]any{
		"Title": "初始化", "SiteTitle": "QuotaScan",
		// The field asks for the setup token, so it must match what the
		// handler will require: anything but a direct loopback request.
		"Remote":  s.fromTrustedProxy(r) || !isLoopback(peerIP(r)),
		"Error":   r.URL.Query().Get("error"),
		"Version": s.version,
	})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !s.firstRun.Load() {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := parseForm(w, r); err != nil {
		http.Redirect(w, r, "/setup?error=bad_request", http.StatusSeeOther)
		return
	}
	// The setup page is public while it is open, and every attempt runs a
	// password hash. Throttle it like a login so it cannot be used as a CPU
	// amplifier.
	ip := s.limiterKey(r)
	if wait, ok := s.limiter.RetryAfter(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Redirect(w, r, "/setup?error=rate_limited", http.StatusSeeOther)
		return
	}
	// Creating the first administrator from a remote address needs the token
	// printed in the startup log, so an exposed port cannot be claimed. The
	// decision uses the transport-level peer address, never a forwarding
	// header: a client could otherwise claim to be 127.0.0.1 and skip the
	// token check. A request that arrived through a listed proxy is treated
	// as remote even when the proxy itself runs on loopback.
	if s.fromTrustedProxy(r) || !isLoopback(ip) {
		if s.cfg.SetupToken == "" || !auth.Equal(strings.TrimSpace(r.FormValue("setup_token")), s.cfg.SetupToken) {
			s.limiter.Fail(ip)
			s.log.Warn("remote setup refused", "ip", ip)
			http.Redirect(w, r, "/setup?error=token", http.StatusSeeOther)
			return
		}
	}
	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	confirm := r.FormValue("confirm")
	if username == "" || len([]rune(username)) > 40 {
		s.limiter.Fail(ip)
		http.Redirect(w, r, "/setup?error=username", http.StatusSeeOther)
		return
	}
	if password != confirm {
		s.limiter.Fail(ip)
		http.Redirect(w, r, "/setup?error=mismatch", http.StatusSeeOther)
		return
	}
	if err := auth.ValidatePassword(password); err != nil {
		s.limiter.Fail(ip)
		http.Redirect(w, r, "/setup?error=password", http.StatusSeeOther)
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		http.Redirect(w, r, "/setup?error=password", http.StatusSeeOther)
		return
	}
	user, err := s.st.CreateFirstUser(username, hash)
	if err != nil {
		if errors.Is(err, store.ErrAlreadyInitialized) {
			// Another request finished the setup first.
			s.firstRun.Store(false)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		s.log.Error("create first user", "err", err)
		http.Redirect(w, r, "/setup?error=server", http.StatusSeeOther)
		return
	}
	s.firstRun.Store(false)
	s.limiter.Reset(ip)
	s.log.Info("first administrator created", "user", safeLabel(username))
	if err := s.issueSession(w, r, user.ID); err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.clearSession(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// --- authenticated pages ---------------------------------------------------

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "app", s.appData(r, "dashboard", "总览", nil))
}

func (s *Server) handleAccountDetail(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.st.GetAccount(id); err != nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, "app", s.appData(r, "account", "账号详情", id))
}

func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "app", s.appData(r, "settings", "设置", nil))
}

// appData builds what every authenticated page needs: the shell values for
// the template plus the JSON block the React application reads. accountID is
// nil on the pages that do not belong to one account.
func (s *Server) appData(r *http.Request, route, title string, accountID any) map[string]any {
	settings, _ := s.st.LoadSettings()
	sess := sessionFrom(r)
	username := ""
	if sess != nil {
		username = sess.Username
	}
	firing, _ := s.st.FiringCount()
	return map[string]any{
		"Title":     title,
		"SiteTitle": settings.SiteTitle,
		"PageData": map[string]any{
			"route":        route,
			"accountId":    accountID,
			"currency":     settings.DisplayCurrency,
			"username":     username,
			"siteTitle":    settings.SiteTitle,
			"version":      s.version,
			"firingAlerts": firing,
			"path":         r.URL.Path,
		},
	}
}

// checkUpstream refuses a site or channel URL that points at the machine
// itself or at a private network. The same rule is enforced again in the
// dialer, after DNS, so a name cannot be rebound to an internal address.
func (s *Server) checkUpstream(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return netguard.CheckURL(raw, s.cfg.AllowPrivateUpstream)
}

// --- JSON API --------------------------------------------------------------

func (s *Server) apiSummary(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.st.ListAccounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取账号失败")
		return
	}
	settings, err := s.st.LoadSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取设置失败")
		return
	}
	firing, _ := s.st.FiringCount()
	var totalUSD, totalCNY float64
	walletCount := 0
	for i := range accounts {
		a := &accounts[i]
		// Attach the 24-hour burn rate so the dashboard can show how fast
		// a balance is being spent and how long it will last.
		if perHour, err := s.st.SpendWindow(a.ID, 24); err == nil && perHour != nil && *perHour > 0 {
			a.BurnPerHourUSD = perHour
			if a.RemainingUSD != nil {
				left := *a.RemainingUSD / *perHour
				a.HoursLeft = &left
			}
		}
		if a.RemainingUSD != nil && a.Kind == provider.KindWallet {
			totalUSD += *a.RemainingUSD
			walletCount++
		}
		if a.RemainingCNY != nil && a.Kind == provider.KindWallet {
			totalCNY += *a.RemainingCNY
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accounts":         accounts,
		"total_usd":        totalUSD,
		"total_cny":        totalCNY,
		"wallet_count":     walletCount,
		"account_count":    len(accounts),
		"firing_alerts":    firing,
		"display_currency": settings.DisplayCurrency,
		"default_fx":       settings.DefaultFX,
	})
}

func (s *Server) apiAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.st.ListAccounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取账号失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

// apiAccount returns one account with its latest snapshot.
func (s *Server) apiAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.col.ViewOf(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "账号不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "读取账号失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": view})
}

func (s *Server) apiCreateAccount(w http.ResponseWriter, r *http.Request) {
	var in store.AccountInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkUpstream(in.BaseURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, err := s.st.CreateAccount(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("account created", "name", a.Name, "provider", a.Provider, "by", sessionFrom(r).Username)
	s.col.Wake()
	writeJSON(w, http.StatusCreated, map[string]any{"account": a})
}

func (s *Server) apiUpdateAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var in store.AccountInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkUpstream(in.BaseURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, err := s.st.UpdateAccount(id, in)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	if !a.Enabled {
		_ = s.st.ResolveAlertsForAccount(id)
	}
	// The cached panel session belonged to the previous site or login.
	s.col.ForgetAccount(id)
	s.log.Info("account updated", "id", id, "name", a.Name, "by", sessionFrom(r).Username)
	s.col.Wake()
	writeJSON(w, http.StatusOK, map[string]any{"account": a})
}

func (s *Server) apiDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.st.DeleteAccount(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "账号不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "删除失败")
		return
	}
	s.log.Info("account deleted", "id", id, "by", sessionFrom(r).Username)
	s.col.ForgetAccount(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiRefreshAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.col.FetchNow(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "账号不存在")
			return
		}
		if errors.Is(err, collector.ErrBusy) {
			// Another fetch for this account is still running. Reporting it
			// lets the page keep the old values instead of hanging.
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		if errors.Is(err, collector.ErrDisabled) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "抓取失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": view})
}

func (s *Server) apiHistory(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hours := 24
	if v := r.URL.Query().Get("hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 24*366 {
			hours = n
		}
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
	var points []store.HistoryPoint
	// Long windows come from the hourly rollup, short ones from raw samples.
	if hours > 24*14 {
		points, err = s.st.HourlyHistory(id, since)
	} else {
		points, err = s.st.History(id, since, 3000)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取历史失败")
		return
	}
	if points == nil {
		points = []store.HistoryPoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"points": points, "hours": hours})
}

func (s *Server) apiSnapshots(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	rows, err := s.st.RecentSnapshots(id, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取记录失败")
		return
	}
	if rows == nil {
		rows = []store.Snapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": rows})
}

func (s *Server) apiAlerts(w http.ResponseWriter, r *http.Request) {
	only := r.URL.Query().Get("state") == "firing"
	alerts, err := s.st.ListAlerts(only)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取告警失败")
		return
	}
	if alerts == nil {
		alerts = []store.Alert{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": alerts})
}

func (s *Server) apiGetSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.st.LoadSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取设置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
}

func (s *Server) apiSaveSettings(w http.ResponseWriter, r *http.Request) {
	var in store.Settings
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	before, _ := s.st.LoadSettings()
	if err := s.st.SaveSettings(in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.DefaultInterval != before.DefaultInterval {
		_ = s.st.RescheduleAll(int64(in.DefaultInterval))
		s.col.Wake()
	}
	s.log.Info("settings saved", "by", sessionFrom(r).Username)
	saved, err := s.st.LoadSettings()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"settings": in})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved})
}

func (s *Server) apiChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.st.ListChannels()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取通知渠道失败")
		return
	}
	if channels == nil {
		channels = []store.Channel{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (s *Server) apiCreateChannel(w http.ResponseWriter, r *http.Request) {
	var in store.ChannelInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkUpstream(in.Endpoint); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ch, err := s.st.CreateChannel(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("channel created", "name", ch.Name, "kind", ch.Kind, "by", sessionFrom(r).Username)
	writeJSON(w, http.StatusCreated, map[string]any{"channel": ch})
}

func (s *Server) apiUpdateChannel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var in store.ChannelInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkUpstream(in.Endpoint); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ch, err := s.st.UpdateChannel(id, in)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	s.log.Info("channel updated", "id", id, "by", sessionFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch})
}

func (s *Server) apiDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.st.DeleteChannel(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "渠道不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiTestChannel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.col.TestChannel(r.Context(), id); err != nil {
		writeError(w, http.StatusBadGateway, "发送失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiChangePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
		Confirm string `json:"confirm"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sess := sessionFrom(r)
	// The raw token is needed to re-issue the cookie. Only the hash is
	// stored, so a request that did not carry it cannot be served.
	csrfRaw := r.Header.Get("X-CSRF-Token")
	if csrfRaw == "" {
		writeError(w, http.StatusForbidden, "CSRF 校验失败，请刷新页面后重试")
		return
	}
	user, err := s.st.UserByID(sess.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取用户失败")
		return
	}
	// A wrong current password is a failed login attempt, so it is throttled
	// the same way.
	limiterKey := s.limiterKey(r)
	if wait, ok := s.limiter.RetryAfter(limiterKey); !ok {
		writeError(w, http.StatusTooManyRequests, "尝试次数过多，请 "+strconv.Itoa(int(wait.Seconds())+1)+" 秒后再试")
		return
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, in.Current)
	if err != nil || !ok {
		s.limiter.Fail(limiterKey)
		writeError(w, http.StatusBadRequest, "当前密码不正确")
		return
	}
	if in.New != in.Confirm {
		writeError(w, http.StatusBadRequest, "两次输入的新密码不一致")
		return
	}
	if err := auth.ValidatePassword(in.New); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(in.New)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The password change, the removal of every session and the replacement
	// session for this browser happen in one transaction. A failure at any
	// step leaves the account exactly as it was. The replacement keeps the
	// CSRF token of the old session so the open page stays usable.
	token, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成会话失败")
		return
	}
	expires := time.Now().Add(sessionTTL)
	if err := s.st.RotatePassword(user.ID, hash, auth.HashToken(token),
		sess.CSRF, expires.Unix(), s.clientIP(r), r.UserAgent()); err != nil {
		s.log.Error("rotate password", "err", err)
		writeError(w, http.StatusInternalServerError, "保存密码失败")
		return
	}
	s.limiter.Reset(limiterKey)
	s.clearCookies(w, r, sessionCookie, csrfCookie)
	s.writeSessionCookies(w, r, token, csrfRaw, expires)
	s.log.Info("password changed", "user", user.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiSystem(w http.ResponseWriter, r *http.Request) {
	raw, hourly, oldest, err := s.st.SnapshotStats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取统计失败")
		return
	}
	size, _ := s.st.DatabaseSize()
	accounts, _ := s.st.AccountCount()
	writeJSON(w, http.StatusOK, map[string]any{
		"version":          s.version,
		"uptime_sec":       int64(time.Since(s.startedAt).Seconds()),
		"accounts":         accounts,
		"raw_snapshots":    raw,
		"hourly_snapshots": hourly,
		"oldest_snapshot":  oldest,
		"database_bytes":   size,
		"subscribers":      s.hub.Subscribers(),
	})
}

func (s *Server) apiPrune(w http.ResponseWriter, r *http.Request) {
	s.col.Prune()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
