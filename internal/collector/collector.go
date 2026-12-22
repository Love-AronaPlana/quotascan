// Package collector fetches account balances on a schedule, converts them to
// CNY, evaluates alert rules and dispatches notifications.
package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Love-AronaPlana/quotascan/internal/events"
	"github.com/Love-AronaPlana/quotascan/internal/netguard"
	"github.com/Love-AronaPlana/quotascan/internal/notify"
	"github.com/Love-AronaPlana/quotascan/internal/provider"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// ErrBusy means a fetch for the account is already running.
var ErrBusy = errors.New("账号正在抓取中，请稍后再试")

// ErrDisabled means the account is paused and is not fetched.
var ErrDisabled = errors.New("账号已停用，不会抓取；请先启用")

// maxFetchWorkers bounds how many fetches run at once. The loop ticks every
// twenty seconds and would otherwise start one goroutine per due account,
// which piles up when an upstream site is slow.
const maxFetchWorkers = 8

// maxRawBytes caps the stored upstream payload. Nothing reads the column
// back, so only a short excerpt is kept for troubleshooting.
const maxRawBytes = 2048

// Collector runs the polling loop.
type Collector struct {
	st           *store.Store
	hub          *events.Hub
	sender       *notify.Sender
	log          *slog.Logger
	userAgent    string
	publicURL    string
	transport    *http.Transport
	allowPrivate bool

	mu      sync.Mutex
	running map[int64]bool
	wake    chan struct{}
	slots   chan struct{}
	// confirm counts how many evaluations in a row disagree with the stored
	// state of one rule, keyed by account and rule. It lives in memory on
	// purpose: after a restart one extra evaluation is needed, which costs a
	// single poll and nothing else.
	confirmMu sync.Mutex
	confirm   map[string]int
	// sessions keeps the short-lived panel sessions of the adapters, one
	// entry per account, so a panel login is not repeated on every poll.
	sessions sync.Map // account id -> *sync.Map
}

// New builds a Collector.
func New(st *store.Store, hub *events.Hub, log *slog.Logger, userAgent, publicURL string,
	allowPrivate bool) *Collector {
	return &Collector{
		st:           st,
		hub:          hub,
		sender:       notify.New(10*time.Second, allowPrivate),
		log:          log,
		userAgent:    userAgent,
		publicURL:    publicURL,
		transport:    netguard.NewTransport(allowPrivate),
		allowPrivate: allowPrivate,
		running:      make(map[int64]bool),
		confirm:      make(map[string]int),
		wake:         make(chan struct{}, 1),
		slots:        make(chan struct{}, maxFetchWorkers),
	}
}

// Run polls until ctx is cancelled.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	c.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.tick(ctx)
		case <-c.wake:
			c.tick(ctx)
		}
	}
}

// Wake asks the loop to look for due accounts right away. It never blocks.
func (c *Collector) Wake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Collector) tick(ctx context.Context) {
	accounts, err := c.st.DueAccounts(time.Now().Unix())
	if err != nil {
		c.log.Error("list due accounts", "err", err)
		return
	}
	for _, a := range accounts {
		if ctx.Err() != nil {
			return
		}
		if !c.claim(a.ID) {
			continue
		}
		// Take a free worker slot without waiting. Blocking here would stall
		// the whole loop while one slow upstream holds every slot, and the
		// account would stay due for the next tick anyway.
		select {
		case c.slots <- struct{}{}:
		default:
			c.release(a.ID)
			continue
		}
		go func(a store.Account) {
			defer c.release(a.ID)
			defer func() { <-c.slots }()
			c.fetchOne(ctx, a)
		}(a)
	}
}

func (c *Collector) claim(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[id] {
		return false
	}
	c.running[id] = true
	return true
}

func (c *Collector) release(id int64) {
	c.mu.Lock()
	delete(c.running, id)
	c.mu.Unlock()
}

// FetchNow fetches one account immediately and returns the fresh view. It is
// used by the "refresh" button and the connection test.
func (c *Collector) FetchNow(ctx context.Context, id int64) (*store.AccountView, error) {
	a, err := c.st.GetAccount(id)
	if err != nil {
		return nil, err
	}
	if !a.Enabled {
		// A disabled account is never fetched, not even by hand: the
		// operator asked for it to be left alone.
		return nil, ErrDisabled
	}
	if c.claim(id) {
		defer c.release(id)
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		c.fetchOne(ctx, *a)
	} else if !c.waitRelease(ctx, id, 3*time.Second) {
		// A scheduled run is still in flight. Report that instead of
		// blocking the request for the whole fetch, which would hang the
		// button and, with it, every other request on the same connection.
		return nil, ErrBusy
	}
	return c.viewOf(id)
}

// waitRelease blocks until another run for the account finishes.
func (c *Collector) waitRelease(ctx context.Context, id int64, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		c.mu.Lock()
		busy := c.running[id]
		c.mu.Unlock()
		if !busy {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// viewOf returns one account together with its latest snapshot.
func (c *Collector) viewOf(id int64) (*store.AccountView, error) {
	return c.ViewOf(id)
}

// ViewOf returns one account together with its latest snapshot.
func (c *Collector) ViewOf(id int64) (*store.AccountView, error) {
	views, err := c.st.ListAccounts()
	if err != nil {
		return nil, err
	}
	for i := range views {
		if views[i].ID == id {
			return &views[i], nil
		}
	}
	return nil, store.ErrNotFound
}

// fetchOne performs one fetch, stores the snapshot and evaluates the rules.
func (c *Collector) fetchOne(ctx context.Context, a store.Account) {
	settings, err := c.st.LoadSettings()
	if err != nil {
		c.log.Error("load settings", "err", err)
		return
	}
	interval := a.IntervalSec
	if interval <= 0 {
		interval = settings.DefaultInterval
	}
	now := time.Now().Unix()
	next := now + int64(interval) + int64(rand.Intn(30))

	bal, fetchErr := c.fetch(ctx, a, settings)
	// The account may have been deleted or disabled while the fetch was in
	// flight. Writing a snapshot for a deleted account would fail on the
	// foreign key, and evaluating a disabled one could raise an alert that
	// nothing would ever clear, so stop quietly in both cases.
	current, err := c.st.GetAccount(a.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			c.log.Debug("account removed during fetch", "account", a.Name)
			return
		}
		c.log.Error("reload account", "account", a.ID, "err", err)
		return
	}
	if !current.Enabled {
		c.log.Debug("account disabled during fetch", "account", a.Name)
		return
	}
	// A shutdown is not a site failure. Recording it would raise a false
	// "fetch failed" alert on every restart.
	if ctx.Err() != nil && fetchErr != nil {
		c.log.Debug("fetch interrupted by shutdown", "account", a.Name)
		return
	}
	if fetchErr != nil {
		authFail := provider.IsAuth(fetchErr)
		msg := fetchErr.Error()
		// An auth failure will not fix itself, so back off for a long time
		// and wait for a human to replace the credential.
		if authFail {
			next = now + 6*3600
		} else {
			streak := a.FailStreak + 1
			backoff := int64(interval) * int64(1<<minInt(streak, 4))
			if backoff > 3600 {
				backoff = 3600
			}
			next = now + backoff
		}
		if err := c.st.RecordFetchFailure(a.ID, now, msg, next); err != nil {
			c.log.Error("record failure", "account", a.ID, "err", err)
		}
		if _, err := c.st.InsertSnapshot(store.Snapshot{
			AccountID: a.ID, At: now, OK: false, Error: msg,
		}); err != nil {
			c.log.Error("insert failed snapshot", "account", a.ID, "err", err)
		}
		c.log.Warn("fetch failed", "account", a.Name, "auth", authFail, "err", msg)
		c.evaluate(ctx, a, settings, nil, fetchErr)
		c.hub.Publish("account_updated", map[string]any{"account_id": a.ID, "ok": false})
		return
	}

	rate := c.cnyRate(a, settings, bal)
	sn := store.Snapshot{
		AccountID: a.ID, At: now, OK: true, Kind: bal.Kind,
		RemainingUSD: bal.Remaining, UsedUSD: bal.Used, CNYRate: &rate,
		Raw: clipRaw(bal.Raw),
	}
	if bal.Remaining != nil && bal.Unit == "USD" {
		cny := *bal.Remaining * rate
		sn.RemainingCNY = &cny
	}
	if _, err := c.st.InsertSnapshot(sn); err != nil {
		c.log.Error("insert snapshot", "account", a.ID, "err", err)
	}
	if err := c.st.RecordFetchSuccess(a.ID, now, next); err != nil {
		c.log.Error("record success", "account", a.ID, "err", err)
	}
	c.log.Info("fetched", "account", a.Name, "kind", bal.Kind,
		"remaining", deref(bal.Remaining), "cny_rate", rate)
	c.evaluate(ctx, a, settings, bal, nil)
	c.hub.Publish("account_updated", map[string]any{"account_id": a.ID, "ok": true})
}

func (c *Collector) fetch(ctx context.Context, a store.Account, settings store.Settings) (*provider.Balance, error) {
	f, err := provider.Get(a.Provider)
	if err != nil {
		return nil, err
	}
	if err := netguard.CheckURL(a.BaseURL, c.allowPrivate); err != nil {
		return nil, err
	}
	cred, err := c.st.AccountCredentials(a.ID)
	if err != nil {
		return nil, fmt.Errorf("读取凭据失败：%w", err)
	}
	if cred.Secret == "" && cred.LoginPassword == "" {
		return nil, errors.New("账号没有配置凭据")
	}
	timeout := time.Duration(settings.HTTPTimeout) * time.Second
	hc := netguard.NewClient(c.transport, timeout)
	reqCtx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	return f.Fetch(reqCtx, hc, provider.Target{
		BaseURL:       a.BaseURL,
		Secret:        cred.Secret,
		LoginEmail:    cred.LoginEmail,
		LoginPassword: cred.LoginPassword,
		AuthMode:      a.AuthMode,
		UserAgent:     c.userAgent,
		SessionCache:  c.sessionCache(a.ID),
	})
}

// sessionCache returns the per-account adapter session store.
func (c *Collector) sessionCache(id int64) *sync.Map {
	v, _ := c.sessions.LoadOrStore(id, &sync.Map{})
	return v.(*sync.Map)
}

// ForgetAccount drops the cached upstream session of one account. It is
// called when the account is edited or deleted, so a token issued for an old
// site or an old panel login is never reused.
func (c *Collector) ForgetAccount(id int64) {
	c.sessions.Delete(id)
}

// cnyRate resolves which USD to CNY rate applies to one account.
func (c *Collector) cnyRate(a store.Account, settings store.Settings, bal *provider.Balance) float64 {
	switch a.FXMode {
	case store.FXCustom:
		if a.FXRate != nil && *a.FXRate > 0 {
			return *a.FXRate
		}
	case store.FXDefault:
		return settings.DefaultFX
	default: // site
		if bal != nil && bal.SiteFX != nil && *bal.SiteFX > 0 {
			return *bal.SiteFX
		}
	}
	return settings.DefaultFX
}

// evaluate applies the alert rules after one fetch.
func (c *Collector) evaluate(ctx context.Context, a store.Account, settings store.Settings,
	bal *provider.Balance, fetchErr error) {
	var inputs []store.AlertInput

	if fetchErr != nil {
		if provider.IsAuth(fetchErr) {
			inputs = append(inputs, store.AlertInput{
				AccountID: a.ID, Rule: store.RuleAuthFail, Firing: true,
				Message: "凭据被上游拒绝，请更换凭据",
			})
			// Leave fetch_fail untouched: the fetch is failing too, and
			// resolving it here would send a false "抓取已恢复" message.
		} else {
			streak := a.FailStreak + 1
			firing := streak >= settings.FailStreak
			msg := ""
			if firing {
				msg = fmt.Sprintf("连续 %d 次抓取失败：%s", streak, safeError(fetchErr))
			}
			inputs = append(inputs, store.AlertInput{
				AccountID: a.ID, Rule: store.RuleFetchFail, Firing: firing, Message: msg,
			})
		}
	} else {
		inputs = append(inputs,
			store.AlertInput{AccountID: a.ID, Rule: store.RuleAuthFail},
			store.AlertInput{AccountID: a.ID, Rule: store.RuleFetchFail},
		)
	}

	// Every rule gets an explicit verdict on every evaluation. A branch that
	// produces no input would leave a firing alert that never recovers.
	states, err := c.st.AlertStates(a.ID)
	if err != nil {
		// The stored state is what a change is confirmed against, so without
		// it every noisy sample could flip the state. Skip the threshold
		// rules for this round and let them keep their last state.
		c.log.Error("read alert states", "account", a.ID, "err", err)
	}
	band := float64(settings.RecoverBandPct) / 100
	confirm := settings.RecoverConfirm
	if confirm < 1 {
		confirm = 1
	}
	// A threshold rule fires below its threshold and only clears once the
	// metric is above the threshold plus the recovery band. A value inside
	// the band keeps whatever state it has, which is what stops the constant
	// fire/recover churn when the metric hovers on the line.
	judge := func(rule string, threshold, value float64) (firing bool, recoverLine float64) {
		recoverLine = threshold * (1 + band)
		current := states[rule] == store.AlertFiring
		want := current
		if current {
			want = !(value >= recoverLine)
		} else {
			want = value < threshold
		}
		return c.settle(a.ID, rule, current, want, confirm), recoverLine
	}

	var lowBalance store.AlertInput
	lowBalance.AccountID, lowBalance.Rule = a.ID, store.RuleLowBalance
	burnInputs := make([]store.AlertInput, 0, len(settings.BurnAlertHours))
	for _, hours := range settings.BurnAlertHours {
		burnInputs = append(burnInputs, store.AlertInput{AccountID: a.ID, Rule: store.BurnRuleName(hours)})
	}
	// A threshold removed from settings has no evaluator any more; resolve its
	// old alert so it cannot stay firing forever.
	activeBurn := make([]string, 0, len(burnInputs))
	for _, in := range burnInputs {
		activeBurn = append(activeBurn, in.Rule)
	}
	if err := c.st.ResolveStaleBurnAlerts(a.ID, activeBurn); err != nil {
		c.log.Error("resolve stale burn alerts", "account", a.ID, "err", err)
	}

	// Threshold rules are only judged from a balance fetched just now.
	// When the fetch failed, or the payload carries no USD balance we can
	// compare, their alerts keep their last state: missing data is not a
	// recovery, and resolving them would push a false "已恢复" message while
	// the site is unreachable or unreadable.
	freshBalance := fetchErr == nil && bal != nil && bal.Remaining != nil && bal.Unit == "USD" &&
		(bal.Kind == provider.KindWallet || bal.Kind == provider.KindSubscription)

	if freshBalance {
		remaining := *bal.Remaining
		threshold := settings.LowBalance
		if a.LowBalance != nil {
			threshold = *a.LowBalance
		}
		rate := c.cnyRate(a, settings, bal)
		firing, recoverLine := judge(store.RuleLowBalance, threshold, remaining)
		lowBalance.Firing = firing
		switch {
		case firing && remaining < threshold:
			lowBalance.Message = fmt.Sprintf("余额 $%.2f（约 ¥%.2f）低于阈值 $%.2f",
				remaining, remaining*rate, threshold)
		case firing:
			lowBalance.Message = fmt.Sprintf("余额 $%.2f 已高于阈值 $%.2f，但未到恢复线 $%.2f，继续保持告警",
				remaining, threshold, recoverLine)
		default:
			lowBalance.Message = fmt.Sprintf("余额已恢复为 $%.2f", remaining)
		}
		inputs = append(inputs, lowBalance)

		// One alert per configured threshold, all driven by the same 24-hour
		// burn rate. Every threshold gets a verdict on every evaluation, so a
		// recovered one is cleared even while another stays firing.
		perHour, spendErr := c.st.SpendWindow(a.ID, 24)
		switch {
		case spendErr != nil:
			c.log.Error("read spend window", "account", a.ID, "err", spendErr)
		case perHour == nil:
			// Fewer than two hourly points: not enough history to judge,
			// so keep the current state of the burn alerts instead of
			// clearing them for lack of data.
			c.log.Debug("keep burn alerts without spend history", "account", a.ID)
		default:
			for i, limit := range settings.BurnAlertHours {
				if *perHour > 0 {
					hoursLeft := remaining / *perHour
					burnInputs[i].Firing, recoverLine = judge(burnInputs[i].Rule, limit, hoursLeft)
					switch {
					case burnInputs[i].Firing && hoursLeft < limit:
						burnInputs[i].Message = fmt.Sprintf(
							"按近 24 小时消耗速度（$%.4f/小时），余额约 %s后用完，低于 %s 小时阈值",
							*perHour, humanHours(hoursLeft), trimHours(limit))
					case burnInputs[i].Firing:
						burnInputs[i].Message = fmt.Sprintf(
							"预计可用 %s，已高于 %s 小时阈值但未到恢复线 %s 小时，继续保持告警",
							humanHours(hoursLeft), trimHours(limit), trimHours(recoverLine))
					default:
						burnInputs[i].Message = fmt.Sprintf("预计可用 %s，未低于 %s 小时阈值",
							humanHours(hoursLeft), trimHours(limit))
					}
				} else {
					// Zero spend over the window means the balance is not
					// draining, which is a genuine recovery.
					burnInputs[i].Firing, _ = judge(burnInputs[i].Rule, limit, math.Inf(1))
					if burnInputs[i].Firing {
						burnInputs[i].Message = fmt.Sprintf(
							"近 24 小时没有消耗，已高于 %s 小时阈值但未到恢复确认", trimHours(limit))
					} else {
						burnInputs[i].Message = fmt.Sprintf("近 24 小时没有消耗，未低于 %s 小时阈值", trimHours(limit))
					}
				}
				inputs = append(inputs, burnInputs[i])
			}
		}
	} else {
		c.log.Debug("keep threshold alerts without a fresh balance", "account", a.ID)
	}

	for _, in := range inputs {
		decision, err := c.st.EvaluateAlert(in, int64(settings.AlertCooldown), settings.NotifyRecover)
		if err != nil {
			c.log.Error("evaluate alert", "account", a.ID, "rule", in.Rule, "err", err)
			continue
		}
		if !decision.Send {
			continue
		}
		severity := store.SeverityWarning
		switch in.Rule {
		case store.RuleAuthFail, store.RuleLowBalance:
			severity = store.SeverityCritical
		}
		if decision.Resolved {
			severity = store.SeverityInfo
		}
		if c.dispatch(ctx, a, decision.Alert, severity, bal) {
			// Only a delivered message marks the alert as sent. A failure
			// leaves it due, so the next fetch retries it.
			if err := c.st.ConfirmSent(a.ID, in.Rule); err != nil {
				c.log.Error("confirm alert sent", "account", a.ID, "rule", in.Rule, "err", err)
			}
		} else if err := c.st.ReleaseClaim(a.ID, in.Rule); err != nil {
			// Nothing was delivered. Dropping the claim lets the next fetch
			// retry instead of waiting for it to age out.
			c.log.Error("release alert claim", "account", a.ID, "rule", in.Rule, "err", err)
		}
	}
}

// settle applies the confirmation window to one rule. A verdict that differs
// from the stored state is only accepted once it has been seen need times in
// a row, so one noisy sample neither raises nor clears an alert.
func (c *Collector) settle(accountID int64, rule string, current, want bool, need int) bool {
	key := strconv.FormatInt(accountID, 10) + "|" + rule
	c.confirmMu.Lock()
	if want == current {
		delete(c.confirm, key)
		c.confirmMu.Unlock()
		return current
	}
	n := c.confirm[key] + 1
	if n < need {
		c.confirm[key] = n
		c.confirmMu.Unlock()
		return current
	}
	delete(c.confirm, key)
	c.confirmMu.Unlock()
	return want
}

// dispatch sends one alert to every enabled channel that accepts it. It
// reports whether at least one channel accepted the message.
func (c *Collector) dispatch(ctx context.Context, a store.Account, al store.Alert, severity string, bal *provider.Balance) bool {
	channels, err := c.st.EnabledChannels()
	if err != nil {
		c.log.Error("list channels", "err", err)
		return false
	}
	if len(channels) == 0 {
		return false
	}
	ev := c.buildEvent(a, al, severity, bal)
	delivered := false
	for _, ch := range channels {
		if !store.SeverityAtLeast(severity, ch.MinSeverity) {
			continue
		}
		sec, err := c.st.ChannelSecrets(ch.ID)
		if err != nil {
			c.log.Error("read channel secret", "channel", ch.ID, "err", err)
			continue
		}
		sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = c.sender.Send(sendCtx, ch, *sec, ev)
		cancel()
		if err != nil {
			c.log.Warn("notify failed", "channel", ch.Name, "kind", ch.Kind, "err", err)
		} else {
			delivered = true
		}
		if err := c.st.RecordChannelResult(ch.ID, err); err != nil {
			c.log.Error("record channel result", "channel", ch.ID, "err", err)
		}
	}
	return delivered
}

// safeError keeps an upstream error short and free of response bodies, which
// may echo submitted credentials or account details.
func safeError(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, "："); i >= 0 && len(msg) > i+1 {
		// Adapter errors are "原因：详情". Keep the reason, drop the detail.
		msg = msg[:i]
	}
	if len([]rune(msg)) > 160 {
		msg = string([]rune(msg)[:160])
	}
	return msg
}

func (c *Collector) buildEvent(a store.Account, al store.Alert, severity string, bal *provider.Balance) notify.Event {
	// The title is what the phone shows first, so it names the account and
	// the problem: "<账号> · 余额不足". Without the account prefix every
	// notification for every site read the same.
	title := alertTitle(al.Rule, al.State == store.AlertResolved)
	if name := strings.TrimSpace(a.Name); name != "" {
		title = name + " · " + title
	}
	ev := notify.Event{
		Title:    title,
		Body:     al.Message,
		Severity: severity,
		Rule:     al.Rule,
		Account:  a.Name,
		Site:     provider.Host(a.BaseURL),
		At:       time.Now().Unix(),
		Link:     c.publicURL,
	}
	if bal != nil && bal.Remaining != nil {
		ev.Values = append(ev.Values, notify.KV{
			Label: "剩余额度", Value: fmt.Sprintf("$%.2f", *bal.Remaining),
		})
	}
	return ev
}

func humanHours(h float64) string {
	if h >= 48 {
		return fmt.Sprintf("%.1f 天", h/24)
	}
	return fmt.Sprintf("%.1f 小时", h)
}

func trimHours(h float64) string { return strconv.FormatFloat(h, 'f', -1, 64) }

func alertTitle(rule string, resolved bool) string {
	if hours, ok := store.BurnRuleHours(rule); ok {
		if resolved {
			return "预计可用时长已恢复"
		}
		return fmt.Sprintf("余额预计 %s 小时内用完", trimHours(hours))
	}
	if resolved {
		switch rule {
		case store.RuleLowBalance:
			return "余额已恢复"
		case store.RuleBurnRate:
			return "消耗速度已恢复正常"
		case store.RuleFetchFail:
			return "抓取已恢复"
		case store.RuleAuthFail:
			return "凭据已恢复有效"
		}
		return "告警已恢复"
	}
	switch rule {
	case store.RuleLowBalance:
		return "余额不足"
	case store.RuleBurnRate:
		return "余额即将耗尽"
	case store.RuleFetchFail:
		return "抓取失败"
	case store.RuleAuthFail:
		return "凭据失效"
	}
	return "告警"
}

// TestChannel sends a sample message to one channel.
func (c *Collector) TestChannel(ctx context.Context, id int64) error {
	ch, err := c.st.GetChannel(id)
	if err != nil {
		return err
	}
	sec, err := c.st.ChannelSecrets(id)
	if err != nil {
		return err
	}
	ev := notify.Event{
		Title:    "测试通知",
		Body:     "这是一条来自 QuotaScan 的测试消息，收到说明渠道配置正确。",
		Severity: store.SeverityInfo,
		Rule:     "test",
		At:       time.Now().Unix(),
		Link:     c.publicURL,
	}
	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = c.sender.Send(sendCtx, *ch, *sec, ev)
	if recErr := c.st.RecordChannelResult(id, err); recErr != nil {
		c.log.Error("record channel result", "channel", id, "err", recErr)
	}
	return err
}

// Prune removes old data according to the retention settings.
func (c *Collector) Prune() {
	settings, err := c.st.LoadSettings()
	if err != nil {
		c.log.Error("load settings for prune", "err", err)
		return
	}
	n, err := c.st.Prune(settings.RetentionDays, settings.RetentionHourlyDays)
	if err != nil {
		c.log.Error("prune", "err", err)
		return
	}
	if n > 0 {
		c.log.Info("pruned old snapshots", "rows", n)
	}
}

func deref(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// clipRaw keeps at most maxRawBytes of an upstream payload. Cutting on a rune
// boundary keeps the stored text valid UTF-8.
func clipRaw(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) <= maxRawBytes {
		return s
	}
	// Walk back to the start of a rune. Re-encoding the whole string in a
	// loop would be quadratic, and the payload comes from an upstream site
	// that may send a megabyte on purpose.
	cut := maxRawBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
