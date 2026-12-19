package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	key, _ := secretbox.GenerateKey()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(t.TempDir(), "test.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func f(v float64) *float64 { return &v }

func TestClipKeepsValidUTF8(t *testing.T) {
	s := strings.Repeat("余额不足", 40) // 160 runes, 480 bytes
	got := clip(s, 500)
	if len(got) != 480 {
		t.Fatalf("a value under the limit must not change: %d bytes", len(got))
	}
	got = clip(s, 100)
	if !utf8.ValidString(got) {
		t.Fatalf("clip cut a multi-byte character: %q", got)
	}
	if len([]rune(got)) != 100 {
		t.Fatalf("clip must count runes: got %d runes", len([]rune(got)))
	}
}

func TestLoadSettingsSurvivesOutOfRangeRow(t *testing.T) {
	st := newStore(t)
	// A value an older build or a hand edit could have left behind.
	if _, err := st.DB().Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, KeyDefaultInterval, "10"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, KeySiteTitle, "我的站点"); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings must not fail on a bad row: %v", err)
	}
	if got.DefaultInterval != 600 {
		t.Fatalf("out-of-range interval = %d, want the default 600", got.DefaultInterval)
	}
	if got.SiteTitle != "我的站点" {
		t.Fatalf("a valid setting must survive: %q", got.SiteTitle)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("the returned settings must be valid: %v", err)
	}
}

func TestRotatePasswordIsAtomic(t *testing.T) {
	st := newStore(t)
	u, err := st.CreateFirstUser("admin", "hash-1")
	if err != nil {
		t.Fatal(err)
	}
	exp := Now() + 3600
	for _, h := range []string{"old-1", "old-2"} {
		if err := st.CreateSession(h, "csrf-"+h, u.ID, exp, "127.0.0.1", "ua"); err != nil {
			t.Fatal(err)
		}
	}
	// Keep "old-2" as the current session and replace it with a new one.
	if err := st.RotatePassword(u.ID, "hash-2", "new-1", "csrf-old-2", exp, "127.0.0.1", "ua"); err != nil {
		t.Fatal(err)
	}
	got, err := st.UserByID(u.ID)
	if err != nil || got.PasswordHash != "hash-2" {
		t.Fatalf("password not replaced: %+v %v", got, err)
	}
	if _, err := st.SessionByHash("old-1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("another session must be dropped")
	}
	if _, err := st.SessionByHash("old-2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("the old session must be dropped as well, it is replaced")
	}
	replacement, err := st.SessionByHash("new-1")
	if err != nil {
		t.Fatalf("the replacement session is missing: %v", err)
	}
	if replacement.CSRFToken != "csrf-old-2" {
		t.Fatalf("the replacement must keep the CSRF token, got %q", replacement.CSRFToken)
	}
}

func TestKeepNewestSessions(t *testing.T) {
	st := newStore(t)
	u, err := st.CreateFirstUser("admin", "hash")
	if err != nil {
		t.Fatal(err)
	}
	exp := Now() + 3600
	for i := 0; i < 8; i++ {
		if err := st.CreateSession(fmt.Sprintf("s%d", i), "c", u.ID, exp, "127.0.0.1", "ua"); err != nil {
			t.Fatal(err)
		}
		// created_at has one-second resolution, so make the order explicit.
		if _, err := st.DB().Exec(`UPDATE sessions SET created_at = ? WHERE token_hash = ?`,
			Now()+int64(i), fmt.Sprintf("s%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.KeepNewestSessions(u.ID, 3); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`, u.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("sessions kept = %d, want 3", n)
	}
	for _, h := range []string{"s5", "s6", "s7"} {
		if _, err := st.SessionByHash(h); err != nil {
			t.Fatalf("newest session %s was dropped: %v", h, err)
		}
	}
}

func mustAccount(t *testing.T, st *Store, name string) *Account {
	t.Helper()
	a, err := st.CreateAccount(AccountInput{
		Name: name, Provider: "newapi", BaseURL: "https://" + name + ".example",
		Secret: "sk-" + name, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAccountSecretsRoundTrip(t *testing.T) {
	st := newStore(t)
	a, err := st.CreateAccount(AccountInput{
		Name: "x", Provider: "sub2api", BaseURL: "https://sub.example.com/v1",
		Secret: "sk-secret-value-1234", LoginEmail: "a@b.c", LoginPassword: "panel-pw",
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.SecretHint != "sk-…1234" || a.LoginPasswordHint == "" {
		t.Fatalf("hints = %q / %q", a.SecretHint, a.LoginPasswordHint)
	}
	c, err := st.AccountCredentials(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Secret != "sk-secret-value-1234" || c.LoginPassword != "panel-pw" || c.LoginEmail != "a@b.c" {
		t.Fatalf("credentials = %+v", c)
	}

	// The raw column must not contain the plaintext.
	var raw []byte
	if err := st.DB().QueryRow(`SELECT secret_enc FROM accounts WHERE id = ?`, a.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if string(raw) == "sk-secret-value-1234" {
		t.Fatal("secret stored in plaintext")
	}
}

func TestAccountUpdateKeepsSecret(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "keep")
	updated, err := st.UpdateAccount(a.ID, AccountInput{
		Name: "renamed", Provider: "newapi", BaseURL: a.BaseURL, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "renamed" || !updated.HasSecret || updated.SecretHint != a.SecretHint {
		t.Fatalf("update lost the secret: %+v", updated)
	}
	c, _ := st.AccountCredentials(a.ID)
	if c.Secret != "sk-keep" {
		t.Fatalf("secret after update = %q", c.Secret)
	}

	if _, err := st.UpdateAccount(a.ID, AccountInput{
		Name: "renamed", Provider: "newapi", BaseURL: a.BaseURL, Enabled: true, ClearSecret: true,
	}); err != nil {
		t.Fatal(err)
	}
	c, _ = st.AccountCredentials(a.ID)
	if c.Secret != "" {
		t.Fatalf("clear_secret left %q", c.Secret)
	}
}

func TestClearSecretKeepsPanelPassword(t *testing.T) {
	st := newStore(t)
	a, err := st.CreateAccount(AccountInput{
		Name: "x", Provider: "sub2api", BaseURL: "https://sub.example.com",
		Secret: "sk-old", LoginEmail: "a@b.c", LoginPassword: "panel-pw", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateAccount(a.ID, AccountInput{
		Name: "x", Provider: "sub2api", BaseURL: a.BaseURL, Enabled: true, ClearSecret: true,
	}); err != nil {
		t.Fatal(err)
	}
	c, _ := st.AccountCredentials(a.ID)
	if c.Secret != "" {
		t.Fatalf("secret = %q, want empty", c.Secret)
	}
	if c.LoginPassword != "panel-pw" {
		t.Fatalf("panel password = %q, want it kept", c.LoginPassword)
	}

	// A new secret in the same payload wins over the clear request.
	if _, err := st.UpdateAccount(a.ID, AccountInput{
		Name: "x", Provider: "sub2api", BaseURL: a.BaseURL, Enabled: true,
		ClearSecret: true, Secret: "sk-new",
	}); err != nil {
		t.Fatal(err)
	}
	c, _ = st.AccountCredentials(a.ID)
	if c.Secret != "sk-new" {
		t.Fatalf("secret = %q, want sk-new", c.Secret)
	}
}

func TestAccountValidation(t *testing.T) {
	st := newStore(t)
	base := AccountInput{Name: "x", Provider: "newapi", BaseURL: "https://a.com", Secret: "s"}
	cases := map[string]func(*AccountInput){
		"empty name":     func(in *AccountInput) { in.Name = "" },
		"bad provider":   func(in *AccountInput) { in.Provider = "nope" },
		"bad url":        func(in *AccountInput) { in.BaseURL = "ftp://a.com" },
		"no secret":      func(in *AccountInput) { in.Secret = "" },
		"short interval": func(in *AccountInput) { in.IntervalSec = 10 },
		"custom no rate": func(in *AccountInput) { in.FXMode = "custom" },
		"negative low":   func(in *AccountInput) { in.LowBalance = f(-1) },
		"pw no email":    func(in *AccountInput) { in.LoginPassword = "p" },
	}
	for name, mutate := range cases {
		in := base
		mutate(&in)
		if _, err := st.CreateAccount(in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestSnapshotHourlyRollup(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "acc")
	const hour = 1_700_000_400 // inside one hour bucket

	vals := []float64{10, 8, 12, 6}
	for i, v := range vals {
		_, err := st.InsertSnapshot(Snapshot{
			AccountID: a.ID, At: int64(hour + i*60), OK: true, Kind: "wallet",
			RemainingUSD: f(v), RemainingCNY: f(v * 7),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// A failed fetch must not touch the rollup.
	if _, err := st.InsertSnapshot(Snapshot{AccountID: a.ID, At: hour + 500, OK: false, Error: "boom"}); err != nil {
		t.Fatal(err)
	}

	var samples int
	var minV, maxV, avgV, lastV float64
	err := st.DB().QueryRow(`SELECT samples, min_usd, max_usd, avg_usd, last_usd
		FROM snapshots_hourly WHERE account_id = ?`, a.ID).
		Scan(&samples, &minV, &maxV, &avgV, &lastV)
	if err != nil {
		t.Fatal(err)
	}
	// The rollup only holds valid balance samples.
	if samples != 4 {
		t.Fatalf("samples=%d, want 4", samples)
	}
	if minV != 6 || maxV != 12 || lastV != 6 {
		t.Fatalf("min=%v max=%v last=%v", minV, maxV, lastV)
	}
	if avgV < 8.99 || avgV > 9.01 {
		t.Fatalf("avg = %v, want 9", avgV)
	}
}

func TestSpendWindowIgnoresTopUps(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "spend")
	now := Now()
	hour := now - now%3600

	// 10 -> 8 -> 20 (top-up) -> 18 across four hours.
	seq := []float64{10, 8, 20, 18}
	for i, v := range seq {
		if _, err := st.InsertSnapshot(Snapshot{
			AccountID: a.ID, At: hour - int64(3-i)*3600, OK: true, Kind: "wallet", RemainingUSD: f(v),
		}); err != nil {
			t.Fatal(err)
		}
	}
	perHour, err := st.SpendWindow(a.ID, 24)
	if err != nil {
		t.Fatal(err)
	}
	if perHour == nil {
		t.Fatal("expected a spend rate")
	}
	// Only the two drops count: 2 + 2 = 4 over 3 hours.
	if *perHour < 1.33 || *perHour > 1.34 {
		t.Fatalf("spend per hour = %v, want about 1.333", *perHour)
	}
}

func TestAlertLifecycle(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "al")

	// First firing sends, and nothing is recorded as delivered yet.
	d, err := st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low"}, 3600, true)
	if err != nil || !d.Send || d.Alert.State != AlertFiring {
		t.Fatalf("first firing: send=%v state=%q err=%v", d.Send, d.Alert.State, err)
	}
	if d.Alert.LastSentAt != nil {
		t.Fatal("delivery must not be recorded before the message is sent")
	}
	// The first firing used to return an empty Alert (the SELECT found no
	// row), so the notification title fell back to a generic label.
	if d.Alert.Rule != RuleLowBalance || d.Alert.AccountID != a.ID {
		t.Fatalf("first firing must carry rule and account: %+v", d.Alert)
	}

	// While the claim is held, a second evaluation must not send again.
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low"}, 3600, true)
	if d.Send {
		t.Fatal("a claimed notification must not be sent twice")
	}

	// A failed delivery releases the claim, so the next evaluation retries it
	// instead of losing the reminder for a whole cooldown period.
	if err := st.ReleaseClaim(a.ID, RuleLowBalance); err != nil {
		t.Fatal(err)
	}
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low"}, 3600, true)
	if !d.Send {
		t.Fatal("a released claim must be retried")
	}

	// After a confirmed delivery the cooldown suppresses the repeat.
	if err := st.ConfirmSent(a.ID, RuleLowBalance); err != nil {
		t.Fatal(err)
	}
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low"}, 3600, true)
	if d.Send {
		t.Fatal("cooldown must suppress the repeat")
	}
	if d.Alert.LastSentAt == nil {
		t.Fatal("confirmed delivery must be recorded")
	}

	// Recovery sends when enabled and not when disabled.
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Message: "ok"}, 3600, true)
	if !d.Send || !d.Resolved || d.Alert.State != AlertResolved || d.Alert.ResolvedAt == nil {
		t.Fatalf("recovery: %+v", d)
	}
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low again"}, 3600, true)
	if !d.Send {
		t.Fatal("a new firing after recovery must send")
	}

	// A recovery seen while that firing is still being delivered waits, so the
	// two messages cannot race and the recovery is not lost.
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Message: "ok"}, 3600, true)
	if d.Resolved || d.Send || d.Alert.State != AlertFiring {
		t.Fatalf("recovery must wait for the claim: %+v", d)
	}
	if err := st.ReleaseClaim(a.ID, RuleLowBalance); err != nil {
		t.Fatal(err)
	}
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Message: "ok"}, 3600, false)
	if d.Send || !d.Resolved {
		t.Fatal("recovery notification must be optional")
	}
	// A rule that never fired stays silent.
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleBurnRate}, 3600, true)
	if d.Send {
		t.Fatal("a rule that never fired must not notify")
	}
}

func TestAlertAlwaysRecovers(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "rec")
	fire := AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low"}

	// Fire and confirm, so the alert is in cooldown.
	if d, err := st.EvaluateAlert(fire, 3600, true); err != nil || !d.Send {
		t.Fatalf("fire: %v %v", d.Send, err)
	}
	if err := st.ConfirmSent(a.ID, RuleLowBalance); err != nil {
		t.Fatal(err)
	}

	// A verdict of "not firing" must clear the alert even inside the cooldown,
	// and the recovery notification ignores the cooldown.
	d, err := st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Message: "ok"}, 3600, true)
	if err != nil || !d.Resolved || d.Alert.State != AlertResolved {
		t.Fatalf("recovery was not applied: %+v err=%v", d, err)
	}

	// With recovery notifications off the state still changes, it is only the
	// message that is skipped.
	if d, _ := st.EvaluateAlert(fire, 3600, true); !d.Send {
		t.Fatal("must fire again after recovery")
	}
	if err := st.ConfirmSent(a.ID, RuleLowBalance); err != nil {
		t.Fatal(err)
	}
	d, _ = st.EvaluateAlert(AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Message: "ok"}, 3600, false)
	if !d.Resolved || d.Alert.State != AlertResolved || d.Send {
		t.Fatalf("silent recovery: %+v", d)
	}
}

func TestConcurrentEvaluateSendsOnce(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "race")
	in := AlertInput{AccountID: a.ID, Rule: RuleLowBalance, Firing: true, Message: "low"}

	// Both evaluations start before either has committed.
	type res struct {
		d   AlertDecision
		err error
	}
	out := make(chan res, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			d, err := st.EvaluateAlert(in, 3600, true)
			out <- res{d, err}
		}()
	}
	close(start)
	sends := 0
	for i := 0; i < 2; i++ {
		r := <-out
		if r.err != nil {
			t.Fatalf("evaluate: %v", r.err)
		}
		if r.d.Send {
			sends++
		}
	}
	if sends != 1 {
		t.Fatalf("expected exactly one send, got %d", sends)
	}
}

func TestSettingsValidation(t *testing.T) {
	st := newStore(t)
	s, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.DisplayCurrency != "CNY" || s.DefaultInterval != 600 {
		t.Fatalf("defaults = %+v", s)
	}
	s.DefaultFX = 7.15
	s.SiteTitle = "我的额度"
	if err := st.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	again, _ := st.LoadSettings()
	if again.DefaultFX != 7.15 || again.SiteTitle != "我的额度" {
		t.Fatalf("not persisted: %+v", again)
	}

	bad := s
	bad.DefaultFX = 0
	if err := st.SaveSettings(bad); err == nil {
		t.Fatal("zero rate accepted")
	}
	bad = s
	bad.DisplayCurrency = "EUR"
	if err := st.SaveSettings(bad); err == nil {
		t.Fatal("unknown currency accepted")
	}
	bad = s
	bad.RetentionHourlyDays = 1
	bad.RetentionDays = 90
	if err := st.SaveSettings(bad); err == nil {
		t.Fatal("hourly retention below raw retention accepted")
	}
}

func TestChannelSecretsHidden(t *testing.T) {
	st := newStore(t)
	ch, err := st.CreateChannel(ChannelInput{
		Name: "hook", Kind: ChannelWebhook, Enabled: true,
		Endpoint: "https://hooks.example.com/abc", Secret: "sign-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ch.SecretHint == "" || !ch.HasSecret {
		t.Fatalf("channel = %+v", ch)
	}
	sec, err := st.ChannelSecrets(ch.ID)
	if err != nil || sec.Endpoint != "https://hooks.example.com/abc" || sec.Secret != "sign-key" {
		t.Fatalf("secrets = %+v err=%v", sec, err)
	}
	// Switching kind without a new endpoint is refused.
	if _, err := st.UpdateChannel(ch.ID, ChannelInput{Name: "hook", Kind: ChannelFeishu, Enabled: true}); err == nil {
		t.Fatal("kind change without endpoint accepted")
	}
	if _, err := st.UpdateChannel(ch.ID, ChannelInput{
		Name: "hook", Kind: ChannelFeishu, Enabled: true,
		Endpoint: "https://open.feishu.cn/open-apis/bot/v2/hook/x",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWxPusherChannelNeedsNoEndpoint(t *testing.T) {
	st := newStore(t)
	// SPT mode: only a personal token is needed.
	ch, err := st.CreateChannel(ChannelInput{
		Name: "wx", Kind: ChannelWxPusher, Enabled: true,
		Secret: "SPT_personal", MinSeverity: SeverityInfo,
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := st.ChannelSecrets(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sec.Secret != "SPT_personal" || sec.Endpoint != "" {
		t.Fatalf("secrets = %+v", sec)
	}
	// A channel that carries only a token must still show a masked hint.
	if ch.SecretHint == "" || !strings.Contains(ch.SecretHint, "…") {
		t.Fatalf("token-only channel has no mask: %q", ch.SecretHint)
	}
	// A custom endpoint, used for a mirror or a test server, is accepted.
	if _, err := st.CreateChannel(ChannelInput{
		Name: "wx2", Kind: ChannelWxPusher, Enabled: true,
		Endpoint: "https://mirror.example.com", Secret: "SPT_personal",
	}); err != nil {
		t.Fatal(err)
	}
	// A bad endpoint is still refused.
	if _, err := st.CreateChannel(ChannelInput{
		Name: "wx3", Kind: ChannelWxPusher, Enabled: true, Endpoint: "ftp://x",
		Secret: "SPT_personal",
	}); err == nil {
		t.Fatal("an invalid endpoint was accepted")
	}
}

func TestSessionLifecycle(t *testing.T) {
	st := newStore(t)
	u, err := st.CreateFirstUser("admin", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := st.UserCount(); n != 1 {
		t.Fatalf("users = %d", n)
	}
	if _, err := st.CreateFirstUser("intruder", "hash2"); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("second first user = %v, want ErrAlreadyInitialized", err)
	}
	if n, _ := st.UserCount(); n != 1 {
		t.Fatalf("second first user was stored: users = %d", n)
	}
	if err := st.CreateSession("th", "csrf", u.ID, Now()+60, "1.2.3.4", "ua"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByHash("th"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByHash("other"); err == nil {
		t.Fatal("unknown session accepted")
	}
	// An expired session is refused.
	if err := st.CreateSession("old", "csrf", u.ID, Now()-1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByHash("old"); err == nil {
		t.Fatal("expired session accepted")
	}
	if err := st.DeleteSessionsForUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SessionByHash("th"); err == nil {
		t.Fatal("session survived deletion")
	}
}

func TestDeleteAccountCascades(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "gone")
	if _, err := st.InsertSnapshot(Snapshot{AccountID: a.ID, At: Now(), OK: true, Kind: "wallet", RemainingUSD: f(1)}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM snapshots WHERE account_id = ?`, a.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("snapshots left after delete: %d", n)
	}
	if err := st.DeleteAccount(a.ID); err == nil {
		t.Fatal("deleting twice should report not found")
	}
}

func TestListAccountsWithoutSnapshot(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "fresh")

	// A brand new account has no snapshot. Listing must still work, otherwise
	// the dashboard breaks until the first fetch lands.
	views, err := st.ListAccounts()
	if err != nil {
		t.Fatalf("listing an account without snapshots failed: %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("got %d accounts, want 1", len(views))
	}
	v := views[0]
	if v.ID != a.ID || v.SnapshotAt != nil || v.SnapshotOK || v.RemainingUSD != nil || v.Kind != "" {
		t.Fatalf("unexpected view for a fresh account: %+v", v)
	}
	if !v.Enabled || !v.HasSecret {
		t.Fatalf("account fields lost: %+v", v)
	}

	// After a successful fetch the snapshot shows up.
	if _, err := st.InsertSnapshot(Snapshot{
		AccountID: a.ID, At: Now(), OK: true, Kind: "wallet", RemainingUSD: f(3), RemainingCNY: f(21),
	}); err != nil {
		t.Fatal(err)
	}
	views, err = st.ListAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if !views[0].SnapshotOK || views[0].RemainingUSD == nil || *views[0].RemainingUSD != 3 {
		t.Fatalf("snapshot not reflected: %+v", views[0])
	}

	// A failed fetch is reported with its error and never as a balance.
	if _, err := st.InsertSnapshot(Snapshot{
		AccountID: a.ID, At: Now() + 1, OK: false, Error: "boom",
	}); err != nil {
		t.Fatal(err)
	}
	views, _ = st.ListAccounts()
	if views[0].SnapshotOK || views[0].RemainingUSD != nil || views[0].SnapshotError != "boom" {
		t.Fatalf("failed fetch misreported: %+v", views[0])
	}
}

func TestMigrationFromOldRollupSchema(t *testing.T) {
	key, _ := secretbox.GenerateKey()
	box, _ := secretbox.New(key)
	path := filepath.Join(t.TempDir(), "old.db")

	// Build a database that looks like the first release: migration 1 with
	// the ok_samples column still present.
	st, err := Open(path, box)
	if err != nil {
		t.Fatal(err)
	}
	a := mustAccount(t, st, "old")
	if _, err := st.InsertSnapshot(Snapshot{
		AccountID: a.ID, At: Now(), OK: true, Kind: "wallet", RemainingUSD: f(5),
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DROP TABLE snapshots_hourly`,
		`CREATE TABLE snapshots_hourly (
			account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			hour       INTEGER NOT NULL,
			samples    INTEGER NOT NULL,
			ok_samples INTEGER NOT NULL,
			min_usd    REAL,
			max_usd    REAL,
			avg_usd    REAL,
			last_usd   REAL,
			last_cny   REAL,
			PRIMARY KEY (account_id, hour)
		)`,
		`INSERT INTO snapshots_hourly (account_id, hour, samples, ok_samples, min_usd, max_usd, avg_usd, last_usd, last_cny)
			VALUES (1, 1000, 2, 2, 4, 6, 5, 5, 35)`,
		// The alerts table of the first release had no claimed_at column.
		`DROP TABLE alerts`,
		`CREATE TABLE alerts (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id   INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			rule         TEXT NOT NULL,
			state        TEXT NOT NULL,
			message      TEXT NOT NULL DEFAULT '',
			started_at   INTEGER NOT NULL,
			last_sent_at INTEGER,
			resolved_at  INTEGER,
			UNIQUE (account_id, rule)
		)`,
		`CREATE INDEX idx_alerts_state ON alerts(state)`,
		`PRAGMA user_version = 1`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	// Opening again must migrate and accept new snapshots.
	st2, err := Open(path, box)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	var samples int
	var lastUSD float64
	if err := st2.DB().QueryRow(`SELECT samples, last_usd FROM snapshots_hourly WHERE hour = 1000`).
		Scan(&samples, &lastUSD); err != nil {
		t.Fatal(err)
	}
	if samples != 2 || lastUSD != 5 {
		t.Fatalf("old rollup rows lost: samples=%d last=%v", samples, lastUSD)
	}
	if _, err := st2.InsertSnapshot(Snapshot{
		AccountID: 1, At: Now(), OK: true, Kind: "wallet", RemainingUSD: f(7),
	}); err != nil {
		t.Fatalf("insert after migration failed: %v", err)
	}
}
