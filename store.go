package main

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db               *sql.DB
	initial, minFlow float64
	window, block    time.Duration
	alpha            float64
	staleAfter       time.Duration
	demo             *DemoSession
}

func openStore(path string, now time.Time, initial, minFlow float64) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA busy_timeout=5000;
		CREATE TABLE IF NOT EXISTS settings (id INTEGER PRIMARY KEY CHECK(id=1), start_ms INTEGER, initial_b REAL, min_flow REAL);
		CREATE TABLE IF NOT EXISTS samples (at_ms INTEGER PRIMARY KEY, received_ms INTEGER NOT NULL, flow REAL NOT NULL, head REAL NOT NULL, state TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS updates (end_ms INTEGER PRIMARY KEY, b REAL NOT NULL, status TEXT NOT NULL, blocks INTEGER NOT NULL);
	`)
	if err == nil {
		_, err = db.Exec("INSERT OR IGNORE INTO settings VALUES (1,?,?,?)", now.Truncate(time.Hour).UnixMilli(), initial, minFlow)
	}
	if err == nil {
		err = db.QueryRow("SELECT initial_b,min_flow FROM settings WHERE id=1").Scan(&initial, &minFlow)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, initial: initial, minFlow: minFlow, window: time.Hour, block: time.Minute, alpha: 1, staleAfter: 30 * time.Second}, nil
}

func (s *Store) ingest(p Sample, received time.Time) (bool, error) {
	if p.At.IsZero() || p.At.After(received.Add(5*time.Second)) || p.At.Before(received.Add(-24*time.Hour)) ||
		len(p.State) == 0 || len(p.State) > 120 || !validNumber(p.Flow) || p.Flow < 0 || p.Flow > 10000 ||
		!validNumber(p.Head) || p.Head < -10000 || p.Head > 10000 {
		return false, errInvalidSample
	}
	result, err := s.db.Exec("INSERT OR IGNORE INTO samples VALUES (?,?,?,?,?)", p.At.UnixMilli(), received.UnixMilli(), p.Flow, p.Head, p.State)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n > 0 {
		return false, err
	}
	var flow, head float64
	var state string
	err = s.db.QueryRow("SELECT flow,head,state FROM samples WHERE at_ms=?", p.At.UnixMilli()).Scan(&flow, &head, &state)
	if err != nil {
		return false, err
	}
	if flow != p.Flow || head != p.Head || state != p.State {
		return false, errConflict
	}
	return true, nil
}

var errInvalidSample = fmt.Errorf("invalid timestamp, flow, head or operating_state")
var errConflict = fmt.Errorf("timestamp already has a different sample")

func (s *Store) advance(now time.Time) error {
	if s.demo != nil && now.After(s.demo.end()) {
		now = s.demo.end()
	}
	for {
		finished, err := s.advanceOne(now)
		if err != nil || finished {
			return err
		}
	}
}

func (s *Store) advanceOne(limit time.Time) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var last int64
	var b float64
	err = tx.QueryRow(`SELECT COALESCE((SELECT MAX(end_ms) FROM updates),start_ms),
		COALESCE((SELECT b FROM updates ORDER BY end_ms DESC LIMIT 1),initial_b) FROM settings WHERE id=1`).Scan(&last, &b)
	if err != nil {
		return false, err
	}
	end := time.UnixMilli(last).UTC().Add(s.window)
	if end.After(limit) {
		return true, nil
	}
	rows, err := tx.Query(`SELECT at_ms,flow,head,state FROM samples
		WHERE at_ms>=? AND at_ms<? AND received_ms<? ORDER BY at_ms`, last, end.UnixMilli(), end.UnixMilli())
	if err != nil {
		return false, err
	}
	var samples []Sample
	for rows.Next() {
		var at int64
		var p Sample
		if err = rows.Scan(&at, &p.Flow, &p.Head, &p.State); err != nil {
			rows.Close()
			return false, err
		}
		p.At = time.UnixMilli(at).UTC()
		samples = append(samples, p)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	result := calibrate(end, b, s.minFlow, samples, s.window, s.block, s.alpha)
	_, err = tx.Exec("INSERT INTO updates VALUES (?,?,?,?)", end.UnixMilli(), result.B, result.Status, result.Blocks)
	if err != nil {
		return false, err
	}
	return false, tx.Commit()
}

func (s *Store) latest() (Calibration, error) {
	var out Calibration
	var ms int64
	err := s.db.QueryRow("SELECT end_ms,b,status,blocks FROM updates ORDER BY end_ms DESC LIMIT 1").Scan(&ms, &out.B, &out.Status, &out.Blocks)
	if err == sql.ErrNoRows {
		return Calibration{B: s.initial, Status: "initial"}, nil
	}
	if err != nil {
		return out, err
	}
	out.WindowEnd = time.UnixMilli(ms).UTC()
	return out, nil
}

func (s *Store) nextWindow() (time.Time, error) {
	var last int64
	err := s.db.QueryRow(`SELECT COALESCE((SELECT MAX(end_ms) FROM updates),start_ms) FROM settings WHERE id=1`).Scan(&last)
	return time.UnixMilli(last).UTC().Add(s.window), err
}
