package store

import "testing"

func TestListAlertsGroupedByAccountName(t *testing.T) {
	st := newStore(t)
	mk := func(name, host string) *Account {
		a, err := st.CreateAccount(AccountInput{
			Name: name, Provider: "newapi", BaseURL: "https://" + host,
			Secret: "sk-" + host, Enabled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	alpha := mk("Alpha AI", "alpha.example.com")
	beta := mk("Beta AI", "beta.example.com")
	fire := func(a *Account, rule string, started int64) {
		if _, err := st.EvaluateAlert(AlertInput{
			AccountID: a.ID, Rule: rule, Firing: true, Message: "test",
		}, 3600, true); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`UPDATE alerts SET started_at = ? WHERE account_id = ? AND rule = ?`,
			started, a.ID, rule); err != nil {
			t.Fatal(err)
		}
	}
	// Interleaved start times: ordered by time alone the two sites would mix.
	fire(beta, "burn_hours_12", 100)
	fire(alpha, RuleLowBalance, 200)
	fire(beta, "burn_hours_6", 300)
	fire(alpha, "burn_hours_12", 400)

	alerts, err := st.ListAlerts(true)
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"Alpha AI", "Alpha AI", "Beta AI", "Beta AI"}
	wantStarted := []int64{400, 200, 300, 100}
	if len(alerts) != len(wantNames) {
		t.Fatalf("alerts = %d, want %d: %+v", len(alerts), len(wantNames), alerts)
	}
	for i := range wantNames {
		if alerts[i].AccountName != wantNames[i] || alerts[i].StartedAt != wantStarted[i] {
			t.Fatalf("alert[%d] = %s@%d, want %s@%d", i,
				alerts[i].AccountName, alerts[i].StartedAt, wantNames[i], wantStarted[i])
		}
	}
}
