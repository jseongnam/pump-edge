package main

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func TestDemoReplayAndEquation(t *testing.T) {
	start := time.Date(2026, 12, 4, 21, 15, 37, 300000000, time.UTC)
	demo, err := loadDemo(strings.NewReader(demoCSV), start)
	if err != nil {
		t.Fatal(err)
	}
	if len(demo.Rows) != 301 || demo.duration() != 10*time.Minute {
		t.Fatalf("unexpected replay size: %d rows, %s", len(demo.Rows), demo.duration())
	}
	s, err := openDemoStore(demo, .010, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	previous := s.initial
	p := defaultPump()
	// Load the entire replay with real receipt timestamps. Future records must
	// still be invisible to an earlier calibration window.
	for _, row := range demo.Rows {
		sample := row.sample(start)
		if _, err = s.ingest(sample, sample.At.Add(time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	for elapsed := demoWindow; elapsed <= demo.duration(); elapsed += demoWindow {
		boundary := start.Add(elapsed)
		if err = s.advance(boundary.Add(-time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		before, err := s.latest()
		if err != nil || before.B != previous {
			t.Fatalf("coefficient changed before boundary: %+v, %v", before, err)
		}
		if err = s.advance(boundary); err != nil {
			t.Fatal(err)
		}
		report, err := s.latest()
		if err != nil || report.Status != "updated" || !report.WindowEnd.Equal(boundary) {
			t.Fatalf("expected a valid estimate at %s: %+v, %v", elapsed, report, err)
		}
		var samples []Sample
		for _, row := range demo.Rows {
			if row.Offset >= elapsed-demoWindow && row.Offset < elapsed {
				samples = append(samples, row.sample(start))
			}
		}
		points := steadyPointsByBlock(samples, 2, s.block, boundary.Add(-s.window))
		expected := .35*previous + .65*boundaryFit(points, boundary, fit(points))
		row := demo.Rows[int(elapsed/(2*time.Second))]
		if math.Abs(report.B-expected) > 1e-12 || report.B <= previous || report.B >= row.TrueB {
			t.Fatalf("unexpected smoothed estimate: got %.8f want %.8f truth %.8f", report.B, expected, row.TrueB)
		}
		dashboard := demo.status(row.sample(start), boundary, p, report.B, s.initial)
		prediction, err := p.predict(context.Background(),
			Request{Speed: row.Speed, Valve: row.Valve, Method: "bisection"}, report, ModelClient{})
		if err != nil || prediction.Formula == nil || *prediction.Formula != dashboard.Formula ||
			math.Abs(prediction.Flow-dashboard.UpdatedFlow) > 1e-6 ||
			dashboard.UpdatedFlow >= dashboard.FixedFlow {
			t.Fatalf("updated equation and flow are inconsistent: %+v %+v %v", dashboard, prediction, err)
		}
		t.Logf("%s truth=%.6f estimate=%.6f k=%.6f flow=%.4f", elapsed, row.TrueB, report.B, dashboard.Formula.K, dashboard.UpdatedFlow)
		previous = report.B
	}
	if err = s.advance(demo.end().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	last, err := s.latest()
	if err != nil || !last.WindowEnd.Equal(demo.end()) || last.B != previous {
		t.Fatalf("completed demo changed after the last window: %+v, %v", last, err)
	}
}

func TestDemoHoldsDuringMissingData(t *testing.T) {
	start := time.Date(2026, 12, 4, 21, 15, 37, 0, time.UTC)
	demo, err := loadDemo(strings.NewReader(demoCSV), start)
	if err != nil {
		t.Fatal(err)
	}
	s, err := openDemoStore(demo, .010, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	for _, row := range demo.Rows[:8] {
		sample := row.sample(start)
		if _, err = s.ingest(sample, sample.At); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.advance(start.Add(demoWindow)); err != nil {
		t.Fatal(err)
	}
	got, err := s.latest()
	if err != nil || got.Status != "too_few_stable_blocks" || got.B != .010 {
		t.Fatalf("expected unchanged b during data loss: %+v, %v", got, err)
	}
}

func TestDemoComparisonUsesOnlyPastWindows(t *testing.T) {
	start := time.Date(2026, 12, 4, 21, 15, 37, 0, time.UTC)
	demo, err := loadDemo(strings.NewReader(demoCSV), start)
	if err != nil {
		t.Fatal(err)
	}
	store, err := openDemoStore(demo, .010, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()

	for _, row := range demo.Rows {
		sample := row.sample(demo.Start)
		if _, err := store.ingest(sample, sample.At); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.advance(demo.end()); err != nil {
		t.Fatal(err)
	}
	// A view at t=120 must ignore both later samples and later updates even
	// though the database already contains the complete replay.
	before, err := store.demoComparison(defaultPump(), start.Add(demoWindow))
	if err != nil {
		t.Fatal(err)
	}
	full, err := store.demoComparison(defaultPump(), demo.end())
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Points) != 61 || before.Cases != 1 || len(full.Points) != 301 || full.Cases != 241 {
		t.Fatalf("unexpected comparison sizes: %d/%d points, %d/%d scored", len(before.Points), len(full.Points), before.Cases, full.Cases)
	}
	for i, point := range before.Points {
		if point != full.Points[i] {
			t.Fatalf("future updates changed historical point %+v to %+v", point, full.Points[i])
		}
	}
	updates := 0
	for _, point := range full.Points {
		if point.Update {
			updates++
		}
	}
	first := before.Points[60]
	if before.Points[59].Evaluation || !first.Evaluation || !first.Update || first.Adaptive >= first.Fixed ||
		before.AdaptiveMAE != math.Abs(first.Adaptive-first.Sensor) ||
		before.FixedMAE != math.Abs(first.Fixed-first.Sensor) {
		t.Fatalf("first causal evaluation is incorrect: %+v", first)
	}
	if updates != 5 || full.AdaptiveMAE >= full.FixedMAE {
		t.Fatalf("updates=%d, fixed MAE=%.6f, adaptive MAE=%.6f", updates, full.FixedMAE, full.AdaptiveMAE)
	}
}
