package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderChangeWaitsForPoolShutdown(t *testing.T) {
	isolateShift(t)
	cfg.Provider, cfg.ShiftActive, cfg.Workers = "codex", true, 4
	post := func(body string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(body))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		return w.Code
	}
	switchProvider := `{"provider":"api","workers":16}`
	if post(switchProvider) != 409 || getConfig().Provider != "codex" {
		t.Fatal("the provider changed during shift setup")
	}
	func() {
		aiCtx, workers := beginDDPool(context.Background())
		defer endDDPool()
		if workers != 4 || post(switchProvider) != 409 || getConfig().Provider != "codex" || getConfig().Workers != 4 {
			t.Fatal("a running pool allowed a paid provider or applied a partial settings change")
		}
		if post(`{"provider":"codex","workers":2}`) != 200 || getConfig().Workers != 2 || live.PoolSize != 4 {
			t.Fatal("saving preferences for the next pool changed the running pool")
		}
		noteUsage(getConfig(), &Piece{}, RunResult{WeeklyPct: 70})
		if aiCtx.Err() != nil || post(`{"reservePct":30}`) != 200 || aiCtx.Err() == nil {
			t.Fatal("raising the reserve to current usage did not stop the running sessions")
		}
		stopShift("Paused")
		if post(switchProvider) != 409 || getConfig().Provider != "codex" {
			t.Fatal("provider changed while paused workers were still shutting down")
		}
	}()
	if post(switchProvider) != 200 || getConfig().Provider != "api" || ddWorkers() != 1 {
		t.Fatal("switching after shutdown must start paid work with one worker")
	}
}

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
	cfg.Provider, cfg.Workers = "codex", 32
	if got := ddWorkers(); got != 16 {
		t.Fatalf("saved count of 32 yielded %d workers, want 16", got)
	}
}
