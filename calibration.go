package main

import (
	"math"
	"sort"
	"time"
)

type Sample struct {
	At    time.Time `json:"at"`
	Flow  float64   `json:"flow_m3h"`
	Head  float64   `json:"pipe_head_loss_m"`
	State string    `json:"operating_state"`
}

type Point struct {
 flow, head float64
 at time.Time
}

type Calibration struct {
	WindowEnd time.Time `json:"window_end"`
	B         float64   `json:"b"`
	Status    string    `json:"status"`
	Blocks    int       `json:"stable_blocks"`
}

func validNumber(x float64) bool { return !math.IsInf(x, 0) && !math.IsNaN(x) }

func median(values []float64) float64 {
	sort.Float64s(values)
	middle := len(values) / 2
	if len(values)%2 == 0 {
		return (values[middle-1] + values[middle]) / 2
	}
	return values[middle]
}

// Use one median point per minute to reduce the weight of bursts of measurements.
func steadyPoints(samples []Sample, minFlow float64) []Point {
	return steadyPointsByBlock(samples, minFlow, time.Minute, time.Time{})
}

func steadyPointsByBlock(samples []Sample, minFlow float64, block time.Duration, origin time.Time) []Point {
	var points []Point
	var stableSince, lastSample time.Time
	var state string
	var bucket time.Time
	var flows, heads []float64
	flush := func() {
		if len(flows) < 4 {
			return
		}
		flow := median(flows)
		if (flows[len(flows)-1]-flows[0])/flow > .05 {
			return
		}
		points = append(points, Point{flow, median(heads), bucket.Add(block/2)})
	}
	for _, sample := range samples {
		minute := sample.At.Truncate(block)
		if !origin.IsZero() {
			minute = origin.Add(sample.At.Sub(origin).Truncate(block))
		}
		if minute != bucket {
			flush()
			bucket = minute
			flows, heads = nil, nil
		}
		if state != sample.State || stableSince.IsZero() || sample.At.Sub(lastSample) > 30*time.Second {
			state, stableSince = sample.State, sample.At
			flows, heads = nil, nil
		}
		lastSample = sample.At
		if sample.At.Sub(stableSince) < 30*time.Second ||
			sample.Flow < minFlow || sample.Head <= 0 {
			continue
		}
		flows = append(flows, sample.Flow)
		heads = append(heads, sample.Head)
	}
	flush()
	return points
}

func fit(points []Point) float64 {
	// A median estimator of the slope through the origin resists isolated
	// pressure spikes. Each point represents one minute, not one raw reading.
	values := make([]float64, 0, len(points))
	for _, p := range points {
		values = append(values, p.head/(p.flow*p.flow))
	}
	return median(values)
}

// Estimate the coefficient at the update boundary using median pairwise slopes.
func boundaryFit(points []Point, end time.Time, baseline float64) float64 {
 var slopes []float64
 ratios := make([]float64, len(points))
 for i, p := range points {
  ratios[i] = p.head/(p.flow*p.flow)
  for j := 0; j < i; j++ {
   dt := p.at.Sub(points[j].at).Seconds()
   slopes = append(slopes, (ratios[i]-ratios[j])/dt)
  }
 }
 slope := median(slopes)
 projected := make([]float64, len(points))
 for i, p := range points {
  projected[i] = ratios[i] + slope*end.Sub(p.at).Seconds()
 }
 boundary := median(projected)
 deviations := make([]float64, len(points))
 for i, v := range projected { deviations[i] = math.Abs(v-boundary) }
 span := points[len(points)-1].at.Sub(points[0].at).Seconds()
 if math.Abs(slope)*span <= 3*median(deviations) { return baseline }
 if math.Abs(boundary-baseline) > .05*baseline { return baseline }
 return boundary
}

func calibrate(end time.Time, current, minFlow float64, samples []Sample, window, block time.Duration, alpha float64) Calibration {
	points := steadyPointsByBlock(samples, minFlow, block, end.Add(-window))
	result := Calibration{end, current, "too_few_stable_blocks", len(points)}
	if len(points) < 5 {
		return result
	}
	candidate := fit(points)
	// Demo threshold. Hold unexpected steps for investigation rather than
	// ratcheting the coefficient toward an unidentified operating change.
	if !validNumber(candidate) || candidate <= 0 || math.Abs(candidate-current)/current > .25 {
		result.Status = "coefficient_jump"
		return result
	}
	if window == 2*time.Minute && block == 15*time.Second {
  boundary := boundaryFit(points, end, candidate)
  if math.Abs(boundary-current) <= .25*current { candidate = boundary }
 }
 result.B, result.Status = (1-alpha)*current+alpha*candidate, "updated"
	return result
}
