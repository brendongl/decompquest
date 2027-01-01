package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCanConfigureSeparatesLANFromInternet(t *testing.T) {
	cfgMu.Lock()
	originalCfg := cfg
	cfg = Config{LinkSecret: "test-control-key"}
	cfgMu.Unlock()
	originalListenAll := listenAll
	listenAll = true
	t.Cleanup(func() {
		cfgMu.Lock()
		cfg = originalCfg
		cfgMu.Unlock()
		listenAll = originalListenAll
	})

	request := func(host string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/state", nil)
		r.Host = host
		return r
	}

	loopback := request("127.0.0.1:6420")
	loopback.RemoteAddr = "127.0.0.1:45678"
	if !canConfigure(loopback) {
		t.Fatal("loopback owner should be able to configure")
	}
	lan := request("192.0.2.10:6420")
	lan.Header.Set("X-SC-Key", "test-control-key")
	if !canConfigure(lan) {
		t.Fatal("keyed direct-LAN owner should be able to configure a listen-all Docker app")
	}
	withoutKey := request("192.0.2.10:6420")
	if canConfigure(withoutKey) {
		t.Fatal("unkeyed LAN viewer must not be able to configure")
	}
	internet := request("sparecycles.example:443")
	internet.Header.Set("X-SC-Key", "test-control-key")
	internet.Header.Set("X-SC-Remote", "1")
	if canConfigure(internet) {
		t.Fatal("internet viewer must not be able to configure even with the control key")
	}
	// When dashboard state is unavailable, ping decides who sees Pause.
	mux := newMux()
	for req, want := range map[*http.Request]bool{loopback: true, lan: true, withoutKey: false, internet: true} {
		req.URL.Path = "/api/ping"
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var ping map[string]any
		if json.Unmarshal(w.Body.Bytes(), &ping) != nil || ping["canControl"] != want || len(ping) != 3 {
			t.Fatalf("unexpected fallback controls for %s: %s", req.Host, w.Body)
		}
	}
}

func TestForgedLoopbackHostDoesNotGrantNetworkControls(t *testing.T) {
	isolateShift(t)
	oldListen := listenAll
	listenAll = true
	t.Cleanup(func() { listenAll = oldListen })
	cfg.LinkSecret = "fixture-control-key"
	for _, peer := range []string{"192.0.2.25:45678", "198.51.100.5:45678", "[2001:db8::1]:45678", "invalid"} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:6420/api/state", nil)
		r.RemoteAddr = peer
		if canControl(r) || canConfigure(r) {
			t.Fatalf("forged localhost host granted control to peer %s", peer)
		}
		r.Header.Set("X-SC-Key", cfg.LinkSecret)
		if !canConfigure(r) {
			t.Fatal("explicit keyed LAN owner rejected")
		}
	}
	cfg.LinkSecret = ""
	r := httptest.NewRequest(http.MethodGet, "http://192.0.2.10/api/state", nil)
	if canControl(r) {
		t.Fatal("empty control key must fail closed")
	}
}

func TestFreshInstallStatsAreOptIn(t *testing.T) {
	if defaultConfig().StatsOptIn {
		t.Fatal("fresh installs must not opt in to statistics")
	}
}

func TestSendStatsRequiresSetupAndOptIn(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfgMu.Lock()
	originalCfg := cfg
	cfgMu.Unlock()
	stMu.Lock()
	originalState := st
	st = State{}
	stMu.Unlock()
	t.Cleanup(func() {
		cfgMu.Lock()
		cfg = originalCfg
		cfgMu.Unlock()
		stMu.Lock()
		st = originalState
		stMu.Unlock()
	})

	set := func(setup, optIn bool) {
		cfgMu.Lock()
		cfg = Config{SetupDone: setup, StatsOptIn: optIn, RelayURL: srv.URL}
		cfgMu.Unlock()
	}
	originalService := serviceURL
	serviceURL = srv.URL
	t.Cleanup(func() { serviceURL = originalService })

	set(false, true)
	sendStats()
	set(true, false)
	sendStats()
	if got := requests.Load(); got != 0 {
		t.Fatalf("sent %d request(s) before both setup and opt-in", got)
	}

	set(true, true)
	sendStats()
	if got := requests.Load(); got != 1 {
		t.Fatalf("sent %d request(s), want one after setup and opt-in", got)
	}
}

func TestDisableHandInBlocksDirectSubmission(t *testing.T) {
	original := disableHandIn
	disableHandIn = true
	t.Cleanup(func() { disableHandIn = original })
	if err := handIn(Project{ID: "fsa"}, nil); err == nil || err.Error() != "hand-in disabled: verified work stays local" {
		t.Fatalf("handIn returned %v; expected explicit disabled error", err)
	}
}

func TestPreviewDefaultsStayLocal(t *testing.T) {
	c := defaultConfig()
	if c.RemoteMode != "off" || c.RelayURL != "" {
		t.Fatalf("preview defaults remoteMode=%q relayURL=%q, want off and empty", c.RemoteMode, c.RelayURL)
	}
}

func TestStopShiftClearsDeadlineButKeepsDuration(t *testing.T) {
	originalDataDir := dataDir
	originalListenAll := listenAll
	cfgMu.Lock()
	originalCfg := cfg
	cfg = Config{ShiftActive: true, ShiftHours: 0.5}
	cfgMu.Unlock()
	stMu.Lock()
	originalState := st
	originalLives := lives
	st = State{ShiftEnd: time.Now().Add(30 * time.Minute)}
	lives = map[string]*Live{}
	stMu.Unlock()
	dataDir = t.TempDir()
	t.Cleanup(func() {
		dataDir = originalDataDir
		listenAll = originalListenAll
		cfgMu.Lock()
		cfg = originalCfg
		cfgMu.Unlock()
		stMu.Lock()
		st = originalState
		lives = originalLives
		stMu.Unlock()
	})

	stopShift("test")
	got := getConfig()
	if got.ShiftActive {
		t.Fatal("stopShift left shift active")
	}
	if got.ShiftHours != 0.5 {
		t.Fatalf("stopShift changed saved duration to %v", got.ShiftHours)
	}
	stMu.Lock()
	defer stMu.Unlock()
	if !st.ShiftEnd.IsZero() {
		t.Fatalf("stopShift left deadline %v", st.ShiftEnd)
	}
}
