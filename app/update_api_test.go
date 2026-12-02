package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDockerUpdateStatusPreservesOutcome(t *testing.T) {
	for _, message := range []string{"Could not reach the update server. Your app is unchanged; try again later.", "No newer signed update was found for this release channel. Your app is unchanged."} {
		s := formatUpdateStatus(desktopUpdateStatus{Message: message}, true, true)
		if !strings.Contains(s.Message, message) {
			t.Fatalf("Docker hid update outcome: %q", s.Message)
		}
	}
	if s := formatUpdateStatus(desktopUpdateStatus{}, false, true); !strings.Contains(s.Message, "not configured") {
		t.Fatalf("missing trust root concealed: %q", s.Message)
	}
	s := formatUpdateStatus(desktopUpdateStatus{Available: true, Version: "v1.2.3", Message: "Pause your shift, then install and restart."}, true, true)
	if strings.Contains(s.Message, "install and restart") || !strings.Contains(s.Message, "Docker manager") || !strings.Contains(s.Message, "update is available") {
		t.Fatalf("incorrect Docker update action: %q", s.Message)
	}
}

func TestDockerLimitsNeverPromiseUnconfiguredCaps(t *testing.T) {
	t.Setenv("SPARECYCLES_CONTAINER", "1")
	s := limitMethod()
	if strings.Contains(s, "hard cap enforced") || !strings.Contains(s, "must be set in Docker") {
		t.Fatalf("misleading Docker enforcement claim: %q", s)
	}
}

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
