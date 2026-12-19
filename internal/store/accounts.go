package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Love-AronaPlana/quotascan/internal/provider"
	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
)

// Exchange rate modes.
const (
	FXSite    = "site"    // the rate the site reports, then the global default
	FXCustom  = "custom"  // the rate stored on the account
	FXDefault = "default" // always the global default
)

// Account is the metadata of one account on one site. It never carries a
// secret; use AccountCredentials to read those.
type Account struct {
	ID                int64    `json:"id"`
	Name              string   `json:"name"`
	Provider          string   `json:"provider"`
	BaseURL           string   `json:"base_url"`
	SecretHint        string   `json:"secret_hint"`
	HasSecret         bool     `json:"has_secret"`
	LoginEmail        string   `json:"login_email"`
	LoginPasswordHint string   `json:"login_password_hint"`
	HasLoginPassword  bool     `json:"has_login_password"`
	AuthMode          string   `json:"auth_mode"`
	IntervalSec       int      `json:"interval_sec"`
	Enabled           bool     `json:"enabled"`
	FXMode            string   `json:"fx_mode"`
	FXRate            *float64 `json:"fx_rate"`
	LowBalance        *float64 `json:"low_balance"`
	Notes             string   `json:"notes"`
	CreatedAt         int64    `json:"created_at"`
	UpdatedAt         int64    `json:"updated_at"`
	LastOKAt          *int64   `json:"last_ok_at"`
	LastError         string   `json:"last_error"`
	LastErrorAt       *int64   `json:"last_error_at"`
	FailStreak        int      `json:"fail_streak"`
	NextRunAt         int64    `json:"next_run_at"`
}

// Credentials are the decrypted secrets of an account.
type Credentials struct {
	Secret        string
	LoginEmail    string
	LoginPassword string
}

// AccountInput is the payload accepted when creating or updating an account.
// An empty Secret or LoginPassword on update keeps the stored value.
type AccountInput struct {
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	BaseURL       string   `json:"base_url"`
	Secret        string   `json:"secret"`
	ClearSecret   bool     `json:"clear_secret"`
	LoginEmail    string   `json:"login_email"`
	LoginPassword string   `json:"login_password"`
	AuthMode      string   `json:"auth_mode"`
	IntervalSec   int      `json:"interval_sec"`
	Enabled       bool     `json:"enabled"`
	FXMode        string   `json:"fx_mode"`
	FXRate        *float64 `json:"fx_rate"`
	LowBalance    *float64 `json:"low_balance"`
	Notes         string   `json:"notes"`
}

// AccountView joins an account with its most recent snapshot.
type AccountView struct {
	Account
	SnapshotAt    *int64   `json:"snapshot_at"`
	SnapshotOK    bool     `json:"snapshot_ok"`
	Kind          string   `json:"kind"`
	RemainingUSD  *float64 `json:"remaining_usd"`
	UsedUSD       *float64 `json:"used_usd"`
	CNYRate       *float64 `json:"cny_rate"`
	RemainingCNY  *float64 `json:"remaining_cny"`
	SnapshotError string   `json:"snapshot_error"`
	// BurnPerHourUSD is the average hourly spend over the last 24 hours.
	// Nil when there is no usable history yet.
	BurnPerHourUSD *float64 `json:"burn_per_hour_usd"`
	// HoursLeft estimates how long the current balance lasts at that rate.
	HoursLeft *float64 `json:"hours_left"`
}

func normalizeAccount(in *AccountInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("账号名称不能为空")
	}
	if len([]rune(in.Name)) > 60 {
		return errors.New("账号名称不能超过 60 个字符")
	}
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	if _, err := provider.Get(in.Provider); err != nil {
		return errors.New("不支持的站点类型")
	}
	base, err := provider.NormalizeBaseURL(in.BaseURL)
	if err != nil {
		return err
	}
	in.BaseURL = base
	in.Secret = strings.TrimSpace(in.Secret)
	in.LoginEmail = strings.TrimSpace(in.LoginEmail)
	in.LoginPassword = strings.TrimSpace(in.LoginPassword)
	if in.LoginPassword != "" && in.LoginEmail == "" {
		return errors.New("填写面板密码时必须同时填写面板邮箱")
	}
	switch strings.ToLower(strings.TrimSpace(in.AuthMode)) {
	case "", "auto":
		in.AuthMode = "auto"
	case "bearer", "raw":
		in.AuthMode = strings.ToLower(strings.TrimSpace(in.AuthMode))
	default:
		return errors.New("鉴权方式只能是 auto、bearer 或 raw")
	}
	if in.IntervalSec != 0 && (in.IntervalSec < 60 || in.IntervalSec > 86400) {
		return errors.New("轮询间隔需要在 60 到 86400 秒之间，填 0 表示使用全局默认值")
	}
	switch strings.ToLower(strings.TrimSpace(in.FXMode)) {
	case "", "site":
		in.FXMode = FXSite
		in.FXRate = nil
	case "default":
		in.FXMode = FXDefault
		in.FXRate = nil
	case "custom":
		in.FXMode = FXCustom
		if in.FXRate == nil || *in.FXRate <= 0 || *in.FXRate > 1000 {
			return errors.New("自定义汇率需要大于 0 且不超过 1000")
		}
	default:
		return errors.New("汇率模式只能是 site、custom 或 default")
	}
	if in.LowBalance != nil && (*in.LowBalance < 0 || *in.LowBalance > 1e9) {
		return errors.New("低余额阈值不能为负数")
	}
	if len([]rune(in.Notes)) > 500 {
		return errors.New("备注不能超过 500 个字符")
	}
	return nil
}

// accountCols lists every column read for an account, in scan order.
var accountCols = []string{
	"id", "name", "provider", "base_url", "secret_hint", "secret_enc IS NOT NULL",
	"login_email", "login_password_hint", "login_password_enc IS NOT NULL", "auth_mode",
	"interval_sec", "enabled", "fx_mode", "fx_rate", "low_balance", "notes",
	"created_at", "updated_at", "last_ok_at", "last_error", "last_error_at",
	"fail_streak", "next_run_at",
}

// accountColumns renders the column list, optionally qualified by a table
// alias so it stays unambiguous in a join with snapshots.
func accountColumns(alias string) string {
	parts := make([]string, len(accountCols))
	for i, c := range accountCols {
		if alias == "" {
			parts[i] = c
		} else {
			parts[i] = alias + "." + c
		}
	}
	return strings.Join(parts, ", ")
}

func scanAccount(sc interface{ Scan(...any) error }) (*Account, error) {
	var a Account
	var hasSecret, hasPw, enabled int
	var fxRate, low sql.NullFloat64
	var lastOK, lastErrAt sql.NullInt64
	err := sc.Scan(&a.ID, &a.Name, &a.Provider, &a.BaseURL, &a.SecretHint, &hasSecret,
		&a.LoginEmail, &a.LoginPasswordHint, &hasPw, &a.AuthMode, &a.IntervalSec,
		&enabled, &a.FXMode, &fxRate, &low, &a.Notes, &a.CreatedAt, &a.UpdatedAt,
		&lastOK, &a.LastError, &lastErrAt, &a.FailStreak, &a.NextRunAt)
	if err != nil {
		return nil, err
	}
	a.HasSecret = hasSecret == 1
	a.HasLoginPassword = hasPw == 1
	a.Enabled = enabled == 1
	a.FXRate = scanFloat(fxRate)
	a.LowBalance = scanFloat(low)
	a.LastOKAt = scanInt(lastOK)
	a.LastErrorAt = scanInt(lastErrAt)
	return &a, nil
}

func aadAccount(id int64, field string) string {
	return fmt.Sprintf("account:%d:%s", id, field)
}

// CreateAccount stores a new account. A secret is required.
func (s *Store) CreateAccount(in AccountInput) (*Account, error) {
	if err := normalizeAccount(&in); err != nil {
		return nil, err
	}
	if in.Secret == "" {
		return nil, errors.New("凭据不能为空")
	}
	now := Now()
	res, err := s.db.Exec(`INSERT INTO accounts
		(name, provider, base_url, login_email, auth_mode, interval_sec, enabled,
		 fx_mode, fx_rate, low_balance, notes, created_at, updated_at, next_run_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, in.Provider, in.BaseURL, in.LoginEmail, in.AuthMode, in.IntervalSec,
		boolInt(in.Enabled), in.FXMode, nullFloat(in.FXRate), nullFloat(in.LowBalance),
		in.Notes, now, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := s.sealAccount(id, in.Secret, in.LoginPassword); err != nil {
		return nil, err
	}
	return s.GetAccount(id)
}

// UpdateAccount changes an account. Empty secret fields keep the stored ones.
func (s *Store) UpdateAccount(id int64, in AccountInput) (*Account, error) {
	if err := normalizeAccount(&in); err != nil {
		return nil, err
	}
	cur, err := s.GetAccount(id)
	if err != nil {
		return nil, err
	}
	secretChanged := in.Secret != "" || in.ClearSecret
	passwordChanged := in.LoginPassword != ""
	// Re-fetch right away when the credential or the schedule changed.
	nextRun := cur.NextRunAt
	if secretChanged || passwordChanged || in.IntervalSec != cur.IntervalSec || !in.Enabled {
		nextRun = Now()
	}
	res, err := s.db.Exec(`UPDATE accounts SET
		name = ?, provider = ?, base_url = ?, login_email = ?, auth_mode = ?,
		interval_sec = ?, enabled = ?, fx_mode = ?, fx_rate = ?, low_balance = ?,
		notes = ?, updated_at = ?, next_run_at = ?
		WHERE id = ?`,
		in.Name, in.Provider, in.BaseURL, in.LoginEmail, in.AuthMode, in.IntervalSec,
		boolInt(in.Enabled), in.FXMode, nullFloat(in.FXRate), nullFloat(in.LowBalance),
		in.Notes, Now(), nextRun, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	if in.ClearSecret {
		// Only the API credential is removed. The panel login is a separate
		// secret and stays unless the operator changes it.
		if _, err := s.db.Exec(
			`UPDATE accounts SET secret_enc = NULL, secret_hint = '' WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	// A newly typed secret wins over a clear request in the same payload.
	if secretChanged || passwordChanged {
		if err := s.sealAccount(id, in.Secret, in.LoginPassword); err != nil {
			return nil, err
		}
	}
	if !in.Enabled {
		// Clear the failure state so a paused account does not keep an alert.
		if _, err := s.db.Exec(
			`UPDATE accounts SET fail_streak = 0, last_error = '', last_error_at = NULL WHERE id = ?`,
			id); err != nil {
			return nil, err
		}
	}
	return s.GetAccount(id)
}

// sealAccount encrypts and stores the secrets of one account.
func (s *Store) sealAccount(id int64, secret, loginPassword string) error {
	if secret != "" {
		enc, err := s.box.Seal(secret, aadAccount(id, "secret"))
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(
			`UPDATE accounts SET secret_enc = ?, secret_hint = ? WHERE id = ?`,
			enc, secretbox.Mask(secret), id); err != nil {
			return err
		}
	}
	if loginPassword != "" {
		enc, err := s.box.Seal(loginPassword, aadAccount(id, "login_password"))
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(
			`UPDATE accounts SET login_password_enc = ?, login_password_hint = ? WHERE id = ?`,
			enc, secretbox.Mask(loginPassword), id); err != nil {
			return err
		}
	}
	return nil
}

// GetAccount loads one account without its secrets.
func (s *Store) GetAccount(id int64) (*Account, error) {
	row := s.db.QueryRow(`SELECT `+accountColumns("")+` FROM accounts WHERE id = ?`, id)
	a, err := scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// ListAccounts returns every account with its latest snapshot.
func (s *Store) ListAccounts() ([]AccountView, error) {
	rows, err := s.db.Query(`SELECT ` + accountColumns("a") + `,
		sn.at, sn.ok, sn.kind, sn.remaining_usd, sn.used_usd, sn.cny_rate, sn.remaining_cny, sn.error
		FROM accounts a
		LEFT JOIN snapshots sn ON sn.id = (
			SELECT id FROM snapshots WHERE account_id = a.id ORDER BY at DESC, id DESC LIMIT 1)
		ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccountView
	for rows.Next() {
		var v AccountView
		var hasSecret, hasPw, enabled int
		// An account with no snapshot yet joins NULLs, so ok must be nullable.
		var ok sql.NullInt64
		var fxRate, low, remUSD, usedUSD, cnyRate, remCNY sql.NullFloat64
		var lastOK, lastErrAt, snapAt sql.NullInt64
		var kind, snapErr sql.NullString
		err := rows.Scan(&v.ID, &v.Name, &v.Provider, &v.BaseURL, &v.SecretHint, &hasSecret,
			&v.LoginEmail, &v.LoginPasswordHint, &hasPw, &v.AuthMode, &v.IntervalSec,
			&enabled, &v.FXMode, &fxRate, &low, &v.Notes, &v.CreatedAt, &v.UpdatedAt,
			&lastOK, &v.LastError, &lastErrAt, &v.FailStreak, &v.NextRunAt,
			&snapAt, &ok, &kind, &remUSD, &usedUSD, &cnyRate, &remCNY, &snapErr)
		if err != nil {
			return nil, err
		}
		v.HasSecret = hasSecret == 1
		v.HasLoginPassword = hasPw == 1
		v.Enabled = enabled == 1
		v.FXRate = scanFloat(fxRate)
		v.LowBalance = scanFloat(low)
		v.LastOKAt = scanInt(lastOK)
		v.LastErrorAt = scanInt(lastErrAt)
		v.SnapshotAt = scanInt(snapAt)
		v.SnapshotOK = ok.Valid && ok.Int64 == 1
		v.Kind = kind.String
		v.RemainingUSD = scanFloat(remUSD)
		v.UsedUSD = scanFloat(usedUSD)
		v.CNYRate = scanFloat(cnyRate)
		v.RemainingCNY = scanFloat(remCNY)
		v.SnapshotError = snapErr.String
		out = append(out, v)
	}
	return out, rows.Err()
}

// DeleteAccount removes an account and everything attached to it.
func (s *Store) DeleteAccount(id int64) error {
	res, err := s.db.Exec(`DELETE FROM accounts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AccountCredentials decrypts the secrets of one account.
func (s *Store) AccountCredentials(id int64) (*Credentials, error) {
	var secretEnc, pwEnc []byte
	var email string
	err := s.db.QueryRow(
		`SELECT secret_enc, login_email, login_password_enc FROM accounts WHERE id = ?`, id,
	).Scan(&secretEnc, &email, &pwEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c := &Credentials{LoginEmail: email}
	if len(secretEnc) > 0 {
		if c.Secret, err = s.box.Open(secretEnc, aadAccount(id, "secret")); err != nil {
			return nil, err
		}
	}
	if len(pwEnc) > 0 {
		if c.LoginPassword, err = s.box.Open(pwEnc, aadAccount(id, "login_password")); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// DueAccounts lists enabled accounts whose next run time has passed.
func (s *Store) DueAccounts(now int64) ([]Account, error) {
	rows, err := s.db.Query(`SELECT `+accountColumns("")+` FROM accounts
		WHERE enabled = 1 AND next_run_at <= ? ORDER BY next_run_at`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// RecordFetchSuccess clears the failure state after a good fetch.
func (s *Store) RecordFetchSuccess(id, at, nextRun int64) error {
	_, err := s.db.Exec(`UPDATE accounts SET
		last_ok_at = ?, last_error = '', last_error_at = NULL, fail_streak = 0, next_run_at = ?
		WHERE id = ?`, at, nextRun, id)
	return err
}

// RecordFetchFailure stores the error and increments the failure streak.
func (s *Store) RecordFetchFailure(id, at int64, message string, nextRun int64) error {
	_, err := s.db.Exec(`UPDATE accounts SET
		last_error = ?, last_error_at = ?, fail_streak = fail_streak + 1, next_run_at = ?
		WHERE id = ?`, clip(message, 500), at, nextRun, id)
	return err
}

// RescheduleAll makes every enabled account run no later than now+interval.
// It is called after the global interval changes.
func (s *Store) RescheduleAll(interval int64) error {
	_, err := s.db.Exec(`UPDATE accounts
		SET next_run_at = MIN(next_run_at, ? + CASE WHEN interval_sec > 0 THEN interval_sec ELSE ? END)
		WHERE enabled = 1`, Now(), interval)
	return err
}

// AccountCount returns the number of stored accounts.
func (s *Store) AccountCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM accounts`).Scan(&n)
	return n, err
}
