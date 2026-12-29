package main

import (
	"net/http"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/sparecycles/sparecycles/gameart"
)

// The fight scene shows characters from the user's own copy of the game. The pictures are read from the
// imported disc when the page asks, kept in memory only, and given to the owner alone: never to people
// watching through a link, the AI, a share card, a report or any outside service.
var art = struct {
	sync.Mutex
	sets map[string]*gameart.Set
}{sets: map[string]*gameart.Set{}}

func artFor(id string) *gameart.Set {
	art.Lock()
	defer art.Unlock()
	root := gameart.Root(gameDir(id))
	if root == "" {
		delete(art.sets, id)
		return nil
	}
	key := id + "\x00" + filepath.Clean(root)
	set, seen := art.sets[key]
	if !seen {
		set = gameart.Load(id, gameDir(id))
		if set != nil { // a disc that is still being unpacked is read again next time
			art.sets[key] = set
		}
	}
	return set
}

func registerArtRoutes(get getRoute) {
	owned := func(w http.ResponseWriter, r *http.Request) (*gameart.Set, bool) {
		w.Header().Set("Cache-Control", "private, no-store")
		if !canControl(r) {
			httpErr(w, 403, "Pictures from the game are only shown to the owner of this DecompQuest. The scene uses its own characters here.")
			return nil, false
		}
		if p, ok := selectedMapProject(r.URL.Query().Get("p")); ok {
			return artFor(p.ID), true
		}
		return nil, true
	}
	get("/api/art", func(w http.ResponseWriter, r *http.Request) {
		if set, ok := owned(w, r); ok { // null when this game has no pictures the app can read
			writeJSON(w, set)
		}
	})
	get("/api/art/sheet", func(w http.ResponseWriter, r *http.Request) {
		set, ok := owned(w, r)
		if !ok {
			return
		}
		if set == nil {
			httpErr(w, 404, "There are no pictures to show from this game. The scene uses its own characters, so nothing needs fixing.")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.Itoa(len(set.Sheet)))
		_, _ = w.Write(set.Sheet)
	})
}
