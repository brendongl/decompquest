package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuotaRouteRejectsUnsupportedProviderWithoutStartingProcess(t *testing.T) {
	isolateShift(t)
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/usage/refresh", strings.NewReader(`{}`))
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Unknown usage is not zero") {
		t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
	}
}

func TestImportBlocksWorkFolderChangeButAllowsSameFolderSettings(t *testing.T) {
	isolateShift(t)
	if !beginUpdateActivity() {
		t.Fatal("activity blocked")
	}
	defer endUpdateActivity()
	post := func(body string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(body))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		newMux().ServeHTTP(w, r)
		return w.Code
	}
	if got := post(`{"workDir":"/not-a-real-library"}`); got != 409 {
		t.Fatalf("active import folder switch: %d", got)
	}
	if got := post(`{"timeFormat":"12h"}`); got != 200 {
		t.Fatalf("unrelated preference blocked: %d", got)
	}
}
