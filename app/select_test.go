package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Adding a second game used to switch a paused game back on.
func TestAddingAGameKeepsAPausedOnePaused(t *testing.T) {
	isolateShift(t)
	var ids []string
	for _, p := range allProjects() {
		if projectAvailable(p) && len(ids) < 2 {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) < 2 {
		t.Skip("needs two games that work")
	}
	withConfig(func(c *Config) { c.Projects = []ProjectChoice{{ID: ids[0], GameOK: true, GameFile: "a.iso"}} })
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/projects/select", strings.NewReader(`{"ids":["`+ids[0]+`","`+ids[1]+`"]}`))
	r.Header.Set("X-SC", "1")
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	got := getConfig().Projects
	if w.Code != 200 || len(got) != 2 {
		t.Fatalf("select: %d %+v", w.Code, got)
	}
	if got[0].Enabled || !got[0].GameOK || !got[1].Enabled {
		t.Fatalf("the paused game must stay paused and the new one be on: %+v", got)
	}
}
