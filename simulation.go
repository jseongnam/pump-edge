package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"
)

func simulate(args []string) error {
	flags := flag.NewFlagSet("simulate", flag.ContinueOnError)
	hours := flags.Int("hours", 72, "number of synthetic hours")
	output := flags.String("out", "simulation.csv", "output CSV")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *hours < 2 || *hours > 720 {
		return errors.New("hours must be in [2,720]")
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := openStore(":memory:", start, .010, 2)
	if err != nil {
		return err
	}
	defer s.db.Close()
	file, err := os.Create(*output)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err = writer.Write([]string{"at_utc", "true_b", "fixed_b", "adaptive_b", "actual_flow_m3h", "fixed_flow_m3h", "adaptive_flow_m3h", "calibration_status"}); err != nil {
		return err
	}
	p := defaultPump()
	rng := rand.New(rand.NewSource(23))
	var fixedMAE, adaptiveMAE float64
	for hour := 0; hour < *hours; hour++ {
		at := start.Add(time.Duration(hour) * time.Hour)
		if err = s.advance(at); err != nil {
			return err
		}
		state, err := s.latest()
		if err != nil {
			return err
		}
		actualB := s.initial * (1 + .55*float64(hour)/float64(*hours-1))
		request := Request{Speed: .8 + .1*float64(hour%3), Valve: 1 - .15*float64(hour%2), Method: "bisection"}
		actual := math.Sqrt(p.Head0 * request.Speed * request.Speed / (p.CurveA + actualB + p.ValveB/(request.Valve*request.Valve)))
		fixed, err := p.predict(context.Background(), request, Calibration{B: s.initial}, ModelClient{})
		if err != nil {
			return err
		}
		adaptive, err := p.predict(context.Background(), request, state, ModelClient{})
		if err != nil {
			return err
		}
		fixedMAE += math.Abs(fixed.Flow - actual)
		adaptiveMAE += math.Abs(adaptive.Flow - actual)
		number := func(value float64) string { return strconv.FormatFloat(value, 'f', 9, 64) }
		err = writer.Write([]string{at.Format(time.RFC3339), number(actualB), number(s.initial), number(state.B), number(actual), number(fixed.Flow), number(adaptive.Flow), state.Status})
		if err != nil {
			return err
		}
		// All measurements are generated and ingested after the forecast.
		mode := fmt.Sprintf("speed=%.2f,valve=%.2f", request.Speed, request.Valve)
		for second := 0; second < 3600; second += 10 {
			sampleTime := at.Add(time.Duration(second) * time.Second)
			flow := actual * (1 + .002*rng.NormFloat64())
			if second < 25 {
				flow *= .86 + .005*float64(second)
			}
			head := actualB*flow*flow + .015*rng.NormFloat64()
			if second == 910 {
				head += 1.5
			}
			_, err = s.ingest(Sample{sampleTime, flow, head, mode}, sampleTime.Add(time.Second))
			if err != nil {
				return err
			}
		}
	}
	writer.Flush()
	if err = writer.Error(); err != nil {
		return err
	}
	summary := map[string]any{"hours": *hours, "fixed_mae_m3h": fixedMAE / float64(*hours), "adaptive_mae_m3h": adaptiveMAE / float64(*hours), "csv": *output}
	return json.NewEncoder(os.Stdout).Encode(summary)
}

func inspectWHUT(args []string) error {
	flags := flag.NewFlagSet("whut", flag.ContinueOnError)
	pFactor := flags.Float64("pressure-to-pa", 0, "confirmed conversion of raw pressure values to pascals")
	qFactor := flags.Float64("flow-to-m3h", 0, "confirmed conversion of raw flow values to m³/h")
	inlet := flags.String("inlet", "", "confirmed upstream pressure column, pre1 or pre2")
	flowCol := flags.String("flow-column", "", "confirmed flow column, flow1 or flow2")
	offset := flags.Float64("head-offset", 0, "additive correction to pressure head difference, m")
	density := flags.Float64("density", 998, "fluid density kg/m³")
	minFlow := flags.Float64("min-flow", 2, "minimum accepted flow m³/h")
	if err := flags.Parse(args); err != nil {
		return err
	}
	paths := flags.Args()
	if len(paths) == 0 {
		return errors.New("provide one or more original WHUT CSV paths")
	}
	if *inlet != "" || *flowCol != "" || *pFactor != 0 || *qFactor != 0 {
		if !validNumber(*pFactor) || !validNumber(*qFactor) || !validNumber(*density) || !validNumber(*offset) || !validNumber(*minFlow) ||
			*pFactor <= 0 || *qFactor <= 0 || *density <= 0 || *minFlow <= 0 ||
			(*inlet != "pre1" && *inlet != "pre2") || (*flowCol != "flow1" && *flowCol != "flow2") {
			return errors.New("for fitting, supply positive conversion factors, upstream pressure and flow column")
		}
	}
	for _, path := range paths {
		result, err := readWHUT(path, *pFactor, *qFactor, *inlet, *flowCol, *offset, *density, *minFlow)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return err
		}
	}
	return nil
}

func readWHUT(path string, pFactor, qFactor float64, inlet, flowCol string, offset, density, minFlow float64) (map[string]any, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	for i, name := range header {
		name = strings.TrimSpace(strings.TrimPrefix(name, "\ufeff"))
		if name != "" {
			if _, found := index[name]; found {
				return nil, fmt.Errorf("duplicate column %q", name)
			}
			index[name] = i
		}
	}
	for _, key := range []string{"time", "pre1", "pre2", "flow1", "flow2"} {
		if _, found := index[key]; !found {
			return nil, fmt.Errorf("missing column %s", key)
		}
	}
	n, invalid := 0, 0
	var samples []Sample
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		n++
		read := func(name string) (float64, bool) {
			i := index[name]
			if i >= len(record) {
				return 0, false
			}
			value, err := strconv.ParseFloat(strings.TrimSpace(record[i]), 64)
			return value, err == nil && validNumber(value)
		}
		p1, ok1 := read("pre1")
		p2, ok2 := read("pre2")
		_, ok3 := read("flow1")
		_, ok4 := read("flow2")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			invalid++
			continue
		}
		if pFactor == 0 {
			continue
		}
		q, _ := read(flowCol)
		difference := p1 - p2
		if inlet == "pre2" {
			difference = -difference
		}
		// The repository describes a nominal 10 Hz sampling rate. Use relative
		// record position because the exported timestamps use mixed formats.
		at := time.Unix(0, int64(n)*int64(100*time.Millisecond)).UTC()
		samples = append(samples, Sample{at, q * qFactor, difference*pFactor/(density*9.81) + offset, "fixed_condition"})
	}
	out := map[string]any{"file": path, "rows": n, "invalid_sensor_rows": invalid}
	if pFactor > 0 {
		points := steadyPoints(samples, minFlow)
		out["stable_blocks"] = len(points)
		if len(points) >= 5 {
			out["b"] = fit(points)
		} else {
			out["status"] = "too_few_stable_blocks"
		}
	}
	return out, nil
}
