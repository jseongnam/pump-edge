package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

type InputQuality struct {
	Status         string     `json:"status"`
	LastSample     *time.Time `json:"last_sample_at,omitempty"`
	LastCalibrated *time.Time `json:"last_calibrated_at,omitempty"`
}

func (s *Store) configureLive(now time.Time, window time.Duration, alpha float64) error {
	if window != 0 && (window < 2*time.Minute || window > 24*time.Hour || window%time.Minute != 0) {
		return errors.New("calibration-window must be a whole number of minutes, from 2m to 24h")
	}
	if !validNumber(alpha) || alpha < 0 || alpha > 1 {
		return errors.New("calibration-alpha must be in (0, 1]; omit it or use 0 for the database default")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS calibration_config (
		id INTEGER PRIMARY KEY CHECK (id=1), window_ms INTEGER NOT NULL, alpha REAL NOT NULL)`); err != nil {
		return err
	}
	var previousWindow int64
	var previousAlpha float64
	err = tx.QueryRow("SELECT window_ms,alpha FROM calibration_config WHERE id=1").Scan(&previousWindow, &previousAlpha)
	switch {
	case err == nil:
		if (window != 0 && window.Milliseconds() != previousWindow) || (alpha != 0 && alpha != previousAlpha) {
			return errors.New("calibration interval or alpha differs from stored settings; use the original settings or a new database")
		}
		window, alpha = time.Duration(previousWindow)*time.Millisecond, previousAlpha
	case errors.Is(err, sql.ErrNoRows):
		if window == 0 {
			window = time.Hour
		}
		if alpha == 0 {
			alpha = 1
		}
		if _, err = tx.Exec("INSERT INTO calibration_config VALUES (1,?,?)", window.Milliseconds(), alpha); err != nil {
			return err
		}
		// Re-anchor an empty database. An existing history keeps its last window boundary.
		if _, err = tx.Exec(`UPDATE settings SET start_ms=? WHERE id=1
			AND NOT EXISTS(SELECT 1 FROM updates) AND NOT EXISTS(SELECT 1 FROM samples)`, now.Truncate(window).UnixMilli()); err != nil {
			return err
		}
	default:
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.window, s.block, s.alpha = window, min(time.Minute, window/8), alpha
	return nil
}

func (s *Store) quality(now time.Time, cal Calibration) (InputQuality, error) {
	var lastSample, lastUpdated sql.NullInt64
	err := s.db.QueryRow(`SELECT (SELECT MAX(at_ms) FROM samples WHERE at_ms<=?),
		(SELECT MAX(end_ms) FROM updates WHERE status='updated' AND end_ms<=?)`,
		now.UnixMilli(), cal.WindowEnd.UnixMilli()).Scan(&lastSample, &lastUpdated)
	if err != nil {
		return InputQuality{}, err
	}
	q := InputQuality{Status: "ready"}
	if lastSample.Valid {
		at := time.UnixMilli(lastSample.Int64).UTC()
		q.LastSample = &at
	}
	if lastUpdated.Valid {
		at := time.UnixMilli(lastUpdated.Int64).UTC()
		q.LastCalibrated = &at
	}
	switch {
	case q.LastSample == nil:
		q.Status = "waiting_for_sensor"
	case now.Sub(*q.LastSample) >= s.staleAfter:
		q.Status = "sensor_stale"
	case cal.Status == "initial":
		q.Status = "waiting_for_calibration"
	case cal.Status != "updated":
		q.Status = "calibration_held"
	case now.Sub(cal.WindowEnd) >= s.window+s.staleAfter:
		q.Status = "calibration_stale"
	}
	return q, nil
}

func authorizedIngest(r *http.Request, expected string) bool {
	if expected == "" {
		return true
	}
	provided, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	first, second := sha256.Sum256([]byte(provided)), sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(first[:], second[:]) == 1
}

func registerHealth(mux *http.ServeMux, s *Store) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err := s.db.PingContext(r.Context()); err != nil {
			jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"status": "storage_unavailable"})
			return
		}
		jsonResponse(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		cal, err := s.latest()
		if err == nil {
			var quality InputQuality
			quality, err = s.quality(s.now(), cal)
			if err == nil {
				status := http.StatusOK
				if quality.Status != "ready" {
					status = http.StatusServiceUnavailable
				}
				jsonResponse(w, status, quality)
				return
			}
		}
		log.Print(err)
		jsonResponse(w, http.StatusServiceUnavailable, map[string]string{"status": "storage_unavailable"})
	})
}
