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
