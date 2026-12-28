package main

// The game map: one square per function, sized by code size and coloured by how much of it is rebuilt.
// Squares come from the newest of: the report our own build wrote, the project's decompdecomp save, or
// (before a first build) the report the project publishes on decomp.dev.

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	mapPartly     = 101 // progress was made but the project does not say how much
	mapHistory    = 24  // versions we can still send small updates from
	mapPublicAge  = 12 * time.Hour
	mapPublicWait = 15 * time.Minute // after a failed download
)

// mapPublicBase is where projects publish per-function progress (the same site the catalogue is built from).
var mapPublicBase = "https://decomp.dev/"

type mapUnit struct {
	Folder int    `json:"d"`
	Name   string `json:"n"`
	Count  int    `json:"c"` // how many of the following squares are in this file
}

// gameMap never changes after it is built, so handlers may read it without a lock.
type gameMap struct {
	layout, rev string // which squares there are; how far each one is
	source      string
	asOf        time.Time
	folders     []string
	units       []mapUnit
	sizes       []int
	match       []uint8 // 0-100, or mapPartly
	names, code []string
	index       map[string]int // "unit|function" -> square
}

func (m *gameMap) version() string { return m.layout + "-" + m.rev }

type mapFn struct {
	unit, name, pretty string
	size               int
	match              uint8
}

type mapGroup struct {
	key, folder, name string
	fns               []mapFn
}

// newGameMap orders the squares so the same code always lands in the same place.
func newGameMap(source string, asOf time.Time, groups []mapGroup) *gameMap {
	m := &gameMap{source: source, asOf: asOf, index: map[string]int{}}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].folder != groups[j].folder {
			return groups[i].folder < groups[j].folder
		}
		return groups[i].key < groups[j].key
	})
	layout := fnv.New64a()
	for _, g := range groups {
		sort.Slice(g.fns, func(i, j int) bool {
			if g.fns[i].size != g.fns[j].size {
				return g.fns[i].size > g.fns[j].size
			}
			return g.fns[i].name < g.fns[j].name
		})
		u := mapUnit{Name: g.name}
		for _, f := range g.fns {
			if f.size <= 0 {
				continue
			}
			key := f.unit + "|" + f.name
			if _, dup := m.index[key]; dup {
				continue
			}
			m.index[key] = len(m.sizes)
			m.sizes, m.match = append(m.sizes, f.size), append(m.match, f.match)
			m.names, m.code = append(m.names, plainFunction(f.pretty)), append(m.code, f.pretty)
			fmt.Fprintf(layout, "%s|%d\n", key, f.size)
			u.Count++
		}
		if u.Count == 0 {
			continue
		}
		if len(m.folders) == 0 || m.folders[len(m.folders)-1] != g.folder {
			m.folders = append(m.folders, g.folder)
		}
		u.Folder = len(m.folders) - 1
		m.units = append(m.units, u)
	}
	rev := fnv.New64a()
	_, _ = rev.Write(m.match)
	m.layout, m.rev = fmt.Sprintf("%016x", layout.Sum64()), fmt.Sprintf("%016x", rev.Sum64())
	return m
}

func mapPercent(match float64) uint8 {
	switch {
	case match >= 100:
		return 100
	case match <= 0:
		return 0
	case match < 1:
		return 1
	}
	return uint8(match) // rounds down, so 99.9 never looks finished
}

// plainFunction turns "TMario::doJump(float)" into "TMario doJump".
func plainFunction(pretty string) string {
	return strings.TrimPrefix(friendlyName(pretty), "Working out ")
}

const mapUnsorted = "Not sorted into files yet"

// reportMap groups an objdiff report by the project's own folders and files. Labels carry the last part
// of a name only, never a path.
func reportMap(r *Report, source string, asOf time.Time) *gameMap {
	parts, module, shared := map[string][]string{}, "", true
	for unit := range r.UnitFns {
		s := strings.Split(unit, "/")
		parts[unit] = s
		if module == "" {
			module = s[0]
		}
		shared = shared && len(s) > 1 && s[0] == module
	}
	var groups []mapGroup
	loose := 0
	units := make([]string, 0, len(parts))
	for unit := range parts {
		units = append(units, unit)
	}
	sort.Strings(units)
	for _, unit := range units {
		s := parts[unit]
		if shared {
			s = s[1:] // every unit of a one-program game starts with the same word
		}
		g := mapGroup{key: unit, folder: "Main files", name: s[len(s)-1]}
		if len(s) > 1 {
			g.folder = s[0]
		}
		seen := map[string]bool{}
		for _, k := range r.UnitFns[unit] {
			if seen[k] {
				continue
			}
			seen[k] = true
			f := r.Fns[k]
			g.fns = append(g.fns, mapFn{unit: unit, name: f.Name, pretty: f.Pretty, size: f.Size, match: mapPercent(f.Match)})
		}
		if strings.HasPrefix(g.name, "auto_") {
			loose++
			g.folder, g.name = mapUnsorted, fmt.Sprintf("Block %d", loose)
		}
		groups = append(groups, g)
	}
	return newGameMap(source, asOf, groups)
}

// ddMapArea splits a decompdecomp game, which has no source files, into neighbourhoods of code.
const ddMapArea = 0x10000

func ddMap(path string, asOf time.Time) (*gameMap, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var save struct {
		Functions map[string]struct {
			VRAM      int64    `json:"vram"`
			MatchedBy *string  `json:"matched_by"`
			BestScore *float64 `json:"best_score"`
		} `json:"functions"`
		Layout []struct {
			Name string `json:"name"`
			VRAM int64  `json:"vram"`
			Size int    `json:"size"`
		} `json:"layout"`
		SetAside []struct {
			VRAM int64 `json:"vram"`
		} `json:"set_aside"`
	}
	if err := json.Unmarshal(b, &save); err != nil {
		return nil, err
	}
	if len(save.Layout) == 0 {
		return nil, fmt.Errorf("the project's save lists no functions")
	}
	// The same rule as listed() in dq_dd.py: one function per address, minus what the project set aside.
	aside, at := map[int64]bool{}, map[int64]int{}
	for _, f := range save.SetAside {
		aside[f.VRAM] = true
	}
	for i, f := range save.Layout {
		if !aside[f.VRAM] {
			at[f.VRAM] = i
		}
	}
	areas := map[int64]*mapGroup{}
	for vram, i := range at {
		f := save.Layout[i]
		area := vram / ddMapArea
		g := areas[area]
		if g == nil {
			g = &mapGroup{key: fmt.Sprintf("%012x", area), folder: "Game code"}
			areas[area] = g
		}
		var match uint8
		if info, ok := save.Functions[f.Name]; ok {
			if info.MatchedBy != nil {
				match = 100
			} else if info.BestScore != nil {
				match = mapPartly
			}
		}
		g.fns = append(g.fns, mapFn{name: f.Name, pretty: f.Name, size: f.Size, match: match})
	}
	groups := make([]mapGroup, 0, len(areas))
	for _, g := range areas {
		groups = append(groups, *g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].key < groups[j].key })
	for i := range groups {
		groups[i].name = fmt.Sprintf("Area %d", i+1)
	}
	return newGameMap("save", asOf, groups), nil
}

// ---------- keeping maps ready ----------

type mapEntry struct {
	cur       *gameMap
	key       string // the file, size and time cur came from
	bad       string // a file version that could not be read; not retried until it changes
	loading   bool
	missing   bool // the project publishes no report; the first build will bring the map
	publicTry time.Time
	history   []mapVersion
}

type mapVersion struct {
	id    string
	match []uint8
}

type mapStore struct {
	mu      sync.Mutex
	entries map[string]*mapEntry
}

var maps = &mapStore{entries: map[string]*mapEntry{}}

func (s *mapStore) entry(id string) *mapEntry {
	e := s.entries[id]
	if e == nil {
		e = &mapEntry{}
		s.entries[id] = e
	}
	return e
}

func (s *mapStore) current(id string) *gameMap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entry(id).cur
}

// look returns the current map, plus the squares as they were in the caller's version if we remember it.
func (s *mapStore) look(id, version string) (m *gameMap, loading bool, old []uint8) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(id)
	for _, h := range e.history {
		if e.cur != nil && h.id == version && strings.HasPrefix(version, e.cur.layout+"-") {
			old = h.match
		}
	}
	return e.cur, e.loading && !e.missing, old
}

func (s *mapStore) set(id, key string, m *gameMap) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(id)
	e.cur, e.key = m, key
	for _, h := range e.history {
		if h.id == m.version() {
			return
		}
	}
	e.history = append(e.history, mapVersion{m.version(), m.match})
	if len(e.history) > mapHistory {
		e.history = e.history[len(e.history)-mapHistory:]
	}
}

func mapPublicPath(id string) string { return filepath.Join(dataDir, "maps", id+".json") }

func mapFileKey(path string) (string, time.Time, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", time.Time{}, false
	}
	return fmt.Sprintf("%s|%d|%d", path, info.Size(), info.ModTime().UnixNano()), info.ModTime(), true
}

// refresh starts loading a newer map in the background when there is one. It never blocks the dashboard.
func (s *mapStore) refresh(p Project) {
	stMu.Lock()
	mode := ""
	if l := lives[p.ID]; l != nil {
		mode = l.Mode
	}
	stMu.Unlock()

	path, source := filepath.Join(verifyDir(p.ID), filepath.FromSlash(p.Report)), "build"
	if isDD(p) {
		path, source = filepath.Join(baseDir(p.ID), "decompdecomp.json"), "save"
	}
	key, at, ok := mapFileKey(path)

	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(p.ID)
	if e.loading {
		return
	}
	if ok && key != e.bad {
		// While a candidate is being checked the report can describe work that is about to be turned down.
		// Between the clean build and that check (mode "working") it is exactly the accepted code.
		settled := source == "save" || mode == "working"
		if key == e.key || (!settled && e.cur != nil && e.cur.source == source) {
			return
		}
		e.loading = true
		go s.load(p, path, key, source, at, settled)
		return
	}
	if isDD(p) || (e.cur != nil && e.cur.source != "public") {
		return
	}
	path = mapPublicPath(p.ID)
	key, at, ok = mapFileKey(path)
	// Asking decomp.dev waits until the player has read and accepted the first-shift notice.
	if getConfig().ConsentAt != "" && (!ok || key == e.bad || time.Since(at) > mapPublicAge) && time.Since(e.publicTry) > mapPublicWait {
		e.publicTry, e.loading = time.Now(), true
		go s.download(p, path)
		return
	}
	if ok && key != e.key && key != e.bad {
		e.loading = true
		go s.load(p, path, key, "public", at, true)
	}
}

func (s *mapStore) load(p Project, path, key, source string, at time.Time, settled bool) {
	m, err := loadMap(p, path, source, at, settled)
	if err == nil {
		s.set(p.ID, key, m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entry(p.ID)
	if err != nil {
		e.bad = key
		logf("map for %s: %v", p.ID, err)
	}
	e.loading = false
}

func loadMap(p Project, path, source string, at time.Time, settled bool) (*gameMap, error) {
	if source == "save" {
		return ddMap(path, at)
	}
	dir := verifyDir(p.ID)
	if source == "public" {
		// Read the published file as it is: the extra checks for adapted projects need a local source tree.
		dir, p.Report, p.Repo = filepath.Dir(path), filepath.Base(path), ""
	}
	r, err := readReportIn(p, dir)
	if err != nil {
		return nil, err
	}
	if len(r.Fns) == 0 {
		return nil, fmt.Errorf("the report lists no functions")
	}
	if !settled {
		undoTurnedDown(p.ID, r)
	}
	return reportMap(r, source, at), nil
}

// undoTurnedDown: a report left over from a check that said no can still show that piece as a match.
func undoTurnedDown(id string, r *Report) {
	stMu.Lock()
	defer stMu.Unlock()
	for _, pc := range st.Pieces {
		key := pc.Unit + "|" + pc.Function
		if f, ok := r.Fns[key]; ok && pc.Project == id && (pc.Status == "tricky" || pc.Status == "working") && f.Match >= 100 {
			f.Match = pc.StartMatch
			r.Fns[key] = f
		}
	}
}

// download fetches the progress report the project publishes. Many projects publish none, which is fine.
func (s *mapStore) download(p Project, path string) {
	b, err := fetchURL(mapPublicBase + p.Repo + "/" + p.Version + ".json?mode=report")
	if err == nil && !json.Valid(b) {
		err = fmt.Errorf("the published report is not complete")
	}
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = writeFileAtomic(path, b)
		}
	}
	if err != nil {
		logf("no published map for %s: %v", p.ID, err)
	}
	if key, at, ok := mapFileKey(path); ok {
		s.load(p, path, key, "public", at, true)
		return
	}
	s.mu.Lock()
	e := s.entry(p.ID)
	e.loading, e.missing = false, true
	s.mu.Unlock()
}

// ---------- the user's own pieces ----------

type mapMine struct {
	Rebuilt  int     `json:"rebuilt"` // checked, sent and accepted together
	Sent     int     `json:"sent"`
	Accepted int     `json:"accepted"`
	Pct      float64 `json:"pct"` // share of the whole game
}

type mapMark struct {
	Square int    `json:"i"`
	State  string `json:"s"` // tried | working | rebuilt | sent | accepted
	Title  string `json:"t"`
	Match  int    `json:"m"`
	Piece  string `json:"p,omitempty"` // piece ID, so the fight scene knows which square it is about
}

var mapRank = map[string]int{"tried": 0, "working": 1, "rebuilt": 2, "sent": 3, "accepted": 4}

func mapPieces(id string, m *gameMap) (mapMine, []mapMark) {
	var mine mapMine
	best := map[int]mapMark{}
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Project != id {
			continue
		}
		mark := mapMark{State: "tried", Piece: pc.ID, Title: pc.Title, Match: int(mapPercent(max(pc.Match, pc.BestMatch)))}
		switch pc.Status {
		case "working":
			mark.State = "working"
		case "ready", "sent", "accepted":
			mark.State, mark.Match = pc.Status, 100
			if pc.Status == "ready" {
				mark.State = "rebuilt"
			}
			mine.Rebuilt++
			mine.Pct += pc.GainPct
			if pc.Status == "sent" {
				mine.Sent++
			} else if pc.Status == "accepted" {
				mine.Accepted++
			}
		}
		if m == nil {
			continue
		}
		square, ok := m.index[pc.Unit+"|"+pc.Function]
		if !ok {
			square, ok = m.index["|"+pc.Function] // decompdecomp games have no files
		}
		if !ok {
			continue
		}
		mark.Square = square
		if old, dup := best[square]; !dup || mapRank[mark.State] >= mapRank[old.State] {
			best[square] = mark
		}
	}
	stMu.Unlock()
	marks := make([]mapMark, 0, len(best))
	for _, mark := range best {
		marks = append(marks, mark)
	}
	sort.Slice(marks, func(i, j int) bool { return marks[i].Square < marks[j].Square })
	return mine, marks
}
