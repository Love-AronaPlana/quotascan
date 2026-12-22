package collector

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/Love-AronaPlana/quotascan/internal/events"
	"github.com/Love-AronaPlana/quotascan/internal/provider"
	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// TestRecoverNeedsBandAndConfirmation pins the two debounce rules: a metric
// that only just clears the threshold must not clear the alert, and any state
// change needs two agreeing polls.
func TestRecoverNeedsBandAndConfirmation(t *testing.T) {
	key, _ := secretbox.GenerateKey()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "collector.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	a, err := st.CreateAccount(store.AccountInput{
		Name: "mock", Provider: "newapi", BaseURL: "https://example.invalid",
		Secret: "sk-test", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 8 USD spent over two hours => 4 USD/hour.
	now := store.Now()
	for i, usd := range []float64{32, 28, 24} {
		remaining := usd
		if _, err := st.InsertSnapshot(store.Snapshot{
			AccountID: a.ID, At: now - int64(3-i)*3600, OK: true,
			Kind: provider.KindWallet, RemainingUSD: &remaining,
		}); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.LowBalance = 0
	settings.BurnAlertHours = []float64{6}
	settings.RecoverBandPct = 10 // recovery line = 6.6h
	settings.RecoverConfirm = 2
	if err := st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	c := New(st, events.NewHub(1), slog.New(slog.NewTextHandler(io.Discard, nil)), "", "", false)
	poll := func(usd float64) {
		t.Helper()
		remaining := usd
		bal := &provider.Balance{Kind: provider.KindWallet, Unit: "USD", Remaining: &remaining}
		c.evaluate(context.Background(), *a, settings, bal, nil)
	}
	firing := func() bool {
		t.Helper()
		alerts, err := st.ListAlerts(true)
		if err != nil {
			t.Fatal(err)
		}
		for _, al := range alerts {
			if al.Rule == store.BurnRuleName(6) {
				return true
			}
		}
		return false
	}

	// 20 USD = 5.0h, below the 6h threshold: first poll records the pending
	// verdict, the second one raises the alert.
	poll(20)
	if firing() {
		t.Fatal("alert fired on a single poll")
	}
	poll(20)
	if !firing() {
		t.Fatal("alert did not fire after two agreeing polls")
	}

	// 26 USD = 6.5h: above the threshold but inside the 10% band, so the
	// alert must stay firing no matter how many polls see it.
	for i := 0; i < 3; i++ {
		poll(26)
	}
	if !firing() {
		t.Fatal("alert cleared inside the recovery band")
	}

	// 27 USD = 6.75h: above the 6.6h recovery line, but one poll is not
	// enough, and a dip back inside the band resets the confirmation.
	poll(27)
	poll(26.4) // 6.6h exactly -> still inside
	poll(27)
	if !firing() {
		t.Fatal("alert cleared without a confirmed recovery")
	}
	poll(27)
	if firing() {
		t.Fatal("alert still firing after two agreeing polls above the recovery line")
	}

	// A dip below the threshold again needs the same two polls.
	poll(20)
	if firing() {
		t.Fatal("re-firing after recovery happened on a single poll")
	}
	poll(20)
	if !firing() {
		t.Fatal("re-firing did not happen after two agreeing polls")
	}
}

func TestEvaluateFiresEveryCrossedBurnThreshold(t *testing.T) {
	key, _ := secretbox.GenerateKey()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "collector.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	a, err := st.CreateAccount(store.AccountInput{
		Name: "mock", Provider: "newapi", BaseURL: "https://example.invalid",
		Secret: "sk-test", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 8 USD spent over the last two hours => 4 USD/hour. A 20 USD balance is
	// 5 hours, which is below both the 12h and 6h thresholds.
	now := store.Now()
	for i, usd := range []float64{32, 28, 24} {
		remaining := usd
		if _, err := st.InsertSnapshot(store.Snapshot{
			AccountID: a.ID, At: now - int64(3-i)*3600, OK: true,
			Kind: provider.KindWallet, RemainingUSD: &remaining,
		}); err != nil {
			t.Fatal(err)
		}
	}

	settings, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.LowBalance = 0
	settings.BurnAlertHours = []float64{12, 6}
	if err := st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	c := New(st, events.NewHub(1), slog.New(slog.NewTextHandler(io.Discard, nil)), "", "", false)
	remaining := 20.0
	bal := &provider.Balance{Kind: provider.KindWallet, Unit: "USD", Remaining: &remaining}
	// A state change needs RecoverConfirm agreeing evaluations (default 2),
	// so the first poll only records the pending verdict.
	c.evaluate(context.Background(), *a, settings, bal, nil)
	c.evaluate(context.Background(), *a, settings, bal, nil)

	assertFiring := func(want map[string]bool) {
		t.Helper()
		alerts, err := st.ListAlerts(true)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]bool, len(alerts))
		for _, al := range alerts {
			got[al.Rule] = true
		}
		for rule, firing := range want {
			if got[rule] != firing {
				t.Fatalf("rule %s firing = %v, want %v (all firing: %v)", rule, got[rule], firing, got)
			}
		}
	}

	assertFiring(map[string]bool{
		store.BurnRuleName(12): true,
		store.BurnRuleName(6):  true,
	})

	// Dropping the 6h threshold must resolve that alert while 12h stays.
	settings.BurnAlertHours = []float64{12}
	c.evaluate(context.Background(), *a, settings, bal, nil)
	assertFiring(map[string]bool{
		store.BurnRuleName(12): true,
		store.BurnRuleName(6):  false,
	})
}

// TestFetchFailureKeepsThresholdAlerts makes sure a failed fetch neither
// clears a firing balance alert nor sends a recovery, because a missing
// sample says nothing about the balance.
func TestFetchFailureKeepsThresholdAlerts(t *testing.T) {
	key, _ := secretbox.GenerateKey()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "collector.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	a, err := st.CreateAccount(store.AccountInput{
		Name: "mock", Provider: "newapi", BaseURL: "https://example.invalid",
		Secret: "sk-test", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := store.Now()
	for i, usd := range []float64{32, 28, 24} {
		remaining := usd
		if _, err := st.InsertSnapshot(store.Snapshot{
			AccountID: a.ID, At: now - int64(3-i)*3600, OK: true,
			Kind: provider.KindWallet, RemainingUSD: &remaining,
		}); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.LowBalance = 25
	settings.BurnAlertHours = []float64{6}
	settings.RecoverBandPct = 10
	settings.RecoverConfirm = 2
	if err := st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	c := New(st, events.NewHub(1), slog.New(slog.NewTextHandler(io.Discard, nil)), "", "", false)
	poll := func(usd float64) {
		t.Helper()
		remaining := usd
		bal := &provider.Balance{Kind: provider.KindWallet, Unit: "USD", Remaining: &remaining}
		c.evaluate(context.Background(), *a, settings, bal, nil)
	}
	firing := func() map[string]bool {
		t.Helper()
		alerts, err := st.ListAlerts(true)
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[string]bool, len(alerts))
		for _, al := range alerts {
			out[al.Rule] = al.State == store.AlertFiring
		}
		return out
	}

	// 20 USD with 4 USD/h: low balance (20 < 25) and about 5h left (< 6h).
	poll(20)
	poll(20)
	if got := firing(); !got[store.RuleLowBalance] || !got[store.BurnRuleName(6)] {
		t.Fatalf("threshold alerts did not fire: %v", got)
	}

	// A 502 from the site is not a recovery of the balance.
	for i := 0; i < 4; i++ {
		c.evaluate(context.Background(), *a, settings, nil,
			&provider.StatusError{Status: 502, Message: "bad gateway"})
	}
	if got := firing(); !got[store.RuleLowBalance] || !got[store.BurnRuleName(6)] {
		t.Fatalf("fetch failure cleared a threshold alert: %v", got)
	}

	// A successful fetch with no USD balance is also not a recovery.
	c.evaluate(context.Background(), *a, settings, &provider.Balance{Kind: provider.KindWallet}, nil)
	if got := firing(); !got[store.RuleLowBalance] || !got[store.BurnRuleName(6)] {
		t.Fatalf("unjudgeable balance cleared a threshold alert: %v", got)
	}

	// Once a fresh balance clears both lines, two agreeing polls recover them.
	poll(28)
	poll(28)
	if got := firing(); got[store.RuleLowBalance] || got[store.BurnRuleName(6)] {
		t.Fatalf("threshold alerts did not recover on a fresh balance: %v", got)
	}
}

// TestAuthFailureKeepsFetchFailAlert makes sure a credential rejection does
// not resolve the fetch_fail alert with a false "抓取已恢复".
func TestAuthFailureKeepsFetchFailAlert(t *testing.T) {
	key, _ := secretbox.GenerateKey()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "collector.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	a, err := st.CreateAccount(store.AccountInput{
		Name: "mock", Provider: "newapi", BaseURL: "https://example.invalid",
		Secret: "sk-test", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.FailStreak > 6 {
		t.Fatalf("default fail streak = %d, want <= 6", settings.FailStreak)
	}

	c := New(st, events.NewHub(1), slog.New(slog.NewTextHandler(io.Discard, nil)), "", "", false)
	failing := *a
	failing.FailStreak = 5
	c.evaluate(context.Background(), failing, settings, nil,
		&provider.StatusError{Status: 502, Message: "bad gateway"})

	firing := func(rule string) bool {
		t.Helper()
		alerts, err := st.ListAlerts(true)
		if err != nil {
			t.Fatal(err)
		}
		for _, al := range alerts {
			if al.Rule == rule {
				return true
			}
		}
		return false
	}
	if !firing(store.RuleFetchFail) {
		t.Fatal("fetch_fail did not fire after a 502")
	}

	c.evaluate(context.Background(), failing, settings, nil,
		&provider.AuthError{Status: 401, Message: "revoked"})
	if !firing(store.RuleAuthFail) {
		t.Fatal("auth_fail did not fire on a rejected credential")
	}
	if !firing(store.RuleFetchFail) {
		t.Fatal("auth failure resolved fetch_fail, sending a false recovery")
	}
}
