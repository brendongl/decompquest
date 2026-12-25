package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/app/demo"
)

func demoCheck(t *testing.T, host, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/demo/check", strings.NewReader(body))
	r.Header.Set("X-SC", "1")
	if key != "" {
		r.Header.Set("X-SC-Key", key)
	}
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	return w
}

func TestDemoRunsForLocalAndKeyedViewersOnlyAndSavesNothing(t *testing.T) {
	isolateShift(t)
	withConfig(func(c *Config) { c.LinkSecret = "fixture-control-key" })
	before := getConfig()

	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/demo", nil))
	var game demo.Game
	if err := json.Unmarshal(w.Body.Bytes(), &game); err != nil || w.Code != 200 || len(game.Pieces) < 8 {
		t.Fatalf("demo did not load: %d %v", w.Code, err)
	}
	for _, viewer := range []struct{ host, key string }{{"127.0.0.1", ""}, {"viewer.example", "fixture-control-key"}} {
		for _, p := range game.Pieces {
			for i, try := range p.Tries {
				body, _ := json.Marshal(map[string]string{"piece": p.ID, "code": try.Code})
				w := demoCheck(t, viewer.host, viewer.key, string(body))
				var res demo.Result
				if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 {
					t.Fatalf("%s: %d %v", p.ID, w.Code, err)
				}
				if res.OK != (i == len(p.Tries)-1) {
					t.Errorf("%s try %d through the app: ok=%v", p.ID, i+1, res.OK)
				}
			}
		}
	}
	if w := demoCheck(t, "viewer.example", "", `{"piece":"hop","code":""}`); w.Code != 403 {
		t.Errorf("a view-only visitor ran the compiler: %d", w.Code)
	}
	if w := demoCheck(t, "127.0.0.1", "", `{"piece":"nope","code":""}`); w.Code != 404 {
		t.Errorf("unknown piece: %d", w.Code)
	}
	if w := demoCheck(t, "127.0.0.1", "", `{"piece":"hop","code":"`+strings.Repeat("x", 1<<20)+`"}`); w.Code != 400 {
		t.Errorf("oversized code: %d", w.Code)
	}
	if !reflect.DeepEqual(before, getConfig()) {
		t.Error("the demo changed the user's settings")
	}
}
