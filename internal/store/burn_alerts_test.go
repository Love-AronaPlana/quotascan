package store

import (
	"reflect"
	"testing"
)

func TestBurnAlertHoursDefaultsAndRoundTrip(t *testing.T) {
	st := newStore(t)

	got, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if want := []float64{72, 6}; !reflect.DeepEqual(got.BurnAlertHours, want) {
		t.Fatalf("default burn hours = %v, want %v", got.BurnAlertHours, want)
	}

	got.BurnAlertHours = []float64{6, 72, 24, 6}
	if err := st.SaveSettings(got); err != nil {
		t.Fatal(err)
	}
	reloaded, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if want := []float64{72, 24, 6}; !reflect.DeepEqual(reloaded.BurnAlertHours, want) {
		t.Fatalf("saved burn hours = %v, want %v", reloaded.BurnAlertHours, want)
	}

	// The legacy day key is written back as the smallest threshold, so an
	// older binary still alerts at the most urgent level (6h = 0.25d).
	var legacy string
	if err := st.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, KeyBurnDays).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if legacy != "0.25" {
		t.Fatalf("legacy burn_days = %q, want 0.25", legacy)
	}
}

func TestBurnAlertHoursFallbackFromLegacyDays(t *testing.T) {
	st := newStore(t)
	s, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	// Simulate a database written by a build that only knew burn_days.
	if _, err := st.db.Exec(`DELETE FROM settings WHERE key = ?`, KeyBurnAlertHours); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE settings SET value = '5' WHERE key = ?`, KeyBurnDays); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if want := []float64{120}; !reflect.DeepEqual(got.BurnAlertHours, want) {
		t.Fatalf("legacy fallback = %v, want %v", got.BurnAlertHours, want)
	}
}

func TestBurnAlertHoursValidation(t *testing.T) {
	base := defaultSettings()
	cases := []struct {
		name  string
		hours []float64
		ok    bool
	}{
		{"one", []float64{6}, true},
		{"many", []float64{72, 24, 6}, true},
		{"empty", nil, false},
		{"zero", []float64{0}, false},
		{"negative", []float64{-6}, false},
		{"duplicate", []float64{6, 6}, false},
		{"too large", []float64{87601}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := base
			s.BurnAlertHours = c.hours
			err := s.Validate()
			if c.ok && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if !c.ok && err == nil {
				t.Fatal("Validate() = nil, want error")
			}
		})
	}
}

func TestBurnRuleNameRoundTrip(t *testing.T) {
	for _, hours := range []float64{0.5, 6, 24, 72, 168} {
		rule := BurnRuleName(hours)
		got, ok := BurnRuleHours(rule)
		if !ok || got != hours {
			t.Fatalf("BurnRuleHours(%q) = %v, %v; want %v, true", rule, got, ok, hours)
		}
	}
	if _, ok := BurnRuleHours(RuleBurnRate); ok {
		t.Fatal("legacy burn_rate must not parse as a threshold rule")
	}
}

func TestResolveStaleBurnAlerts(t *testing.T) {
	st := newStore(t)
	a := mustAccount(t, st, "burn")
	for _, hours := range []float64{72, 24, 6} {
		d, err := st.EvaluateAlert(AlertInput{
			AccountID: a.ID, Rule: BurnRuleName(hours), Firing: true, Message: "low",
		}, 3600, true)
		if err != nil || !d.Send {
			t.Fatalf("fire %v: send=%v err=%v", hours, d.Send, err)
		}
	}
	if err := st.ResolveStaleBurnAlerts(a.ID, []string{BurnRuleName(72), BurnRuleName(6)}); err != nil {
		t.Fatal(err)
	}
	alerts, err := st.ListAlerts(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 2 {
		t.Fatalf("firing alerts = %d, want 2: %+v", len(alerts), alerts)
	}
	for _, al := range alerts {
		if al.Rule == BurnRuleName(24) {
			t.Fatalf("removed threshold is still firing: %+v", al)
		}
	}
}
