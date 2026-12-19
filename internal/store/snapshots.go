package store

import (
	"database/sql"
	"errors"
	"time"
)

// Snapshot is one recorded fetch attempt.
type Snapshot struct {
	ID           int64    `json:"id"`
	AccountID    int64    `json:"account_id"`
	At           int64    `json:"at"`
	OK           bool     `json:"ok"`
	Kind         string   `json:"kind"`
	RemainingUSD *float64 `json:"remaining_usd"`
	UsedUSD      *float64 `json:"used_usd"`
	CNYRate      *float64 `json:"cny_rate"`
	RemainingCNY *float64 `json:"remaining_cny"`
	Raw          string   `json:"raw,omitempty"`
	Error        string   `json:"error"`
}

// InsertSnapshot records one attempt and updates the hourly rollup. Both
// writes happen in one transaction, so the rollup never drifts from the raw
// rows after a crash.
func (s *Store) InsertSnapshot(sn Snapshot) (int64, error) {
	if sn.At == 0 {
		sn.At = Now()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	res, err := tx.Exec(`INSERT INTO snapshots
		(account_id, at, ok, kind, remaining_usd, used_usd, cny_rate, remaining_cny, raw, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sn.AccountID, sn.At, boolInt(sn.OK), sn.Kind, nullFloat(sn.RemainingUSD),
		nullFloat(sn.UsedUSD), nullFloat(sn.CNYRate), nullFloat(sn.RemainingCNY),
		sn.Raw, clip(sn.Error, 500))
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	if sn.OK && sn.RemainingUSD != nil {
		if err := updateHourly(tx, sn); err != nil {
			tx.Rollback()
			return id, err
		}
	}
	return id, tx.Commit()
}

// hourlyReader is the part of *sql.Tx and *sql.DB that updateHourly needs.
type hourlyReader interface {
	QueryRow(query string, args ...any) *sql.Row
	Exec(query string, args ...any) (sql.Result, error)
}

func updateHourly(q hourlyReader, sn Snapshot) error {
	hour := sn.At - sn.At%3600
	var samples int
	var minUSD, maxUSD, avgUSD sql.NullFloat64
	err := q.QueryRow(`SELECT samples, min_usd, max_usd, avg_usd
		FROM snapshots_hourly WHERE account_id = ? AND hour = ?`, sn.AccountID, hour).
		Scan(&samples, &minUSD, &maxUSD, &avgUSD)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	v := *sn.RemainingUSD
	minV, maxV, avgV := v, v, v
	if err == nil && samples > 0 && minUSD.Valid && maxUSD.Valid && avgUSD.Valid {
		minV = minUSD.Float64
		maxV = maxUSD.Float64
		avgV = (avgUSD.Float64*float64(samples) + v) / float64(samples+1)
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	_, err = q.Exec(`INSERT INTO snapshots_hourly
		(account_id, hour, samples, min_usd, max_usd, avg_usd, last_usd, last_cny)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_id, hour) DO UPDATE SET
			samples = excluded.samples, min_usd = excluded.min_usd, max_usd = excluded.max_usd,
			avg_usd = excluded.avg_usd, last_usd = excluded.last_usd, last_cny = excluded.last_cny`,
		sn.AccountID, hour, samples+1, minV, maxV, avgV, v, nullFloat(sn.RemainingCNY))
	return err
}

// HistoryPoint is one point of a balance chart.
type HistoryPoint struct {
	At           int64    `json:"at"`
	OK           bool     `json:"ok"`
	RemainingUSD *float64 `json:"remaining_usd"`
	RemainingCNY *float64 `json:"remaining_cny"`
}

// History returns the balance series of one account.
//
// Up to rawLimit points are taken from the raw snapshots. When the requested
// window is longer than that, the older part is filled from the hourly
// rollup so a year of data still fits one chart.
func (s *Store) History(accountID, since int64, rawLimit int) ([]HistoryPoint, error) {
	if rawLimit <= 0 {
		rawLimit = 2000
	}
	rows, err := s.db.Query(`SELECT at, ok, remaining_usd, remaining_cny FROM snapshots
		WHERE account_id = ? AND at >= ? ORDER BY at`, accountID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var raw []HistoryPoint
	for rows.Next() {
		var p HistoryPoint
		var ok int
		var usd, cny sql.NullFloat64
		if err := rows.Scan(&p.At, &ok, &usd, &cny); err != nil {
			return nil, err
		}
		p.OK = ok == 1
		p.RemainingUSD = scanFloat(usd)
		p.RemainingCNY = scanFloat(cny)
		raw = append(raw, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(raw) <= rawLimit {
		return raw, nil
	}
	// Downsample: keep every k-th point, always keeping the first and last.
	step := (len(raw) + rawLimit - 1) / rawLimit
	out := make([]HistoryPoint, 0, rawLimit+1)
	for i := 0; i < len(raw); i += step {
		out = append(out, raw[i])
	}
	if last := raw[len(raw)-1]; out[len(out)-1].At != last.At {
		out = append(out, last)
	}
	return out, nil
}

// HourlyHistory returns the rollup series, used for long windows.
func (s *Store) HourlyHistory(accountID, since int64) ([]HistoryPoint, error) {
	rows, err := s.db.Query(`SELECT hour, last_usd, last_cny FROM snapshots_hourly
		WHERE account_id = ? AND hour >= ? ORDER BY hour`, accountID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryPoint
	for rows.Next() {
		var p HistoryPoint
		var usd, cny sql.NullFloat64
		if err := rows.Scan(&p.At, &usd, &cny); err != nil {
			return nil, err
		}
		p.OK = true
		p.RemainingUSD = scanFloat(usd)
		p.RemainingCNY = scanFloat(cny)
		out = append(out, p)
	}
	return out, rows.Err()
}

// SpendWindow returns the average hourly spend over the last hours, from the
// hourly rollup. It returns nil when there is not enough data.
func (s *Store) SpendWindow(accountID int64, hours int) (*float64, error) {
	if hours <= 0 {
		return nil, nil
	}
	since := Now() - int64(hours)*3600
	rows, err := s.db.Query(`SELECT hour, last_usd FROM snapshots_hourly
		WHERE account_id = ? AND hour >= ? ORDER BY hour`, accountID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type point struct {
		hour int64
		usd  float64
	}
	var pts []point
	for rows.Next() {
		var p point
		var v sql.NullFloat64
		if err := rows.Scan(&p.hour, &v); err != nil {
			return nil, err
		}
		if v.Valid {
			p.usd = v.Float64
			pts = append(pts, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(pts) < 2 {
		return nil, nil
	}
	// Only count the drops: a top-up must not look like negative spend.
	var spent float64
	for i := 1; i < len(pts); i++ {
		if d := pts[i-1].usd - pts[i].usd; d > 0 {
			spent += d
		}
	}
	// The hour column is a unix timestamp in seconds.
	elapsedHours := float64(pts[len(pts)-1].hour-pts[0].hour) / 3600
	if elapsedHours < 1 {
		return nil, nil
	}
	perHour := spent / elapsedHours
	return &perHour, nil
}

// Prune deletes raw snapshots and hourly rows older than the retention
// windows and returns how many rows were removed.
func (s *Store) Prune(rawDays, hourlyDays int) (int64, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`DELETE FROM snapshots WHERE at < ?`, now-int64(rawDays)*86400)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	res, err = s.db.Exec(`DELETE FROM snapshots_hourly WHERE hour < ?`, now-int64(hourlyDays)*86400)
	if err != nil {
		return n, err
	}
	m, _ := res.RowsAffected()
	return n + m, nil
}

// SnapshotStats reports row counts, for the system page.
func (s *Store) SnapshotStats() (raw, hourly int64, oldest *int64, err error) {
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM snapshots`).Scan(&raw); err != nil {
		return
	}
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM snapshots_hourly`).Scan(&hourly); err != nil {
		return
	}
	var v sql.NullInt64
	if err = s.db.QueryRow(`SELECT MIN(at) FROM snapshots`).Scan(&v); err != nil {
		return
	}
	oldest = scanInt(v)
	return
}

// RecentSnapshots returns the latest attempts of one account, newest first.
// Unlike History it never downsamples, so the detail table shows exactly the
// most recent rows including failures.
func (s *Store) RecentSnapshots(accountID int64, limit int) ([]Snapshot, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, account_id, at, ok, kind, remaining_usd, used_usd,
		cny_rate, remaining_cny, error FROM snapshots
		WHERE account_id = ? ORDER BY at DESC, id DESC LIMIT ?`, accountID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Snapshot
	for rows.Next() {
		var sn Snapshot
		var ok int
		var rem, used, rate, remCNY sql.NullFloat64
		if err := rows.Scan(&sn.ID, &sn.AccountID, &sn.At, &ok, &sn.Kind, &rem, &used,
			&rate, &remCNY, &sn.Error); err != nil {
			return nil, err
		}
		sn.OK = ok == 1
		sn.RemainingUSD = scanFloat(rem)
		sn.UsedUSD = scanFloat(used)
		sn.CNYRate = scanFloat(rate)
		sn.RemainingCNY = scanFloat(remCNY)
		out = append(out, sn)
	}
	return out, rows.Err()
}

// DatabaseSize returns the file size in bytes.
func (s *Store) DatabaseSize() (int64, error) {
	var pageCount, pageSize int64
	if err := s.db.QueryRow(`PRAGMA page_count`).Scan(&pageCount); err != nil {
		return 0, err
	}
	if err := s.db.QueryRow(`PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0, err
	}
	return pageCount * pageSize, nil
}
