package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func defaultPump() Pump { return Pump{30, .020, .005, 80} }

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("response: %v", err)
	}
}

func body(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		jsonResponse(w, 400, map[string]string{"error": err.Error()})
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		jsonResponse(w, 400, map[string]string{"error": "expected one JSON document"})
		return false
	}
	return true
}

func handler(s *Store, p Pump, m ModelClient, ingestToken string) http.Handler {
	mux := http.NewServeMux()
	registerDashboard(mux, s, p)
	registerHealth(mux, s)
	mux.HandleFunc("POST /readings", func(w http.ResponseWriter, r *http.Request) {
		if s.demo != nil {
			jsonResponse(w, 409, map[string]string{"error": "demo session receives samples from CSV only"})
			return
		}
		if !authorizedIngest(r, ingestToken) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			jsonResponse(w, http.StatusUnauthorized, map[string]string{"error": "missing or invalid ingest token"})
			return
		}
		var input struct {
			At    time.Time `json:"at"`
			Flow  *float64  `json:"flow_m3h"`
			Head  *float64  `json:"pipe_head_loss_m"`
			State string    `json:"operating_state"`
		}
		if !body(w, r, &input) {
			return
		}
		if input.Flow == nil || input.Head == nil {
			jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "flow_m3h and pipe_head_loss_m are required"})
			return
		}
		sample := Sample{At: input.At, Flow: *input.Flow, Head: *input.Head, State: strings.TrimSpace(input.State)}
		duplicate, err := s.ingest(sample, time.Now().UTC())
		if err != nil {
			code := 400
			if errors.Is(err, errConflict) {
				code = 409
			}
			if !errors.Is(err, errConflict) && !errors.Is(err, errInvalidSample) {
				code = 500
				log.Print(err)
				err = errors.New("storage error")
			}
			jsonResponse(w, code, map[string]string{"error": err.Error()})
			return
		}
		jsonResponse(w, 202, map[string]bool{"duplicate": duplicate})
	})
	mux.HandleFunc("GET /calibration", func(w http.ResponseWriter, r *http.Request) {
		state, err := s.latest()
		if err != nil {
			log.Print(err)
			jsonResponse(w, 500, map[string]string{"error": "storage error"})
			return
		}
		jsonResponse(w, 200, state)
	})
	mux.HandleFunc("POST /predict", func(w http.ResponseWriter, r *http.Request) {
		var input Request
		if !body(w, r, &input) {
			return
		}
		state, err := s.latest()
		if err != nil {
			log.Print(err)
			jsonResponse(w, 500, map[string]string{"error": "storage error"})
			return
		}
		prediction, err := p.predict(r.Context(), input, state, m)
		if err != nil {
			jsonResponse(w, 422, map[string]string{"error": err.Error()})
			return
		}
		quality, err := s.quality(s.now(), state)
		if err != nil {
			log.Print(err)
			jsonResponse(w, 500, map[string]string{"error": "storage error"})
			return
		}
		prediction.Quality = &quality
		jsonResponse(w, 200, prediction)
	})
	return mux
}

func serve(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := flags.String("addr", "127.0.0.1:8080", "HTTP listen address")
	db := flags.String("db", "", "SQLite file for live measurements (default pump.db)")
	demoMode := flags.Bool("demo", false, "replay synthetic sensors with 2-minute calibration")
	demoSpeed := flags.Int("demo-speed", 6, "demo replay speed (1 to 20)")
	demoFile := flags.String("demo-file", "", "optional CSV to replace the embedded demo dataset")
	calWindow := flags.Duration("calibration-window", 0, "live calibration interval (new database default 1h)")
	calAlpha := flags.Float64("calibration-alpha", 0, "live weight of the new resistance estimate (new database default 1)")
	staleAfter := flags.Duration("stale-after", 30*time.Second, "sensor age beyond which predictions are marked degraded")
	base := flags.Float64("initial-b", .010, "initial pipe loss coefficient, m/(m³/h)²")
	minFlow := flags.Float64("min-flow", 2, "minimum flow for calibration, m³/h")
	model := flags.String("model-url", "", "optional Python /candidate endpoint")
	p := defaultPump()
	flags.Float64Var(&p.Head0, "head0", p.Head0, "reference shutoff head, m")
	flags.Float64Var(&p.CurveA, "curve-a", p.CurveA, "reference quadratic pump coefficient")
	flags.Float64Var(&p.ValveB, "valve-b", p.ValveB, "fully open valve loss coefficient")
	flags.Float64Var(&p.MaxFlow, "max-flow", p.MaxFlow, "valid pump curve flow range, m³/h")
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, v := range []float64{*base, *minFlow, p.Head0, p.CurveA, p.ValveB, p.MaxFlow} {
		if !validNumber(v) || v <= 0 {
			return errors.New("physical parameters must be positive and finite")
		}
	}
	if *staleAfter < time.Second || *staleAfter > time.Hour || *staleAfter%time.Second != 0 {
		return errors.New("stale-after must be a whole number of seconds between 1s and 1h")
	}
	if *demoMode && (*calWindow != 0 || *calAlpha != 0) {
		return errors.New("demo uses a fixed 2m calibration window and alpha 0.65")
	}
	if *demoSpeed < 1 || *demoSpeed > 20 {
		return errors.New("demo-speed must be between 1 and 20")
	}
	var s *Store
	var err error
	if *demoMode {
		if *db != "" {
			return errors.New("demo uses a temporary database; omit -db")
		}
		if p != defaultPump() {
			return errors.New("the demo CSV assumes the default pump and valve")
		}
		var input io.Reader = strings.NewReader(demoCSV)
		if *demoFile != "" {
			file, openErr := os.Open(*demoFile)
			if openErr != nil {
				return openErr
			}
			defer file.Close()
			input = file
		}
		demo, loadErr := loadDemo(input, time.Now().UTC().Add(200*time.Millisecond))
		if loadErr != nil {
			return loadErr
		}
		demo.Speed = *demoSpeed
		s, err = openDemoStore(demo, *base, *minFlow)
	} else {
		if *demoFile != "" {
			return errors.New("-demo-file requires -demo")
		}
		if *db == "" {
			*db = "pump.db"
		}
		s, err = openStore(*db, time.Now().UTC(), *base, *minFlow)
	}
	if err != nil {
		return err
	}
	defer s.db.Close()
	s.staleAfter = *staleAfter
	if s.initial != *base || s.minFlow != *minFlow {
		return errors.New("calibration settings differ from the database; use the original flags or a new database")
	}
	if s.demo == nil {
		if err = s.configureLive(time.Now().UTC(), *calWindow, *calAlpha); err != nil {
			return err
		}
		log.Printf("live calibration window=%s alpha=%g", s.window, s.alpha)
	}
	if err = s.advance(s.now()); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: *addr, Handler: handler(s, p, modelClient(*model), os.Getenv("PUMP_INGEST_TOKEN")), ReadTimeout: 5 * time.Second, ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if s.demo == nil {
			runCalibration(ctx, s)
		}
	}()
	var replayDone chan struct{}
	if s.demo != nil {
		replayDone = make(chan struct{})
		go func() {
			defer close(replayDone)
			s.replay(ctx)
		}()
		log.Printf("demo: %d records; calibration every %s; replay speed %dx", len(s.demo.Rows), s.window, s.demo.Speed)
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Printf("listening on http://%s", *addr)
	err = server.ListenAndServe()
	stop()
	<-done
	if replayDone != nil {
		<-replayDone
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func runCalibration(ctx context.Context, store *Store) {
	for ctx.Err() == nil {
		next, err := store.nextWindow()
		if err == nil {
			if store.demo != nil && next.After(store.demo.end()) {
				return
			}
			if !waitUntil(ctx, next) {
				return
			}
			err = store.advance(time.Now().UTC())
		}
		if err != nil {
			log.Printf("calibration retry: %v", err)
			if !waitUntil(ctx, time.Now().Add(5*time.Second)) {
				return
			}
		}
	}
}

func waitUntil(ctx context.Context, instant time.Time) bool {
	timer := time.NewTimer(time.Until(instant))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: pump-edge {serve|simulate|evaluate-drift|whut}")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "simulate":
		err = simulate(os.Args[2:])
	case "evaluate-drift":
		err = evaluateDrift(os.Args[2:])
	case "whut":
		err = inspectWHUT(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatal(err)
	}
}
