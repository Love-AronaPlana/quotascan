package store

import "testing"

// The recovery band and the confirmation count default to a working debounce
// out of the box, round-trip through the settings table, and reject values
// that would either disable the band or stall every alert.
func TestRecoverDebounceSettings(t *testing.T) {
	st := newStore(t)

	got, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.RecoverBandPct != 10 {
		t.Fatalf("default recover band = %d, want 10", got.RecoverBandPct)
	}
	if got.RecoverConfirm != 2 {
		t.Fatalf("default recover confirm = %d, want 2", got.RecoverConfirm)
	}

	got.RecoverBandPct = 25
	got.RecoverConfirm = 3
	if err := st.SaveSettings(got); err != nil {
		t.Fatal(err)
	}
	reloaded, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RecoverBandPct != 25 || reloaded.RecoverConfirm != 3 {
		t.Fatalf("saved recover settings = %d/%d, want 25/3",
			reloaded.RecoverBandPct, reloaded.RecoverConfirm)
	}

	// 0% is valid: it turns the dead band off but keeps the confirmation.
	if err := st.SaveSettings(Settings{
		SiteTitle: got.SiteTitle, DisplayCurrency: got.DisplayCurrency,
		DefaultInterval: got.DefaultInterval, DefaultFX: got.DefaultFX,
		LowBalance: got.LowBalance, BurnAlertHours: got.BurnAlertHours,
		FailStreak: got.FailStreak, AlertCooldown: got.AlertCooldown,
		NotifyRecover: got.NotifyRecover, RecoverBandPct: 0, RecoverConfirm: 1,
		RetentionDays: got.RetentionDays, RetentionHourlyDays: got.RetentionHourlyDays,
		HTTPTimeout: got.HTTPTimeout,
	}); err != nil {
		t.Fatalf("0%% band / 1 confirm rejected: %v", err)
	}

	for _, bad := range []Settings{
		func() Settings { s := reloaded; s.RecoverBandPct = 51; return s }(),
		func() Settings { s := reloaded; s.RecoverBandPct = -1; return s }(),
		func() Settings { s := reloaded; s.RecoverConfirm = 0; return s }(),
		func() Settings { s := reloaded; s.RecoverConfirm = 11; return s }(),
	} {
		if err := st.SaveSettings(bad); err == nil {
			t.Fatalf("band %d / confirm %d accepted, want rejection",
				bad.RecoverBandPct, bad.RecoverConfirm)
		}
	}
}
