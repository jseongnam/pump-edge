package main

import (
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"time"
)

//go:embed demo/resistance_drift.csv
var demoCSV string

const demoWindow = 2 * time.Minute

type DemoRow struct {
	Offset                          time.Duration
	Speed, Valve, Flow, Head, TrueB float64
}

type DemoSession struct {
	Start time.Time
	Speed int
	Rows  []DemoRow
}

func loadDemo(input io.Reader, start time.Time) (*DemoSession, error) {
	reader := csv.NewReader(input)
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	if strings.Join(header, ",") != "elapsed_s,speed_ratio,valve_opening,flow_m3h,pipe_head_loss_m,true_b" {
		return nil, fmt.Errorf("unexpected demo CSV header")
	}
	demo := &DemoSession{Start: start.UTC().Truncate(time.Millisecond), Speed: 1}
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		seconds, err := strconv.Atoi(record[0])
		if err != nil || seconds < 0 || seconds > 3600 ||
			(len(demo.Rows) == 0 && seconds != 0) ||
			(len(demo.Rows) > 0 && seconds != int(demo.Rows[len(demo.Rows)-1].Offset/time.Second)+2) {
			return nil, fmt.Errorf("demo rows need offsets 0, 2, 4, ... seconds, up to 3600")
		}
		values := make([]float64, 5)
		for index, field := range record[1:] {
			value, err := strconv.ParseFloat(field, 64)
			if err != nil || !validNumber(value) || value <= 0 {
				return nil, fmt.Errorf("demo row at %ds contains an invalid value", seconds)
			}
			values[index] = value
		}
		if values[0] > 1 || values[1] > 1 || values[2] > 10000 || values[3] > 10000 {
			return nil, fmt.Errorf("demo row at %ds exceeds the supported limits", seconds)
		}
		demo.Rows = append(demo.Rows, DemoRow{time.Duration(seconds) * time.Second, values[0], values[1], values[2], values[3], values[4]})
	}
	if len(demo.Rows) == 0 || demo.duration() < demoWindow || demo.duration()%demoWindow != 0 {
		return nil, fmt.Errorf("demo must cover at least one complete 2-minute window")
	}
	return demo, nil
}

func (d *DemoSession) duration() time.Duration { return d.Rows[len(d.Rows)-1].Offset }
func (d *DemoSession) end() time.Time          { return d.Start.Add(d.duration()) }

func openDemoStore(demo *DemoSession, initial, minFlow float64) (*Store, error) {
	store, err := openStore(":memory:", demo.Start, initial, minFlow)
	if err != nil {
		return nil, err
	}
	if _, err = store.db.Exec("UPDATE settings SET start_ms=? WHERE id=1", demo.Start.UnixMilli()); err != nil {
		store.db.Close()
		return nil, err
	}
	store.window, store.block, store.alpha, store.demo = demoWindow, 15*time.Second, .65, demo
	return store, nil
}

func (r DemoRow) sample(start time.Time) Sample {
	return Sample{At: start.Add(r.Offset), Flow: r.Flow, Head: r.Head,
		State: fmt.Sprintf("DEMO · P-101 %.0f%% · CV-101 %.0f%%", r.Speed*100, r.Valve*100)}
}

func (s *Store) replay(ctx context.Context) {
	for _, row := range s.demo.Rows {
		sample := row.sample(s.demo.Start)
		if !waitUntil(ctx, s.demo.Start.Add(row.Offset/time.Duration(s.demo.Speed))) {
			return
		}
		// Close the previous window before ingesting its first evaluation sample.
		if row.Offset > 0 && row.Offset%demoWindow == 0 {
			if err := s.advance(sample.At); err != nil {
				log.Printf("demo calibration %s: %v", sample.At.Format(time.RFC3339), err)
				return
			}
		}
		if _, err := s.ingest(sample, sample.At); err != nil {
			log.Printf("demo sample %s: %v", sample.At.Format(time.RFC3339), err)
		}
	}
}

func (s *Store) now() time.Time {
	now := time.Now().UTC()
	if s.demo == nil {
		return now
	}
	elapsed := now.Sub(s.demo.Start) * time.Duration(s.demo.Speed)
	return s.demo.Start.Add(min(elapsed, s.demo.duration()))
}

type DemoStatus struct {
	Elapsed     int     `json:"elapsed_s"`
	Duration    int     `json:"duration_s"`
	Finished    bool    `json:"finished"`
	TrueB       float64 `json:"true_b"`
	InitialB    float64 `json:"initial_b"`
	Formula     Formula `json:"equation"`
	FixedFlow   float64 `json:"fixed_flow_m3h"`
	UpdatedFlow float64 `json:"updated_flow_m3h"`
}

func (d *DemoSession) status(sample Sample, now time.Time, p Pump, b, initial float64) *DemoStatus {
	index := int(sample.At.Sub(d.Start) / (2 * time.Second))
	if index < 0 || index >= len(d.Rows) {
		return nil
	}
	row := d.Rows[index]
	updated := p.formula(row.Speed, row.Valve, b)
	return &DemoStatus{
		Elapsed: int(row.Offset / time.Second), Duration: int(d.duration() / time.Second),
		Finished: !now.Before(d.end()) && index == len(d.Rows)-1, TrueB: row.TrueB, InitialB: initial,
		Formula: updated, FixedFlow: flowAt(p, row, initial), UpdatedFlow: flowAt(p, row, b),
	}
}
