package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"
)

const headTolerance = 1e-7

var errNoRoot = errors.New("no operating point in the configured flow range")

type Pump struct {
	Head0   float64 `json:"head0_m"`
	CurveA  float64 `json:"curve_a"`
	ValveB  float64 `json:"valve_b"`
	MaxFlow float64 `json:"max_flow_m3h"`
}

type Request struct {
	Speed  float64 `json:"speed_ratio"`
	Valve  float64 `json:"valve_opening"`
	Method string  `json:"method"`
}

type Formula struct {
	Head float64 `json:"head_intercept_m"`
	K    float64 `json:"quadratic_coefficient"`
}

func (p Pump) formula(speed, valve, b float64) Formula {
	return Formula{p.Head0 * speed * speed, p.CurveA + b + p.ValveB/(valve*valve)}
}

type Prediction struct {
	Quality *InputQuality `json:"input_quality,omitempty"`
	Formula *Formula      `json:"equation,omitempty"`

	Flow          float64     `json:"flow_m3h"`
	Residual      float64     `json:"residual_m"`
	Method        string      `json:"method_used"`
	Fallback      string      `json:"fallback_reason,omitempty"`
	FunctionCalls int         `json:"function_calls"`
	Calibration   Calibration `json:"calibration"`
}

type ModelClient struct {
	URL    string
	Client *http.Client
}

type ModelInput struct {
	Intent      string      `json:"intent"`
	Head        float64     `json:"head_intercept_m"`
	Coefficient float64     `json:"quadratic_coefficient"`
	MaxFlow     float64     `json:"max_flow_m3h"`
	Request     Request     `json:"operating_inputs"`
	Calibration Calibration `json:"calibration"`
}

func (m ModelClient) propose(ctx context.Context, input ModelInput) (float64, error) {
	if m.URL == "" {
		return 0, errors.New("model_not_configured")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, errors.New("model_returned_error")
	}
	var result struct {
		Candidate *float64 `json:"candidate_m3h"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result)
	if err != nil || result.Candidate == nil || !validNumber(*result.Candidate) {
		return 0, errors.New("invalid_model_response")
	}
	return *result.Candidate, nil
}

func (p Pump) predict(ctx context.Context, r Request, state Calibration, m ModelClient) (Prediction, error) {
	out := Prediction{Calibration: state}
	if !validNumber(r.Speed) || !validNumber(r.Valve) || r.Speed < 0 || r.Speed > 1 ||
		r.Valve < 0 || r.Valve > 1 {
		return out, fmt.Errorf("speed_ratio and valve_opening must be in [0,1]")
	}
	if r.Method == "" {
		r.Method = "closed_form"
	}
	switch r.Method {
	case "closed_form", "bisection", "taylor", "warm_start":
	default:
		return out, fmt.Errorf("unknown method")
	}
	if r.Speed == 0 || r.Valve == 0 {
		out.Method = "no_flow_boundary"
		return out, nil
	}
	formula := p.formula(r.Speed, r.Valve, state.B)
	h, k := formula.Head, formula.K
	if !validNumber(k) {
		return out, fmt.Errorf("valve_opening is too small")
	}
	out.Formula = &formula
	f := func(q float64) float64 { out.FunctionCalls++; return h - k*q*q }
	verify := func(q float64, method string) bool {
		if !validNumber(q) || q < 0 || q > p.MaxFlow {
			return false
		}
		residual := math.Abs(f(q))
		if residual > headTolerance {
			return false
		}
		out.Flow, out.Residual, out.Method = q, residual, method
		return true
	}
	if r.Method == "closed_form" {
		if !verify(math.Sqrt(h/k), "closed_form") {
			return out, errNoRoot
		}
		return out, nil
	}
	low, high := 0.0, p.MaxFlow
	if f(high) > headTolerance {
		return out, errNoRoot
	}
	if r.Method == "taylor" || r.Method == "warm_start" {
		candidate, err := m.propose(ctx, ModelInput{r.Method, h, k, p.MaxFlow, r, state})
		switch {
		case err != nil:
			out.Fallback = "model_unavailable"
		case candidate < 0 || candidate > high:
			out.Fallback = "candidate_out_of_range"
		default:
            method := "warm_start_newton"
            if r.Method == "taylor" {
                if verify(candidate, "taylor") { return out, nil }
                method = "taylor_newton"
            }
            q := candidate
			for i := 0; i < 8; i++ {
				value := f(q)
				if math.Abs(value) <= headTolerance && verify(q, method) {
					return out, nil
				}
				if value > 0 {
					low = q
				} else {
					high = q
				}
				next := (low + high) / 2
				if q > 0 {
					step := q + value/(2*k*q)
					if step > low && step < high {
						next = step
					}
				}
				q = next
			}
			out.Fallback = "newton_budget_exhausted"
		}
	}
	if verify(high, "bisection") {
		return out, nil
	}
	for i := 0; i < 100; i++ {
		q := (low + high) / 2
		value := f(q)
		if math.Abs(value) <= headTolerance && verify(q, "bisection") {
			return out, nil
		}
		if value > 0 {
			low = q
		} else {
			high = q
		}
	}
	return out, errNoRoot
}

func modelClient(url string) ModelClient {
	return ModelClient{url, &http.Client{Timeout: 500 * time.Millisecond}}
}
