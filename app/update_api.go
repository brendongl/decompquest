package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"sync"
	"time"
)

type desktopUpdateStatus struct {
	Configured bool      `json:"configured"`
	Checking   bool      `json:"checking"`
	Available  bool      `json:"available"`
	Installing bool      `json:"installing"`
	Docker     bool      `json:"docker"`
	Version    string    `json:"version,omitempty"`
	Message    string    `json:"message"`
	Recovery   string    `json:"recovery,omitempty"`
	CheckedAt  time.Time `json:"checkedAt,omitempty"`
}

var updateMu sync.Mutex
var updateState desktopUpdateStatus
var updateActivities int

// Every operation that starts workers/imports must acquire this short gate and
// retain its activity reference until it finishes. Installation reserves the
// same gate, so "paused" and "no live work" cannot race a new operation.
func beginUpdateActivity() bool {
	updateMu.Lock()
	defer updateMu.Unlock()
	if updateState.Installing {
		return false
	}
	updateActivities++
	return true
}
func endUpdateActivity() {
	updateMu.Lock()
	defer updateMu.Unlock()
	if updateActivities > 0 {
		updateActivities--
	}
}
func updateStartAllowed() bool {
	updateMu.Lock()
	defer updateMu.Unlock()
	return !updateState.Installing
}

func updateConfigured() bool {
	k, err := base64.StdEncoding.DecodeString(updatePublicKey)
	return err == nil && len(k) == 32 && storeBuild != "true"
}
func updateContainer() bool { _, err := os.Stat("/.dockerenv"); return err == nil }
func updateStatus() desktopUpdateStatus {
	updateMu.Lock()
	defer updateMu.Unlock()
	return formatUpdateStatus(updateState, updateConfigured(), updateContainer())
}

func formatUpdateStatus(s desktopUpdateStatus, configured, docker bool) desktopUpdateStatus {
	s.Configured = configured
	s.Docker = docker
	if s.Message == "" {
		if storeBuild == "true" {
			s.Message = "The Microsoft Store keeps this copy up to date."
		} else if !s.Configured {
			s.Message = "Automatic updates are not configured in this build. Your app and work are unchanged."
		} else {
			s.Message = "Updates have not been checked yet."
		}
	}
	if s.Docker {
		if s.Available {
			s.Message = "A signed update is available."
		}
		s.Message += " Container updates are installed through your Docker manager; DecompQuest never controls Docker itself."
	}
	return s
}

// Called once at normal startup. A bounded request, not a background poll loop.
func checkDesktopUpdate() {
	updateMu.Lock()
	if updateState.Checking || updateState.Installing {
		updateMu.Unlock()
		return
	}
	updateState.Checking = true
	updateMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, m, err := downloadUpdateEnvelope(ctx)
	updateMu.Lock()
	defer updateMu.Unlock()
	updateState.Checking = false
	updateState.CheckedAt = time.Now()
	updateState.Available = false
	if err != nil {
		updateState.Message = err.Error()
		return
	}
	if !updateContainer() {
		if _, err := platformUpdateAsset(m); err != nil {
			updateState.Message = err.Error()
			return
		}
	}
	updateState.Available = true
	updateState.Version = m.Version
	updateState.Message = "An update is available. Pause your shift, then install and restart. Your settings and game files stay on this computer."
}

func registerUpdateRoutes(get func(string, func(http.ResponseWriter, *http.Request)), post func(string, bool, func(http.ResponseWriter, *http.Request))) {
	get("/api/update", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, updateStatus()) })
	post("/api/update/check", true, func(w http.ResponseWriter, r *http.Request) {
		go checkDesktopUpdate()
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/update/install", true, func(w http.ResponseWriter, r *http.Request) {
		// Installation is strictly on the host, not the broader keyed LAN setup
		// permission. Docker remains notification-only.
		if isRemote(r) {
			httpErr(w, 403, "Install updates from the computer running DecompQuest, not a remote link.")
			return
		}
		if updateContainer() {
			httpErr(w, 409, "Use your Docker manager to update this container. Your data volume keeps your settings and work.")
			return
		}
		updateMu.Lock()
		if updateState.Installing || updateActivities > 0 || getConfig().ShiftActive {
			updateMu.Unlock()
			httpErr(w, 409, "Pause your shift and wait for active builds, file checks and folder scans to finish before updating. Nothing was changed.")
			return
		}
		updateState.Installing = true
		updateMu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		if err := prepareDesktopUpdate(ctx, true); err != nil {
			updateMu.Lock()
			updateState.Installing = false
			updateState.Message = err.Error()
			updateMu.Unlock()
			httpErr(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": "Update verified. DecompQuest is restarting; this page will reconnect."})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// The independent helper survives this process. No active work is
		// allowed past the installation gate, and normal paused state is saved.
		go func() { time.Sleep(400 * time.Millisecond); os.Exit(0) }()
	})
}
