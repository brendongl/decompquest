package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUpdateActivityGate(t *testing.T) {
	updateMu.Lock()
	oldState, oldActivities := updateState, updateActivities
	updateState = desktopUpdateStatus{}
	updateActivities = 0
	updateMu.Unlock()
	defer func() { updateMu.Lock(); updateState, updateActivities = oldState, oldActivities; updateMu.Unlock() }()
	if !beginUpdateActivity() {
		t.Fatal("normal work rejected")
	}
	updateMu.Lock()
	if updateActivities != 1 {
		t.Fatal("activity not registered")
	}
	updateState.Installing = true
	updateMu.Unlock()
	if beginUpdateActivity() || updateStartAllowed() {
		t.Fatal("work started during install")
	}
	endUpdateActivity()
	updateMu.Lock()
	n := updateActivities
	updateMu.Unlock()
	if n != 0 {
		t.Fatal("activity did not finish")
	}
}

func TestUpdateInstallRemoteRejected(t *testing.T) {
	posts := map[string]http.HandlerFunc{}
	registerUpdateRoutes(func(string, func(http.ResponseWriter, *http.Request)) {}, func(path string, local bool, h func(http.ResponseWriter, *http.Request)) {
		if !local {
			t.Fatalf("update route %s allows untrusted configuration", path)
		}
		posts[path] = h
	})
	r := httptest.NewRequest(http.MethodPost, "http://example.invalid/api/update/install", nil)
	w := httptest.NewRecorder()
	posts["/api/update/install"](w, r)
	if w.Code != 403 {
		t.Fatalf("remote install status=%d", w.Code)
	}
}
