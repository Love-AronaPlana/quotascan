package store

import (
	"database/sql"
	"errors"
	"strings"
)

// User is a dashboard account.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    int64
	LastLoginAt  *int64
}

// Session is one logged-in browser session.
type Session struct {
	TokenHash string
	UserID    int64
	Username  string
	CSRFToken string
	CreatedAt int64
	ExpiresAt int64
}

// UserCount returns how many users exist.
func (s *Store) UserCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateFirstUser adds the first user, and only the first. The insert and the
// emptiness check are one statement, so two concurrent setup requests cannot
// both create an administrator.
func (s *Store) CreateFirstUser(username, passwordHash string) (*User, error) {
	now := Now()
	username = strings.TrimSpace(username)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(
		`INSERT INTO users (username, password_hash, created_at)
		 SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM users)`,
		username, passwordHash, now)
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	if n == 0 {
		tx.Rollback()
		return nil, ErrAlreadyInitialized
	}
	id, err := res.LastInsertId()
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &User{ID: id, Username: username, PasswordHash: passwordHash, CreatedAt: now}, nil
}

// UserByUsername looks up a user by name.
func (s *Store) UserByUsername(username string) (*User, error) {
	var u User
	var last sql.NullInt64
	err := s.db.QueryRow(
		`SELECT id, username, password_hash, created_at, last_login_at FROM users WHERE username = ?`,
		strings.TrimSpace(username),
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.LastLoginAt = scanInt(last)
	return &u, nil
}

// UserByID looks up a user by id.
func (s *Store) UserByID(id int64) (*User, error) {
	var u User
	var last sql.NullInt64
	err := s.db.QueryRow(
		`SELECT id, username, password_hash, created_at, last_login_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.LastLoginAt = scanInt(last)
	return &u, nil
}

// SetPassword replaces a user's password hash.
func (s *Store) SetPassword(userID int64, passwordHash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID)
	return err
}

// TouchLogin records a successful login.
func (s *Store) TouchLogin(userID int64) error {
	_, err := s.db.Exec(`UPDATE users SET last_login_at = ? WHERE id = ?`, Now(), userID)
	return err
}

// CreateSession stores a hashed session token.
func (s *Store) CreateSession(tokenHash, csrf string, userID, expiresAt int64, ip, ua string) error {
	_, err := s.db.Exec(
		`INSERT INTO sessions (token_hash, user_id, csrf_token, created_at, expires_at, ip, user_agent)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		tokenHash, userID, csrf, Now(), expiresAt, clip(ip, 64), clip(ua, 200))
	return err
}

// SessionByHash loads a session that has not expired.
func (s *Store) SessionByHash(tokenHash string) (*Session, error) {
	var sess Session
	err := s.db.QueryRow(
		`SELECT s.token_hash, s.user_id, u.username, s.csrf_token, s.created_at, s.expires_at
		 FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND s.expires_at > ?`,
		tokenHash, Now(),
	).Scan(&sess.TokenHash, &sess.UserID, &sess.Username, &sess.CSRFToken, &sess.CreatedAt, &sess.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sess, nil
}

// ExtendSession pushes the expiry forward.
func (s *Store) ExtendSession(tokenHash string, expiresAt int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET expires_at = ? WHERE token_hash = ?`, expiresAt, tokenHash)
	return err
}

// SetSessionCSRF replaces the CSRF token hash of one session. It is used when
// the browser lost the readable CSRF cookie but still holds the session
// cookie, so the page would otherwise have no token to send.
func (s *Store) SetSessionCSRF(tokenHash, csrfHash string) error {
	res, err := s.db.Exec(`UPDATE sessions SET csrf_token = ? WHERE token_hash = ?`, csrfHash, tokenHash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RotatePassword replaces the password hash, drops every session of the user
// and stores one replacement session, all in one transaction. If any step
// fails nothing changes, so the caller is never left with a new password and
// no way to log in.
//
// The replacement keeps the CSRF token of the old session, so a page that is
// already open keeps working. That token is only useful together with the
// session cookie, and the old cookie no longer resolves to a session.
func (s *Store) RotatePassword(userID int64, passwordHash, newTokenHash, csrf string,
	expiresAt int64, ip, ua string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(
		`INSERT INTO sessions (token_hash, user_id, csrf_token, created_at, expires_at, ip, user_agent)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		newTokenHash, userID, csrf, Now(), expiresAt, clip(ip, 64), clip(ua, 200)); err != nil {
		return err
	}
	return tx.Commit()
}

// KeepNewestSessions deletes the oldest sessions of a user beyond keep, so
// repeated logins cannot grow the table without bound.
func (s *Store) KeepNewestSessions(userID int64, keep int) error {
	if keep < 1 {
		keep = 1
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash NOT IN (
		SELECT token_hash FROM sessions WHERE user_id = ?
		ORDER BY created_at DESC, rowid DESC LIMIT ?)`, userID, userID, keep)
	return err
}

// DeleteSession removes one session.
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteSessionsForUser removes every session of a user, for example after a
// password change.
func (s *Store) DeleteSessionsForUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// DeleteExpiredSessions prunes old sessions.
func (s *Store) DeleteExpiredSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, Now())
	return err
}
