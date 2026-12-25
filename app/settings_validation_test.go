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

func TestWindowsWorkFolderNeedsPlainLetters(t *testing.T) {
	for dir, want := range map[string]bool{`C:\Users\Jo Smith\SpareCycles`: true, `C:\Users\José\SpareCycles`: false, `D:\Đồ chơi`: false} {
		if got := workDirUsable("windows", dir); got != want {
			t.Errorf("%s: %v", dir, got)
		}
		if !workDirUsable("linux", dir) {
			t.Errorf("%s refused on Linux", dir)
		}
	}
}
