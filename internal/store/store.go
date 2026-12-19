// Package store persists accounts, snapshots, alerts, users and settings in a
// single SQLite file.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// ErrAlreadyInitialized means another request created the first user first.
var ErrAlreadyInitialized = errors.New("already initialized")

// Store owns the database handle.
type Store struct {
	db  *sql.DB
	box *secretbox.Box
}

// Open creates or opens the database and applies pending migrations.
func Open(path string, box *secretbox.Box) (*Store, error) {
	if box == nil {
		return nil, errors.New("store: a secret box is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dsn := "file:" + filepath.ToSlash(path) + "?" + url.Values{
		"_pragma": []string{
			"busy_timeout(5000)",
			"journal_mode(WAL)",
			"foreign_keys(1)",
			"synchronous(NORMAL)",
		},
	}.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// One connection keeps writes serialized and avoids lock contention.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	s := &Store{db: db, box: box}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the handle for maintenance tasks.
func (s *Store) DB() *sql.DB { return s.db }

type migration struct {
	version int
	stmts   []string
}

var migrations = []migration{
	{1, []string{
		`CREATE TABLE users (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			username      TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			created_at    INTEGER NOT NULL,
			last_login_at INTEGER
		)`,
		`CREATE TABLE sessions (
			token_hash TEXT PRIMARY KEY,
			user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			csrf_token TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			ip         TEXT,
			user_agent TEXT
		)`,
		`CREATE INDEX idx_sessions_user ON sessions(user_id)`,
		`CREATE INDEX idx_sessions_expires ON sessions(expires_at)`,
		`CREATE TABLE settings (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE accounts (
			id                   INTEGER PRIMARY KEY AUTOINCREMENT,
			name                 TEXT NOT NULL,
			provider             TEXT NOT NULL,
			base_url             TEXT NOT NULL,
			secret_enc           BLOB,
			secret_hint          TEXT NOT NULL DEFAULT '',
			login_email          TEXT NOT NULL DEFAULT '',
			login_password_enc   BLOB,
			login_password_hint  TEXT NOT NULL DEFAULT '',
			auth_mode            TEXT NOT NULL DEFAULT 'auto',
			interval_sec         INTEGER NOT NULL DEFAULT 0,
			enabled              INTEGER NOT NULL DEFAULT 1,
			fx_mode              TEXT NOT NULL DEFAULT 'site',
			fx_rate              REAL,
			low_balance          REAL,
			notes                TEXT NOT NULL DEFAULT '',
			created_at           INTEGER NOT NULL,
			updated_at           INTEGER NOT NULL,
			last_ok_at           INTEGER,
			last_error           TEXT NOT NULL DEFAULT '',
			last_error_at        INTEGER,
			fail_streak          INTEGER NOT NULL DEFAULT 0,
			next_run_at          INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX idx_accounts_base ON accounts(base_url)`,
		`CREATE TABLE snapshots (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id    INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			at            INTEGER NOT NULL,
			ok            INTEGER NOT NULL,
			kind          TEXT NOT NULL DEFAULT '',
			remaining_usd REAL,
			used_usd      REAL,
			cny_rate      REAL,
			remaining_cny REAL,
			raw           TEXT,
			error         TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX idx_snapshots_account_at ON snapshots(account_id, at)`,
		`CREATE INDEX idx_snapshots_at ON snapshots(at)`,
		`CREATE TABLE snapshots_hourly (
			account_id    INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			hour          INTEGER NOT NULL,
			samples       INTEGER NOT NULL,
			min_usd       REAL,
			max_usd       REAL,
			avg_usd       REAL,
			last_usd      REAL,
			last_cny      REAL,
			PRIMARY KEY (account_id, hour)
		)`,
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
		`CREATE TABLE channels (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			name          TEXT NOT NULL,
			kind          TEXT NOT NULL,
			enabled       INTEGER NOT NULL DEFAULT 1,
			endpoint_enc  BLOB,
			secret_enc    BLOB,
			secret_hint   TEXT NOT NULL DEFAULT '',
			username      TEXT NOT NULL DEFAULT '',
			target        TEXT NOT NULL DEFAULT '',
			min_severity  TEXT NOT NULL DEFAULT 'info',
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL,
			last_sent_at  INTEGER,
			last_error    TEXT NOT NULL DEFAULT '',
			last_error_at INTEGER
		)`,
	}},
	{2, []string{
		// The rollup used to carry an ok_samples column that always equalled
		// samples. Rebuild the table without it. This is a no-op on a fresh
		// database, where migration 1 already creates the final shape.
		`CREATE TABLE snapshots_hourly_new (
			account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			hour       INTEGER NOT NULL,
			samples    INTEGER NOT NULL,
			min_usd    REAL,
			max_usd    REAL,
			avg_usd    REAL,
			last_usd   REAL,
			last_cny   REAL,
			PRIMARY KEY (account_id, hour)
		)`,
		`INSERT INTO snapshots_hourly_new
			(account_id, hour, samples, min_usd, max_usd, avg_usd, last_usd, last_cny)
			SELECT account_id, hour, samples, min_usd, max_usd, avg_usd, last_usd, last_cny
			FROM snapshots_hourly`,
		`DROP TABLE snapshots_hourly`,
		`ALTER TABLE snapshots_hourly_new RENAME TO snapshots_hourly`,
	}},
	{3, []string{
		// claimed_at marks that one notification attempt is in flight. Without
		// it two concurrent evaluations both decide to send. A claim older
		// than the claim window is treated as abandoned, so a process that
		// dies mid-delivery cannot silence an alert forever.
		`ALTER TABLE alerts ADD COLUMN claimed_at INTEGER`,
	}},
	{4, []string{
		// burn_rate was a single day threshold. It is replaced by one rule per
		// configured burn_hours_* threshold. Resolve the old rows once so they
		// do not stay "firing" forever with no evaluator behind them.
		`UPDATE alerts SET state = 'resolved',
			resolved_at = CAST(strftime('%s','now') AS INTEGER),
			message = '已改为多档剩余时长告警'
			WHERE rule = 'burn_rate' AND state = 'firing'`,
	}},
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	for _, m := range migrations {
		if m.version <= version {
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		for _, stmt := range m.stmts {
			if _, err := tx.Exec(stmt); err != nil {
				tx.Rollback()
				return fmt.Errorf("migration %d: %w", m.version, err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, m.version)); err != nil {
			tx.Rollback()
			return fmt.Errorf("set user_version %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Now returns the current unix time in seconds.
func Now() int64 { return time.Now().Unix() }

func nullFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func scanInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

func scanFloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	// Count runes, not bytes: cutting in the middle of a multi-byte
	// character would store invalid UTF-8.
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
