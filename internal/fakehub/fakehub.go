// Package fakehub is a small stand-in for the parts of GitHub that DecompQuest reads. Tests only.
package fakehub

import (
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/sparecycles/sparecycles/internal/projcheck"
)

// The public template's own configure.py (encounter/dtk-template, CC0).
//
//go:embed template_configure.py.txt
var templateConfigure string

type File struct {
	Text, Mode, Type, SHA string // SHA "" = computed
	Size                  int64  // 0 = len(Text)
}

type Repo struct {
	Name          string
	ID            int64
	Default       string
	Fork, Private bool
	Archived      bool
	Description   string
	Branches      map[string]map[string]File
	Truncated     bool
	past          []version // what Change replaced, oldest first
}

type Hub struct {
	*httptest.Server
	mu    sync.Mutex
	Repos map[string]*Repo  // by lowercase name
	Moved map[string]string // old name -> new name
	Left  int               // API requests left; -1 = no limit
	Calls []string
}

func New() *Hub {
	h := &Hub{Repos: map[string]*Repo{}, Moved: map[string]string{}, Left: -1}
	h.Server = httptest.NewServer(http.HandlerFunc(h.serve))
	return h
}

// Client reads from this stand-in and from nowhere else.
func (h *Hub) Client() *projcheck.GitHub {
	g := projcheck.NewGitHub("")
	g.API, g.Raw, g.Progress, g.Pause = h.URL+"/api", h.URL+"/raw", h.URL+"/progress", 0
	return g
}

func (h *Hub) Add(r *Repo) *Repo {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Repos[strings.ToLower(r.Name)] = r
	return r
}

// Change edits files on a branch; a nil text removes one.
func (h *Hub) Change(name, branch string, files map[string]*string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.Repos[strings.ToLower(name)]
	b := r.Branches[branch]
	r.past = append(r.past, version{commit(r, branch), maps.Clone(b)})
	for p, t := range files {
		if t == nil {
			delete(b, p)
		} else {
			b[p] = File{Text: *t}
		}
	}
}

// Project is a repository made from the public template: a GameCube game with nothing unusual in it.
func Project(name string, id int64) *Repo {
	files := map[string]File{
		"README.md":                {Text: "# Demo Quest\n\nA matching decompilation of Demo Quest for the GameCube.\n"},
		"CONTRIBUTING.md":          {Text: "Contributions made with AI agents are welcome too.\n"},
		"configure.py":             {Text: strings.ReplaceAll(templateConfigure, "GAMEID", "GDQE01")},
		"config/GDQE01/config.yml": {Text: "object: orig/GDQE01/sys/main.dol\nhash: " + strings.Repeat("ab", 20) + "\nsymbols: config/GDQE01/symbols.txt\nsplits: config/GDQE01/splits.txt\n"},
		"config/GDQE01/splits.txt": {Text: "Sections:\n\t.text type:code align:16\n\ngame/main.c:\n\t.text start:0x80003100 end:0x80003200\n"},
		"orig/GDQE01/.gitkeep":     {},
		"src/game/main.c":          {Text: "int main(void) { return 0; }\n"},
	}
	var known struct {
		Files map[string][]string `json:"files"`
	}
	_ = json.Unmarshal(projcheck.KnownScripts(), &known)
	for p, shas := range known.Files {
		files[p] = File{Text: "# the template's own file\n", SHA: shas[0]}
	}
	return &Repo{Name: name, ID: id, Default: "main", Branches: map[string]map[string]File{"main": files}}
}

func blob(f File) string {
	if f.SHA != "" {
		return f.SHA
	}
	s := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(f.Text), f.Text)))
	return hex.EncodeToString(s[:])
}

// commit names a branch's present content, so a change gives a new commit.
func commit(r *Repo, branch string) string {
	b, _ := json.Marshal(r.Branches[branch])
	s := sha1.Sum(append(b, r.Name+branch...))
	return hex.EncodeToString(s[:])
}

func (r *Repo) at(ref string) (map[string]File, bool) {
	for b := range r.Branches {
		if b == ref || commit(r, b) == ref {
			return r.Branches[b], true
		}
	}
	for _, old := range r.past {
		if old.commit == ref {
			return old.files, true
		}
	}
	return nil, false
}

type version struct {
	commit string
	files  map[string]File
}

// Commit is the newest commit of a branch.
func (h *Hub) Commit(name, branch string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return commit(h.Repos[strings.ToLower(name)], branch)
}

func (h *Hub) serve(w http.ResponseWriter, q *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Calls = append(h.Calls, q.Method+" "+q.URL.Path)
	parts := strings.Split(strings.Trim(q.URL.Path, "/"), "/")
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if q.Method != "GET" || len(parts) < 3 {
		http.Error(w, "no", http.StatusBadRequest)
		return
	}
	switch parts[0] {
	case "progress":
		http.NotFound(w, q)
	case "raw":
		r := h.Repos[strings.ToLower(parts[1]+"/"+parts[2])]
		if r == nil || r.Private || len(parts) < 5 {
			http.NotFound(w, q)
			return
		}
		files, ok := r.at(parts[3])
		f, there := files[strings.Join(parts[4:], "/")]
		if !ok || !there {
			http.NotFound(w, q)
			return
		}
		_, _ = w.Write([]byte(f.Text))
	case "api":
		if h.Left == 0 {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "4000000000")
			http.Error(w, "limit", http.StatusForbidden)
			return
		}
		if h.Left > 0 {
			h.Left--
		}
		name := strings.ToLower(parts[2] + "/" + strings.Join(parts[3:min(len(parts), 4)], ""))
		if to := h.Moved[name]; to != "" {
			http.Redirect(w, q, h.URL+"/api/repos/"+to+strings.TrimPrefix(q.URL.Path, "/api/repos/"+parts[2]+"/"+parts[3]), http.StatusMovedPermanently)
			return
		}
		r := h.Repos[name]
		if r == nil || r.Private {
			http.NotFound(w, q)
			return
		}
		switch rest := parts[4:]; {
		case len(rest) == 0:
			answer(map[string]any{"full_name": r.Name, "id": r.ID, "default_branch": r.Default, "fork": r.Fork, "archived": r.Archived,
				"private": r.Private, "description": r.Description, "pushed_at": "2026-12-24T10:00:00Z", "license": map[string]string{"spdx_id": "CC0-1.0"}})
		case rest[0] == "compare" && len(rest) == 2:
			base, head, _ := strings.Cut(rest[1], "...")
			place := func(sha string) int {
				for i, old := range r.past {
					if old.commit == sha {
						return i
					}
				}
				return len(r.past)
			}
			status := "behind"
			if place(base) < place(head) {
				status = "ahead"
			}
			answer(map[string]string{"status": status})
		case rest[0] == "commits":
			if _, ok := r.Branches[strings.Join(rest[1:], "/")]; !ok {
				http.NotFound(w, q)
				return
			}
			_, _ = w.Write([]byte(commit(r, strings.Join(rest[1:], "/"))))
		case rest[0] == "git" && len(rest) == 3:
			files, ok := r.at(rest[2])
			if !ok {
				http.NotFound(w, q)
				return
			}
			var tree []map[string]any
			for p, f := range files {
				mode, kind, size := f.Mode, f.Type, f.Size
				if mode == "" {
					mode = "100644"
				}
				if kind == "" {
					kind = "blob"
				}
				if size == 0 {
					size = int64(len(f.Text))
				}
				tree = append(tree, map[string]any{"path": p, "mode": mode, "type": kind, "sha": blob(f), "size": size})
			}
			answer(map[string]any{"tree": tree, "truncated": r.Truncated})
		default:
			http.NotFound(w, q)
		}
	default:
		http.NotFound(w, q)
	}
}
