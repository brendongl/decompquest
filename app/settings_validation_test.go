package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsRejectDisabledCapsAndMalformedTypes(t *testing.T) {
	isolateShift(t)
	cfg.MoneyCap, cfg.DiskGB = 5, 20
	for _, body := range []string{`{"moneyCap":0}`, `{"moneyCap":-1}`, `{"moneyCap":null}`, `{"diskGB":0}`, `{"diskGB":-1}`, `{"diskGB":null}`, `{"diskGB":"20"}`, `{"cpuPct":"oops"}`} {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(body))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		if w.Code != 400 || getConfig().MoneyCap != 5 || getConfig().DiskGB != 20 {
			t.Fatalf("invalid settings accepted or state changed: %s -> %d", body, w.Code)
		}
	}
}

func TestInvalidSavedAPICapCannotRun(t *testing.T) {
	isolateShift(t)
	cfg.SetupDone, cfg.ShiftActive, cfg.Provider = true, true, "api"
	for _, cap := range []float64{0, -1} {
		cfg.MoneyCap = cap
		if !strings.Contains(canWork(), "spending cap") || !strings.Contains(stopReason(), "spending cap") {
			t.Fatalf("invalid saved cap can start or continue API work: %v", cap)
		}
	}
}

func TestWorkerSettingsAndPaidAPILimit(t *testing.T) {
	isolateShift(t)
	cfg.Provider = "codex"
	if ddWorkers() != 1 {
		t.Fatal("unset worker count must default to one")
	}
	save := func(value string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(`{"workers":`+value+`}`))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		return w.Code
	}
	if save("1") != 200 || getConfig().Workers != 1 || save("16") != 200 || ddWorkers() != 16 {
		t.Fatal("worker count endpoints did not save")
	}
	for _, value := range []string{"0", "17", "1.5", "null"} {
		if save(value) != 400 || getConfig().Workers != 16 {
			t.Fatalf("invalid worker count %s accepted or changed settings", value)
		}
	}
	cfg.Provider = "api"
	if ddWorkers() != 1 {
		t.Fatal("paid API must still run one session at a time")
	}
}
