package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mapTestFn struct {
	unit, name string
	size       int
	match      float64
}

func mapTestReport(fns []mapTestFn) []byte {
	type fn map[string]any
	units, order := map[string][]fn{}, []string{}
	for _, f := range fns {
		if units[f.unit] == nil {
			order = append(order, f.unit)
		}
		units[f.unit] = append(units[f.unit], fn{"name": f.name, "size": fmt.Sprint(f.size), "fuzzy_match_percent": f.match,
			"metadata": map[string]string{"demangled_name": f.name + "(int)"}})
	}
	var out []any
	for _, u := range order {
		out = append(out, map[string]any{"name": u, "metadata": map[string]string{"source_path": "src/" + u + ".cpp"}, "functions": units[u]})
	}
	b, _ := json.Marshal(map[string]any{"measures": map[string]any{"total_code": "1", "matched_code": "1"}, "units": out})
	return b
}

// mapSetup selects one ordinary project, points the public site at a test server and returns the report path.
func mapSetup(t *testing.T, public http.HandlerFunc) (Project, string) {
	t.Helper()
	isolateShift(t)
	if public == nil {
		public = http.NotFound
	}
	srv := httptest.NewServer(public)
	projMu.Lock()
	oldProjects, oldMaps, oldBase := projects, maps, mapPublicBase
	projects = []Project{{ID: "demo", Game: "Demo", Repo: "someone/demo", Version: "GAME01", Report: "build/GAME01/report.json"},
		{ID: "other", Game: "Other", Repo: "someone/other", Version: "GAME02", Report: "build/GAME02/report.json"}}
	projMu.Unlock()
	maps, mapPublicBase = &mapStore{entries: map[string]*mapEntry{}}, srv.URL+"/"
	cfg.Projects = []ProjectChoice{{ID: "demo", Enabled: true}}
	cfg.LinkSecret = "test-control-key"
	t.Cleanup(func() {
		mapSettle(t, "demo")
		srv.Close()
		projMu.Lock()
		projects = oldProjects
		projMu.Unlock()
		maps, mapPublicBase = oldMaps, oldBase
	})
	p, _ := projectByID("demo")
	return p, filepath.Join(verifyDir("demo"), "build", "GAME01", "report.json")
}

func mapSettle(t *testing.T, id string) {
	t.Helper()
	for i := 0; i < 500; i++ {
		maps.mu.Lock()
		busy := maps.entry(id).loading
		maps.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the map never finished loading")
}

func mapPut(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mapGet(t *testing.T, path string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "http://127.0.0.1:6420"+path, nil)
	r.RemoteAddr = "127.0.0.1:50000"
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	newMux().ServeHTTP(w, r)
	return w
}

func mapPoll(t *testing.T, query string) mapView {
	t.Helper()
	mapGet(t, "/api/map?p="+query, nil)
	mapSettle(t, "demo")
	var got struct{ Maps []mapView }
	if err := json.Unmarshal(mapGet(t, "/api/map?p="+query, nil).Body.Bytes(), &got); err != nil || len(got.Maps) != 1 {
		t.Fatalf("maps = %+v, %v", got, err)
	}
	return got.Maps[0]
}

func TestMapSendsSmallUpdatesAsPiecesMatch(t *testing.T) {
	_, report := mapSetup(t, nil)
	fns := []mapTestFn{{"game/Enemy/boss", "a", 400, 100}, {"game/Enemy/boss", "b", 200, 99.99}, {"game/main", "c", 100, 0}, {"game/auto_1_text", "d", 50, 0.2}}
	mapPut(t, report, mapTestReport(fns))
	v := mapPoll(t, "demo")
	if v.State != "ready" || v.Source != "build" {
		t.Fatalf("view = %+v", v)
	}
	m := maps.current("demo")
	at := func(k string) int { return int(m.match[m.index[k]]) }
	if at("game/Enemy/boss|a") != 100 || at("game/Enemy/boss|b") != 99 || at("game/main|c") != 0 || at("game/auto_1_text|d") != 1 {
		t.Fatalf("only a full match may look finished: %v", m.match)
	}
	if got := strings.Join(m.folders, ","); got != "Enemy,Main files,"+mapUnsorted {
		t.Fatalf("folders = %q", got)
	}

	// The next clean build has one more match: the browser gets that one square, not the whole map.
	fns[1].match = 100
	mapPut(t, report, mapTestReport(fns))
	version := v.Layout + "-" + v.Rev
	live.Project, live.Mode = "demo", "verifying"
	if same := mapPoll(t, "demo:"+version); same.Rev != v.Rev {
		t.Fatal("a report written while a candidate is being checked must not be shown")
	}
	live.Mode = "working"
	next := mapPoll(t, "demo:"+version)
	if next.Layout != v.Layout || next.Rev == v.Rev || len(next.Changes) != 1 || next.Changes[0] != [2]int{m.index["game/Enemy/boss|b"], 100} {
		t.Fatalf("update = %+v", next)
	}
}

func TestMapMarksTheUsersPieces(t *testing.T) {
	_, report := mapSetup(t, nil)
	mapPut(t, report, mapTestReport([]mapTestFn{{"u", "ready", 10, 100}, {"u", "sent", 9, 0}, {"u", "accepted", 8, 0}, {"u", "working", 7, 0}, {"u", "tried", 6, 100}, {"u", "theirs", 5, 100}}))
	for _, s := range []string{"ready", "sent", "accepted", "working"} {
		st.Pieces = append(st.Pieces, &Piece{Project: "demo", Unit: "u", Function: s, Status: s, GainPct: 1, Title: "T"})
	}
	st.Pieces = append(st.Pieces, &Piece{Project: "demo", Unit: "u", Function: "tried", Status: "tricky", StartMatch: 20, BestMatch: 60},
		&Piece{Project: "demo", Unit: "gone", Function: "gone", Status: "accepted", GainPct: 1}, &Piece{Project: "other", Unit: "u", Function: "theirs", Status: "ready"})
	v := mapPoll(t, "demo")
	if v.Mine != (mapMine{Rebuilt: 4, Sent: 1, Accepted: 2, Pct: 4}) {
		t.Fatalf("mine = %+v", v.Mine)
	}
	var got []string
	for _, k := range v.Pieces {
		got = append(got, k.State)
	}
	if strings.Join(got, ",") != "rebuilt,sent,accepted,working,tried" {
		t.Fatalf("pieces = %v", got)
	}
	if m := maps.current("demo"); m.match[m.index["u|tried"]] != 20 {
		t.Fatal("a piece whose check said no must not look finished")
	}
}

func TestMapUsesPublishedReportBeforeFirstBuild(t *testing.T) {
	hits := 0
	_, report := mapSetup(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/someone/demo/GAME01.json" || r.URL.Query().Get("mode") != "report" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(mapTestReport([]mapTestFn{{"u", "a", 10, 100}}))
	})
	if v := mapPoll(t, "demo"); v.State != "ready" || v.Source != "public" {
		t.Fatalf("view = %+v", v)
	}
	mapPoll(t, "demo")
	if hits != 1 {
		t.Fatalf("the published report was downloaded %d times", hits)
	}
	mapPut(t, report, mapTestReport([]mapTestFn{{"u", "a", 10, 100}, {"u", "b", 10, 0}}))
	if v := mapPoll(t, "demo"); v.Source != "build" {
		t.Fatalf("our own build must take over: %+v", v)
	}
}

func TestMapSaysPlainlyWhenThereIsNone(t *testing.T) {
	mapSetup(t, nil)
	if v := mapPoll(t, "demo"); v.State != "none" || !strings.Contains(v.Note, "after the first build") || v.Pieces == nil {
		t.Fatalf("view = %+v", v)
	}
	if w := mapGet(t, "/api/map/data?p=demo", nil); w.Code != 404 || !strings.Contains(w.Body.String(), "first build") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestMapWatchersGetNamesOnlyAndNoOtherGames(t *testing.T) {
	_, report := mapSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "other") {
			t.Error("a watcher made the app download a map the user did not pick")
		}
		http.NotFound(w, r)
	})
	mapPut(t, report, mapTestReport([]mapTestFn{{"game/Secret/inner/part", "Thing::doIt", 10, 50}, {"game/x/y", "b", 10, 0}}))
	st.Pieces = []*Piece{{Project: "demo", Unit: "game/x/y", Source: "src/game/x/y.cpp", Function: "b", Status: "working", Title: "T", Note: "private note"}}
	mapPoll(t, "demo")
	watcher := map[string]string{"X-SC-Remote": "1", "Accept-Encoding": "gzip"}
	for _, path := range []string{"/api/map?p=demo,other", "/api/map/data?p=demo", "/api/map/names?p=demo"} {
		w := mapGet(t, path, watcher)
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Content-Encoding") != "" || !json.Valid([]byte(body)) {
			t.Fatalf("%s: %d %q, the online link needs plain JSON", path, w.Code, w.Header().Get("Content-Encoding"))
		}
		for _, leak := range []string{dataDir, "src/", ".cpp", "inner/", "Secret/", "someone/", "private note", "doIt(int)", `"other"`} {
			if strings.Contains(body, leak) {
				t.Errorf("%s shows %q to a watcher", path, leak)
			}
		}
	}
	if w := mapGet(t, "/api/map/data?p=other", watcher); w.Code != 404 {
		t.Fatalf("unpicked game: %d", w.Code)
	}
	if w := mapGet(t, "/api/map/names?p=demo", nil); !strings.Contains(w.Body.String(), "doIt(int)") {
		t.Fatal("the owner should see the code name")
	}
}

func TestMapReadsDecompdecompSaves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decompdecomp.json")
	mapPut(t, path, []byte(`{"layout":[{"name":"f1","vram":1048576,"size":40},{"name":"f2","vram":1048616,"size":8},{"name":"f3","vram":1179648,"size":12},{"name":"aside","vram":1179700,"size":99},{"name":"ovl_f1","vram":1048616,"size":16}],
	 "functions":{"f1":{"vram":1048576,"matched_by":"x"},"ovl_f1":{"vram":1048616,"best_score":200}},"set_aside":[{"vram":1179700}]}`))
	m, err := ddMap(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.sizes) != 3 || len(m.units) != 2 || m.match[m.index["|f1"]] != 100 || m.match[m.index["|ovl_f1"]] != mapPartly || m.match[m.index["|f3"]] != 0 {
		t.Fatalf("map = %+v", m)
	}
}

func TestBigMapStaysSmallOnTheWire(t *testing.T) {
	_, report := mapSetup(t, nil)
	var fns []mapTestFn
	for i := 0; i < 20000; i++ {
		fns = append(fns, mapTestFn{fmt.Sprintf("game/f%d/u%d", i%17, i/25), fmt.Sprintf("fn%d", i), 4 + i*37%4000, float64(i * 7 % 140)})
	}
	mapPut(t, report, mapTestReport(fns))
	v := mapPoll(t, "demo")
	version := v.Layout + "-" + v.Rev
	first := mapGet(t, "/api/map/data?p=demo", map[string]string{"Accept-Encoding": "gzip"})
	if first.Header().Get("Content-Encoding") != "gzip" || first.Body.Len() > 200<<10 {
		t.Fatalf("first download is %d bytes", first.Body.Len())
	}
	z, err := gzip.NewReader(first.Body)
	if err != nil {
		t.Fatal(err)
	}
	var data struct{ Sizes, Match []int }
	if err := json.NewDecoder(z).Decode(&data); err != nil || len(data.Sizes) != 20000 || len(data.Match) != 20000 {
		t.Fatalf("%d squares, %v", len(data.Sizes), err)
	}
	if poll := mapGet(t, "/api/map?p=demo:"+version, nil); poll.Body.Len() > 1024 {
		t.Fatalf("a poll with nothing new is %d bytes", poll.Body.Len())
	}
	if again := mapGet(t, "/api/map/data?p=demo", map[string]string{"If-None-Match": first.Header().Get("ETag")}); again.Code != 304 || again.Body.Len() != 0 {
		t.Fatalf("unchanged map: %d, %d bytes", again.Code, again.Body.Len())
	}
}

func TestMapAsksNobodyBeforeTheNoticeIsAccepted(t *testing.T) {
	hits := 0
	mapSetup(t, func(w http.ResponseWriter, r *http.Request) { hits++; http.NotFound(w, r) })
	cfg.ConsentAt = ""
	mapPoll(t, "demo")
	if hits != 0 {
		t.Fatalf("decomp.dev was contacted %d times before the first-shift notice was accepted", hits)
	}
	cfg.ConsentAt = "2026-01-01T00:00:00Z"
	mapPoll(t, "demo")
	if hits != 1 {
		t.Fatalf("after accepting, the published report was asked for %d times", hits)
	}
}
