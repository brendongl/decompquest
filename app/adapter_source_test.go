package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

func reviewedSourceEntry(name, body string) sourceEntry {
	h := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body)))
	return sourceEntry{Path: name, Mode: "100644", Type: "blob", SHA: hex.EncodeToString(h[:]), Size: int64(len(body))}
}

func TestRecipeSourceFetchNeverRequestsExcludedAssets(t *testing.T) {
	isolateShift(t)
	r, _ := recipes.Lookup("Teraunce/Gex64Decomp")
	p := Project{ID: "selective-source"}
	bodies := map[string]string{"makefile": "all:\n", "src/unit.c": "void work(void) {}", "include/types.h": "typedef int number;", "tools/gcc": "test compiler bytes"}
	var entries []sourceEntry
	for name, body := range bodies {
		e := reviewedSourceEntry(name, body)
		if name == "tools/gcc" {
			e.Mode = "100755"
		}
		entries = append(entries, e)
	}
	for _, name := range []string{"src/Findings/game.c", "src/FINDINGS/model.obj", "gex64.z64", "tools/mips64-elf-gcc.exe", "../outside.c", "src/../outside.c"} {
		entries = append(entries, reviewedSourceEntry(name, "must not download"))
	}
	var mu sync.Mutex
	requests := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/tree" {
			json.NewEncoder(w).Encode(map[string]any{"tree": entries})
			return
		}
		name := strings.TrimPrefix(req.URL.Path, "/blob/")
		mu.Lock()
		requests[name]++
		mu.Unlock()
		body, ok := bodies[name]
		if !ok {
			http.Error(w, "excluded file requested", http.StatusForbidden)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	got, err := fetchRecipeSourceFrom(context.Background(), p, r, srv.URL+"/tree", srv.URL+"/blob/")
	if err != nil || got != r.Commit {
		t.Fatalf("fetch = %q, %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != len(bodies) {
		t.Fatalf("unexpected requests: %v", requests)
	}
	for name, body := range bodies {
		if requests[name] != 1 {
			t.Errorf("requests for %s: %d", name, requests[name])
		}
		b, err := os.ReadFile(filepath.Join(baseDir(p.ID), filepath.FromSlash(name)))
		if err != nil || string(b) != body {
			t.Errorf("installed %s = %q, %v", name, b, err)
		}
	}
	info, err := os.Stat(filepath.Join(baseDir(p.ID), "tools/gcc"))
	if err != nil || (runtime.GOOS != "windows" && info.Mode()&0111 == 0) { // Windows has no such mode
		t.Fatalf("compiler executable mode lost: %v, %v", info, err)
	}
	b, err := os.ReadFile(manifestPath(p.ID))
	var manifest map[string]string
	if err != nil || json.Unmarshal(b, &manifest) != nil || manifest["__commit"] != r.Commit || len(manifest) != len(bodies)+1 {
		t.Fatalf("invalid source manifest: %s, %v", b, err)
	}
}

func TestRecipeSourceFetchFailuresPreserveVerifiedBase(t *testing.T) {
	for _, test := range []struct {
		name      string
		mutate    func(*sourceEntry)
		body      string
		truncated bool
		duplicate bool
	}{
		{name: "wrong hash", body: "different"},
		{name: "short body", body: "s"},
		{name: "long body", body: "source plus unexpected"},
		{name: "symlink", mutate: func(e *sourceEntry) { e.Mode = "120000" }},
		{name: "submodule", mutate: func(e *sourceEntry) { e.Type = "commit" }},
		{name: "invalid hash", mutate: func(e *sourceEntry) { e.SHA = strings.Repeat("z", 40) }},
		{name: "negative size", mutate: func(e *sourceEntry) { e.Size = -1 }},
		{name: "oversized blob", mutate: func(e *sourceEntry) { e.Size = (64 << 20) + 1 }},
		{name: "truncated tree", truncated: true},
		{name: "duplicate path", duplicate: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			isolateShift(t)
			r, _ := recipes.Lookup("Teraunce/Gex64Decomp")
			p := Project{ID: "preserve-source"}
			if err := os.MkdirAll(baseDir(p.ID), 0700); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(baseDir(p.ID), "verified.txt")
			if err := os.WriteFile(marker, []byte("previous verified source"), 0600); err != nil {
				t.Fatal(err)
			}
			e := reviewedSourceEntry("src/unit.c", "source")
			if test.mutate != nil {
				test.mutate(&e)
			}
			entries := []sourceEntry{e}
			if test.duplicate {
				entries = append(entries, e)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/tree" {
					json.NewEncoder(w).Encode(map[string]any{"tree": entries, "truncated": test.truncated})
					return
				}
				fmt.Fprint(w, test.body)
			}))
			defer srv.Close()
			if _, err := fetchRecipeSourceFrom(context.Background(), p, r, srv.URL+"/tree", srv.URL+"/blob/"); err == nil {
				t.Fatal("unsafe or incomplete source installed")
			}
			b, err := os.ReadFile(marker)
			if err != nil || string(b) != "previous verified source" {
				t.Fatalf("previous source changed: %q, %v", b, err)
			}
			staging, _ := filepath.Glob(filepath.Join(projDir(p.ID), ".reviewed-source-*"))
			if len(staging) != 0 {
				t.Fatalf("staging leaked: %v", staging)
			}
		})
	}
}

func TestRecipeSourceFetchCancellation(t *testing.T) {
	isolateShift(t)
	r, _ := recipes.Lookup("Teraunce/Gex64Decomp")
	p := Project{ID: "cancel-source"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/tree" {
			json.NewEncoder(w).Encode(map[string]any{"tree": []sourceEntry{reviewedSourceEntry("src/unit.c", "source")}})
			return
		}
		cancel()
		<-req.Context().Done()
	}))
	defer srv.Close()
	if _, err := fetchRecipeSourceFrom(ctx, p, r, srv.URL+"/tree", srv.URL+"/blob/"); err == nil {
		t.Fatal("cancelled source download succeeded")
	}
	if _, err := os.Stat(baseDir(p.ID)); !os.IsNotExist(err) {
		t.Fatalf("cancelled source installed: %v", err)
	}
}
