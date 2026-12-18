package main

import (
	_ "embed"
	"encoding/csv"
	"log"
	"net/http"
	"strings"
)

//go:embed artifacts/benchmark.csv
var benchmarkCSV string

func registerBenchmark(mux *http.ServeMux) {
	mux.HandleFunc("GET /benchmark.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="benchmark.csv"`)
		_, _ = w.Write([]byte(benchmarkCSV))
	})
	mux.HandleFunc("GET /benchmark", func(w http.ResponseWriter, r *http.Request) {
		rows, err := csv.NewReader(strings.NewReader(benchmarkCSV)).ReadAll()
		if err != nil || len(rows) < 2 {
			log.Printf("invalid benchmark.csv: %v", err)
			jsonResponse(w, http.StatusInternalServerError, map[string]string{"error": "benchmark data unavailable"})
			return
		}
		report := make([]map[string]string, 0, len(rows)-1)
		for _, row := range rows[1:] {
			fields := make(map[string]string, len(row))
			for i, value := range row {
				fields[rows[0][i]] = value
			}
			report = append(report, fields)
		}
		jsonResponse(w, http.StatusOK, report)
	})
}
