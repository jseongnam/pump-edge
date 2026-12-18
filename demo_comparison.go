package main

import (
	"math"
	"time"
)

type DemoFlowPoint struct {
	Offset     int     `json:"elapsed_s"`
	Sensor     float64 `json:"sensor_m3h"`
	Fixed      float64 `json:"fixed_m3h"`
	Adaptive   float64 `json:"adaptive_m3h"`
	B          float64 `json:"applied_b"`
	Update     bool    `json:"resistance_updated"`
	Evaluation bool    `json:"scored"`
}

type DemoComparison struct {
	Points      []DemoFlowPoint `json:"points"`
	Cases       int             `json:"cases"`
	FixedMAE    float64         `json:"fixed_mae_m3h"`
	AdaptiveMAE float64         `json:"adaptive_mae_m3h"`
}

func flowAt(p Pump, row DemoRow, b float64) float64 {
	f := p.formula(row.Speed, row.Valve, b)
	return math.Sqrt(f.Head / f.K)
}

func (s *Store) demoComparison(p Pump, through time.Time) (*DemoComparison, error) {
	// Match each reading to the most recent closed calibration window at
	// that reading's timestamp. Later estimates cannot revise earlier forecasts.
	rows, err := s.db.Query(`SELECT a.at_ms, a.flow, COALESCE(u.b, ?),
		COALESCE(u.end_ms = a.at_ms AND u.status = 'updated', 0)
		FROM samples a LEFT JOIN updates u ON u.end_ms =
			(SELECT MAX(end_ms) FROM updates WHERE end_ms <= a.at_ms)
		WHERE a.at_ms >= ? AND a.at_ms <= ? ORDER BY a.at_ms`,
		s.initial, s.demo.Start.UnixMilli(), through.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := &DemoComparison{Points: make([]DemoFlowPoint, 0)}
	for rows.Next() {
		var at int64
		var point DemoFlowPoint
		if err := rows.Scan(&at, &point.Sensor, &point.B, &point.Update); err != nil {
			return nil, err
		}
		offset := time.UnixMilli(at).Sub(s.demo.Start)
		row := s.demo.Rows[int(offset/(2*time.Second))]
		point.Offset = int(offset / time.Second)
		point.Fixed = flowAt(p, row, s.initial)
		point.Adaptive = flowAt(p, row, point.B)
		point.Evaluation = offset >= demoWindow
		if point.Evaluation {
			result.Cases++
			result.FixedMAE += math.Abs(point.Fixed - point.Sensor)
			result.AdaptiveMAE += math.Abs(point.Adaptive - point.Sensor)
		}
		result.Points = append(result.Points, point)
	}
	if result.Cases > 0 {
		result.FixedMAE /= float64(result.Cases)
		result.AdaptiveMAE /= float64(result.Cases)
	}
	return result, rows.Err()
}
