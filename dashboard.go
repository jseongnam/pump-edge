package main

import (
	"embed"
	"io/fs"
	"log"
	"net/http"
	"time"
)

//go:embed web/*
var webFiles embed.FS

type Monitor struct {
	Quality       InputQuality    `json:"input_quality"`
	Now           time.Time       `json:"server_time"`
	StaleSeconds  int             `json:"stale_after_seconds"`
	Calibration   Calibration     `json:"calibration"`
	Readings      []Sample        `json:"readings"`
	WindowSeconds int             `json:"calibration_window_s"`
	DemoSpeed     int             `json:"demo_speed,omitempty"`
	Comparison    *DemoComparison `json:"demo_comparison,omitempty"`
	DemoMode      bool            `json:"demo_mode"`
	Demo          *DemoStatus     `json:"demo,omitempty"`
	NextUpdate    *time.Time      `json:"next_update,omitempty"`
}

func (s *Store) monitor(p Pump) (Monitor, error) {
	now := s.now()
	out := Monitor{Now: now, StaleSeconds: int(s.staleAfter / time.Second), Readings: make([]Sample, 0, 120), WindowSeconds: int(s.window / time.Second), DemoMode: s.demo != nil}
	var err error
	out.Calibration, err = s.latest()
	if err != nil {
		return out, err
	}
	rows, err := s.db.Query(`SELECT at_ms,flow,head,state FROM
		(SELECT at_ms,flow,head,state FROM samples WHERE at_ms<=? ORDER BY at_ms DESC LIMIT 120)
		ORDER BY at_ms`, now.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var ms int64
		var sample Sample
		if err = rows.Scan(&ms, &sample.Flow, &sample.Head, &sample.State); err != nil {
			return out, err
		}
		sample.At = time.UnixMilli(ms).UTC()
		out.Readings = append(out.Readings, sample)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	anchor := out.Calibration.WindowEnd
	if anchor.IsZero() {
		if s.demo != nil {
			anchor = s.demo.Start
		} else {
			var millis int64
			if err = s.db.QueryRow("SELECT start_ms FROM settings WHERE id=1").Scan(&millis); err != nil {
				return out, err
			}
			anchor = time.UnixMilli(millis).UTC()
		}
	}
	next := anchor.Add(s.window)
	if s.demo == nil || !next.After(s.demo.end()) {
		out.NextUpdate = &next
	}
	out.Quality, err = s.quality(now, out.Calibration)
	if err != nil {
		return out, err
	}
	if s.demo != nil {
		out.DemoSpeed = s.demo.Speed
		if len(out.Readings) > 0 {
			last := out.Readings[len(out.Readings)-1]
			out.Comparison, err = s.demoComparison(p, last.At)
			if err != nil {
				return out, err
			}
			points := out.Comparison.Points
			out.Demo = s.demo.status(last, out.Now, p, points[len(points)-1].B, s.initial)
		}
	}
	return out, nil
}

func registerDashboard(mux *http.ServeMux, s *Store, p Pump) {
	assets, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	files := http.FileServerFS(assets)
	registerBenchmark(mux)
	mux.Handle("GET /{$}", files)
	for _, path := range []string{"dashboard.css", "dashboard.js"} {
		mux.Handle("GET /"+path, files)
	}
	mux.HandleFunc("GET /monitor", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		snapshot, err := s.monitor(p)
		if err != nil {
			log.Print(err)
			jsonResponse(w, 500, map[string]string{"error": "storage error"})
			return
		}
		jsonResponse(w, 200, snapshot)
	})
}
