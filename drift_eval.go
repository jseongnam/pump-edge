package main

import (
	"encoding/json"
	"flag"
	"io"
	"math"
	"os"
	"strings"
	"time"
)

type DriftResult struct {
	Scenario    string         `json:"scenario"`
	Cases       int            `json:"cases_after_first_window"`
	FixedMAE    float64        `json:"fixed_mae_m3h"`
	AdaptiveMAE float64        `json:"adaptive_mae_m3h"`
	Reduction   float64        `json:"mae_reduction_pct"`
	Windows     map[string]int `json:"calibration_windows"`
}

func evaluateDrift(args []string) error {
	flags := flag.NewFlagSet("evaluate-drift", flag.ContinueOnError)
	path := flags.String("file", "", "optional demo CSV")
	if err := flags.Parse(args); err != nil {
		return err
	}
	var input io.Reader = strings.NewReader(demoCSV)
	if *path != "" {
		file, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer file.Close()
		input = file
	}
	demo, err := loadDemo(input, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return err
	}
	var reports []DriftResult
	for _, scenario := range []string{"drift", "sensor_gap", "sensor_bias"} {
		report, err := scoreDrift(demo, scenario)
		if err != nil {
			return err
		}
		reports = append(reports, report)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(reports)
}

func scoreDrift(demo *DemoSession, scenario string) (DriftResult, error) {
	result := DriftResult{Scenario: scenario, Windows: map[string]int{}}
	store, err := openDemoStore(demo, .010, 2)
	if err != nil {
		return result, err
	}
	defer store.db.Close()
	pump := defaultPump()
	var cal Calibration
	for _, row := range demo.Rows {
		at := demo.Start.Add(row.Offset)
		// Forecast before the current sample arrives. Its reference resistance
		// is used only to score the two predictions.
		if row.Offset%demoWindow == 0 {
			if err = store.advance(at); err != nil {
				return result, err
			}
			cal, err = store.latest()
			if err != nil {
				return result, err
			}
			if row.Offset > 0 {
				result.Windows[cal.Status]++
			}
		}
		if row.Offset >= demoWindow {
			truth := pump.formula(row.Speed, row.Valve, row.TrueB)
			fixed := pump.formula(row.Speed, row.Valve, store.initial)
			adaptive := pump.formula(row.Speed, row.Valve, cal.B)
			expected := math.Sqrt(truth.Head / truth.K)
			result.FixedMAE += math.Abs(math.Sqrt(fixed.Head/fixed.K) - expected)
			result.AdaptiveMAE += math.Abs(math.Sqrt(adaptive.Head/adaptive.K) - expected)
			result.Cases++
		}
		sample := row.sample(demo.Start)
		if row.Offset >= 2*demoWindow && row.Offset < 3*demoWindow {
			if scenario == "sensor_gap" {
				continue
			}
			if scenario == "sensor_bias" {
				sample.Head *= 2
			}
		}
		if _, err = store.ingest(sample, at); err != nil {
			return result, err
		}
	}
	result.FixedMAE /= float64(result.Cases)
	result.AdaptiveMAE /= float64(result.Cases)
	if result.FixedMAE > 0 {
		result.Reduction = 100 * (1 - result.AdaptiveMAE/result.FixedMAE)
	}
	return result, nil
}
