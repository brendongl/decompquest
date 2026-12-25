package main

import (
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// mapSite is the address printed on share cards. Change it here when the project gets its own domain.
const mapSite = "brendongl.github.io/decompquest"

// maxMapsPerRequest bounds one status poll; nobody has more games on one screen.
const maxMapsPerRequest = 24

type mapView struct {
	ID     string    `json:"id"`
	State  string    `json:"state"` // ready | loading | none
	Note   string    `json:"note,omitempty"`
	Layout string    `json:"layout,omitempty"`
	Rev    string    `json:"rev,omitempty"`
	Source string    `json:"source,omitempty"` // build | public | save
	AsOf   time.Time `json:"asOf"`
	// Changes is present only when the caller's version is one we still remember: [square, percent] pairs.
	Changes [][2]int  `json:"changes,omitempty"`
	Mine    mapMine   `json:"mine"`
	Pieces  []mapMark `json:"pieces"`
}

// selectedMapProject returns a project only if the user picked it, so nobody watching through the online
// link can make this computer download maps for other games.
func selectedMapProject(id string) (Project, bool) {
	for _, ch := range getConfig().Projects {
		if ch.ID == id {
			return projectByID(id)
		}
	}
	return Project{}, false
}

// registerMapRoutes adds the endpoints for the game map and share card.
//
//	GET /api/map?p=<id>:<version>,...  small: versions, what changed, and the user's own pieces
//	GET /api/map/data?p=<id>           the squares (sizes and progress), compressed, with an ETag
//	GET /api/map/names?p=<id>          names for the hover text, fetched once when the big map opens
func registerMapRoutes(get getRoute, _ postRoute) {
	get("/api/map", func(w http.ResponseWriter, r *http.Request) {
		out := []mapView{}
		for _, want := range strings.Split(r.URL.Query().Get("p"), ",") {
			id, rev, _ := strings.Cut(want, ":")
			p, ok := selectedMapProject(id)
			if !ok {
				continue
			}
			if out = append(out, viewMap(p, rev)); len(out) >= maxMapsPerRequest {
				break
			}
		}
		writeJSON(w, map[string]any{"maps": out, "site": mapSite})
	})
	get("/api/map/data", func(w http.ResponseWriter, r *http.Request) {
		m := mapForRequest(w, r)
		if m == nil {
			return
		}
		writeMapJSON(w, r, m.version(), map[string]any{
			"layout": m.layout, "rev": m.rev, "folders": m.folders, "units": m.units, "sizes": m.sizes, "match": intsOf(m.match),
		})
	})
	get("/api/map/names", func(w http.ResponseWriter, r *http.Request) {
		m := mapForRequest(w, r)
		if m == nil {
			return
		}
		body, tag := map[string]any{"layout": m.layout, "names": m.names}, m.layout+"-watch"
		if canControl(r) { // people watching through the link get the plain names only
			body["code"], tag = m.code, m.layout+"-full"
		}
		writeMapJSON(w, r, tag, body)
	})
}

func mapForRequest(w http.ResponseWriter, r *http.Request) *gameMap {
	p, ok := selectedMapProject(r.URL.Query().Get("p"))
	if ok {
		if m := maps.current(p.ID); m != nil {
			return m
		}
	}
	httpErr(w, 404, "There is no map for this game yet. It appears by itself after the first build, so nothing needs fixing.")
	return nil
}

// writeMapJSON answers 304 when the browser already has this version, and compresses the rest. The online
// link relays only the content type, so compressed bytes would arrive unreadable there.
func writeMapJSON(w http.ResponseWriter, r *http.Request, tag string, v any) {
	h, quoted := w.Header(), `"`+tag+`"`
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Vary", "Accept-Encoding, Cookie")
	h.Set("ETag", quoted)
	if match := r.Header.Get("If-None-Match"); match == quoted || match == "W/"+quoted {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json")
	if r.Header.Get("X-SC-Remote") == "1" || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		_ = json.NewEncoder(w).Encode(v)
		return
	}
	h.Set("Content-Encoding", "gzip")
	z := gzip.NewWriter(w)
	_ = json.NewEncoder(z).Encode(v)
	_ = z.Close()
}

// intsOf keeps encoding/json from turning the bytes into base64.
func intsOf(b []uint8) []int {
	out := make([]int, len(b))
	for i, v := range b {
		out[i] = int(v)
	}
	return out
}

func viewMap(p Project, rev string) mapView {
	maps.refresh(p)
	v := mapView{ID: p.ID, State: "none", Pieces: []mapMark{}}
	m, loading, old := maps.look(p.ID, rev)
	v.Mine, v.Pieces = mapPieces(p.ID, m)
	if m == nil {
		v.Note = "The map appears here after the first build of this game."
		if loading {
			v.State, v.Note = "loading", "Drawing the map…"
		}
		return v
	}
	v.State, v.Layout, v.Rev, v.Source, v.AsOf = "ready", m.layout, m.rev, m.source, m.asOf
	if old != nil && rev != m.version() {
		for i, now := range m.match {
			if old[i] != now {
				v.Changes = append(v.Changes, [2]int{i, int(now)})
			}
		}
	}
	return v
}
