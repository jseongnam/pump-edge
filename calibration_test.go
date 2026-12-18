package main

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestCalibrationUsesOnlyMeasurementsReceivedBeforeBoundary(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	path := filepath.Join(t.TempDir(), "pump.db")
	s, err := openStore(path, start, .010, 2)
	if err != nil {
		t.Fatal(err)
	}
	for minute := 0; minute < 15; minute++ {
		for second := 0; second < 60; second += 10 {
			at := start.Add(time.Duration(minute*60+second) * time.Second)
			head, received := 4.4, at.Add(time.Second)
			if minute >= 6 {
				head, received = 30, end.Add(time.Second)
			}
			if _, err = s.ingest(Sample{at, 20, head, "steady"}, received); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = s.advance(end.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	want, err := s.latest()
	if err != nil || want.Status != "updated" || math.Abs(want.B-.011) > 1e-10 || want.Blocks != 5 {
		t.Fatalf("unexpected calibration: %+v, %v", want, err)
	}
	s.db.Close()
	s, err = openStore(path, end.Add(time.Minute), .010, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	if err = s.advance(end); err != nil {
		t.Fatal(err)
	}
	got, err := s.latest()
	if err != nil || got != want {
		t.Fatalf("restart changed the completed window: %+v, %v", got, err)
	}
	if err = s.advance(end.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err = s.latest()
	if err != nil || got.Status != "too_few_stable_blocks" || got.B != want.B {
		t.Fatalf("missing data did not preserve last coefficient: %+v, %v", got, err)
	}
}
