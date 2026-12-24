package store

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// Alert rules.
const (
	RuleLowBalance = "low_balance"
	RuleBurnRate   = "burn_rate"
	RuleFetchFail  = "fetch_fail"
	RuleAuthFail   = "auth_fail"

	// burnRulePrefix names one alert per configured remaining-hours threshold,
	// e.g. burn_hours_72 and burn_hours_6. Separate rule keys keep the firing
	// and recovery state of every threshold independent.
	burnRulePrefix = "burn_hours_"
)

// BurnRuleName returns the stable rule key for a remaining-hours threshold.
func BurnRuleName(hours float64) string {
	return burnRulePrefix + strconv.FormatFloat(hours, 'f', -1, 64)
}

// BurnRuleHours parses a burn_hours_<n> rule key.
func BurnRuleHours(rule string) (float64, bool) {
	if !strings.HasPrefix(rule, burnRulePrefix) {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimPrefix(rule, burnRulePrefix), 64)
	if err != nil || !(v > 0) {
		return 0, false
	}
	return v, true
}

// Alert states.
const (
	AlertFiring   = "firing"
	AlertResolved = "resolved"
)

// Alert is the state of one rule on one account.
type Alert struct {
	ID          int64  `json:"id"`
	AccountID   int64  `json:"account_id"`
	AccountName string `json:"account_name"`
	Rule        string `json:"rule"`
	State       string `json:"state"`
	Message     string `json:"message"`
	StartedAt   int64  `json:"started_at"`
	LastSentAt  *int64 `json:"last_sent_at"`
	ResolvedAt  *int64 `json:"resolved_at"`
}

// AlertInput is what the evaluator decides about one rule.
type AlertInput struct {
	AccountID int64
	Rule      string
	Firing    bool
	Message   string
}

// AlertDecision says whether a notification should be sent now.
type AlertDecision struct {
	Alert    Alert
	Send     bool
	Resolved bool
}

// claimTTL is how long a delivery claim stays valid. A delivery takes a few
// seconds per channel, so five minutes only covers a crashed process.
const claimTTL = 5 * 60

// EvaluateAlert applies one rule result to the stored state and decides
// whether to notify. It never sends on its own.
//
// A decision that says Send claims the notification. The caller must follow up
// with ConfirmSent after a successful delivery, or ReleaseClaim after a failed
// one, so a failed attempt is retried on the next fetch instead of being lost
// for a whole cooldown period.
//
// The read and the write happen in one transaction, so two concurrent
// evaluations of the same rule cannot both claim the first notification.
func (s *Store) EvaluateAlert(in AlertInput, cooldown int64, notifyRecover bool) (AlertDecision, error) {
	now := Now()
	tx, err := s.db.Begin()
	if err != nil {
		return AlertDecision{}, err
	}
	defer tx.Rollback()

	var a Alert
	var lastSent, resolved, claimed sql.NullInt64
	err = tx.QueryRow(`SELECT id, account_id, rule, state, message, started_at, last_sent_at, resolved_at, claimed_at
		FROM alerts WHERE account_id = ? AND rule = ?`, in.AccountID, in.Rule).
		Scan(&a.ID, &a.AccountID, &a.Rule, &a.State, &a.Message, &a.StartedAt, &lastSent, &resolved, &claimed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AlertDecision{}, err
	}
	exists := err == nil
	a.LastSentAt = scanInt(lastSent)
	a.ResolvedAt = scanInt(resolved)
	// Another attempt is in flight unless its claim has aged out.
	busy := claimed.Valid && now-claimed.Int64 < claimTTL

	if in.Firing {
		if !exists || a.State != AlertFiring {
			// A new firing: record the state and claim the notification.
			// last_sent_at stays empty until a delivery is confirmed.
			res, err := tx.Exec(`INSERT INTO alerts (account_id, rule, state, message, started_at, last_sent_at, claimed_at)
				VALUES (?, ?, ?, ?, ?, NULL, ?)
				ON CONFLICT(account_id, rule) DO UPDATE SET
					state = excluded.state, message = excluded.message,
					started_at = excluded.started_at, last_sent_at = NULL, claimed_at = excluded.claimed_at,
					resolved_at = NULL`,
				in.AccountID, in.Rule, AlertFiring, clip(in.Message, 500), now, now)
			if err != nil {
				return AlertDecision{}, err
			}
			if err := tx.Commit(); err != nil {
				return AlertDecision{}, err
			}
			// The row did not exist, so a was left empty by the failed
			// lookup. Fill in the fields the caller renders (the event
			// title is derived from Rule), or the first notification of
			// every rule would be labelled with a generic "告警".
			if !exists {
				a.ID, _ = res.LastInsertId()
			}
			a.AccountID, a.Rule = in.AccountID, in.Rule
			a.State, a.Message, a.StartedAt = AlertFiring, clip(in.Message, 500), now
			a.LastSentAt, a.ResolvedAt = nil, nil
			return AlertDecision{Alert: a, Send: true}, nil
		}
		// Already firing: refresh the message and decide on the cooldown.
		if _, err := tx.Exec(`UPDATE alerts SET message = ? WHERE id = ?`, clip(in.Message, 500), a.ID); err != nil {
			return AlertDecision{}, err
		}
		a.Message = clip(in.Message, 500)
		due := !busy && (a.LastSentAt == nil || now-*a.LastSentAt >= cooldown)
		if due {
			if _, err := tx.Exec(`UPDATE alerts SET claimed_at = ? WHERE id = ?`, now, a.ID); err != nil {
				return AlertDecision{}, err
			}
		}
		if err := tx.Commit(); err != nil {
			return AlertDecision{}, err
		}
		return AlertDecision{Alert: a, Send: due}, nil
	}

	if !exists || a.State != AlertFiring {
		tx.Rollback()
		return AlertDecision{Alert: a}, nil
	}
	if busy {
		// A delivery for this rule is still in flight. Defer the state change
		// so two notifications do not race and the recovery is not lost: the
		// next evaluation applies it once the claim is released.
		if _, err := tx.Exec(`UPDATE alerts SET message = ? WHERE id = ?`, clip(in.Message, 500), a.ID); err != nil {
			return AlertDecision{}, err
		}
		if err := tx.Commit(); err != nil {
			return AlertDecision{}, err
		}
		a.Message = clip(in.Message, 500)
		return AlertDecision{Alert: a}, nil
	}
	if _, err := tx.Exec(`UPDATE alerts SET state = ?, resolved_at = ?, message = ?, claimed_at = ? WHERE id = ?`,
		AlertResolved, now, clip(in.Message, 500), now, a.ID); err != nil {
		return AlertDecision{}, err
	}
	if err := tx.Commit(); err != nil {
		return AlertDecision{}, err
	}
	a.State, a.ResolvedAt, a.Message = AlertResolved, &now, clip(in.Message, 500)
	return AlertDecision{Alert: a, Send: notifyRecover, Resolved: true}, nil
}

// ConfirmSent records that a notification for this rule was delivered and
// releases the claim. It is called only after a channel accepted the message.
func (s *Store) ConfirmSent(accountID int64, rule string) error {
	_, err := s.db.Exec(`UPDATE alerts SET last_sent_at = ?, claimed_at = NULL
		WHERE account_id = ? AND rule = ?`,
		Now(), accountID, rule)
	return err
}

// ReleaseClaim drops the claim after a failed delivery, so the next fetch
// retries the notification instead of waiting for the cooldown.
func (s *Store) ReleaseClaim(accountID int64, rule string) error {
	_, err := s.db.Exec(`UPDATE alerts SET claimed_at = NULL WHERE account_id = ? AND rule = ?`,
		accountID, rule)
	return err
}

// AlertStates returns the stored state of every rule of one account, keyed by
// rule. A rule without a row is absent, which means it has never fired.
func (s *Store) AlertStates(accountID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT rule, state FROM alerts WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var rule, state string
		if err := rows.Scan(&rule, &state); err != nil {
			return nil, err
		}
		out[rule] = state
	}
	return out, rows.Err()
}

// ListAlerts returns alerts, firing ones first, grouped by account so alerts
// from the same site stay together, then most recent.
func (s *Store) ListAlerts(onlyFiring bool) ([]Alert, error) {
	q := `SELECT a.id, a.account_id, ac.name, a.rule, a.state, a.message, a.started_at,
		a.last_sent_at, a.resolved_at
		FROM alerts a JOIN accounts ac ON ac.id = a.account_id`
	if onlyFiring {
		q += ` WHERE a.state = 'firing'`
	}
	q += ` ORDER BY (a.state = 'firing') DESC, ac.name COLLATE NOCASE ASC, a.started_at DESC LIMIT 500`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		var lastSent, resolved sql.NullInt64
		if err := rows.Scan(&a.ID, &a.AccountID, &a.AccountName, &a.Rule, &a.State,
			&a.Message, &a.StartedAt, &lastSent, &resolved); err != nil {
			return nil, err
		}
		a.LastSentAt = scanInt(lastSent)
		a.ResolvedAt = scanInt(resolved)
		out = append(out, a)
	}
	return out, rows.Err()
}

// FiringCount returns how many alerts are currently firing.
func (s *Store) FiringCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE state = 'firing'`).Scan(&n)
	return n, err
}

// ResolveAlertsForAccount clears every firing alert of a disabled account.
func (s *Store) ResolveAlertsForAccount(accountID int64) error {
	_, err := s.db.Exec(`UPDATE alerts SET state = ?, resolved_at = ?
		WHERE account_id = ? AND state = ?`,
		AlertResolved, Now(), accountID, AlertFiring)
	return err
}

// ResolveStaleBurnAlerts clears firing burn_hours_* alerts whose threshold is no
// longer configured. Removing a threshold from settings must not leave an
// alert that can never recover. active lists the rule keys evaluated now.
func (s *Store) ResolveStaleBurnAlerts(accountID int64, active []string) error {
	q := `UPDATE alerts SET state = ?, resolved_at = ?, message = ?
		WHERE account_id = ? AND state = ? AND substr(rule, 1, 11) = 'burn_hours_'`
	args := []any{AlertResolved, Now(), "该阈值已从设置中移除", accountID, AlertFiring}
	if len(active) > 0 {
		q += ` AND rule NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(active)), ",") + `)`
		for _, rule := range active {
			args = append(args, rule)
		}
	}
	_, err := s.db.Exec(q, args...)
	return err
}
