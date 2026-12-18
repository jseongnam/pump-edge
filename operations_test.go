package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveSettingsAndPredictionQuality(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	path := filepath.Join(t.TempDir(), "pilot.db")
	open := func() *Store {
		s, err := openStore(path, now, .010, 2)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if err := s.configureLive(now, 2*time.Minute, .65); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	s = open()
	defer s.db.Close()
	if err := s.configureLive(now, 0, 0); err != nil {
		t.Fatal(err)
	}
	if s.window != 2*time.Minute || s.block != 15*time.Second || s.alpha != .65 {
		t.Fatal("restart did not restore calibration settings")
	}
	if err := s.configureLive(now, time.Hour, 0); err == nil {
		t.Fatal("unexpected calibration interval change")
	}

	router := handler(s, defaultPump(), ModelClient{}, "test-token")
	call := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	status := func(path string, code int, want string) {
		t.Helper()
		response := call(http.MethodGet, path, "", "")
		if response.Code != code || !strings.Contains(response.Body.String(), want) {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
		}
	}
	status("/healthz", 200, "ok")
	status("/readyz", 503, "waiting_for_sensor")
	body := fmt.Sprintf(`{"at":%q,"flow_m3h":20,"pipe_head_loss_m":4,"operating_state":"stable"}`, now.Format(time.RFC3339))
	if got := call("POST", "/readings", body, "").Code; got != 401 {
		t.Fatalf("unauthenticated write: %d", got)
	}
	if got := call("POST", "/readings", `{"flow_m3h":20}`, "test-token").Code; got != 400 {
		t.Fatalf("missing head accepted: %d", got)
	}
	if got := call("POST", "/readings", body, "test-token").Code; got != 202 {
		t.Fatalf("authorized write: %d", got)
	}
	status("/readyz", 503, "waiting_for_calibration")
	response := call("POST", "/predict", `{"speed_ratio":0.9,"valve_opening":0.8}`, "")
	var result Prediction
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 ||
		result.Method != "closed_form" || result.Quality == nil || result.Quality.Status != "waiting_for_calibration" {
		t.Fatalf("unexpected default prediction: %+v, %v", result, err)
	}
	if _, err := s.db.Exec("INSERT INTO updates VALUES(?,?,?,?)", now.UnixMilli(), .011, "updated", 6); err != nil {
		t.Fatal(err)
	}
	status("/readyz", 200, "ready")
	cal, err := s.latest()
	if err != nil {
		t.Fatal(err)
	}
	q, err := s.quality(now.Add(31*time.Second), cal)
	if err != nil || q.Status != "sensor_stale" || q.LastCalibrated == nil {
		t.Fatalf("stale sensor: %+v %v", q, err)
	}
	if _, err = s.db.Exec("INSERT INTO updates VALUES(?,?,?,?)", now.Add(time.Second).UnixMilli(), .011, "coefficient_jump", 6); err != nil {
		t.Fatal(err)
	}
	status("/readyz", 503, "calibration_held")
}

func TestDriftExperiments(t *testing.T) {
	demo, err := loadDemo(strings.NewReader(demoCSV), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ scenario, held string }{
		{"drift", ""}, {"sensor_gap", "too_few_stable_blocks"}, {"sensor_bias", "coefficient_jump"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			report, err := scoreDrift(demo, tc.scenario)
			if err != nil || report.Cases != 241 || report.AdaptiveMAE >= report.FixedMAE {
				t.Fatalf("unexpected experiment result: %+v %v", report, err)
			}
			if tc.held != "" && report.Windows[tc.held] != 1 {
				t.Fatalf("expected one held window: %+v", report.Windows)
			}
		})
	}
}
