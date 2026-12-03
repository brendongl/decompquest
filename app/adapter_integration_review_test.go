package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

func TestReviewedRecipeDoesNotOverrideCataloguePolicy(t *testing.T) {
	for _, policy := range []string{"banned", "unconfirmed", "none", ""} {
		t.Run(policy, func(t *testing.T) {
			p := applyProjectRecipe(Project{ID: "policy-review", Repo: "Teraunce/Gex64Decomp", AIPolicy: policy, Supported: false})
			if projectAvailable(p) {
				t.Fatalf("compiled recipe overrode missing/refused catalogue permission %q", policy)
			}
		})
	}
}

func TestReviewedSourceInstallRollsBackAfterBaseRename(t *testing.T) {
	root := t.TempDir()
	base, staged := filepath.Join(root, "base"), filepath.Join(root, "staged")
	for name, body := range map[string]string{base: "previous", staged: "replacement"} {
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(name, "marker"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := filepath.Join(root, "new-manifest")
	if err := os.WriteFile(manifest, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	// The base rename succeeds, then manifest installation fails because its
	// destination parent does not exist. This exercises actual reverse renames.
	if err := installReviewedSource(staged, manifest, base, filepath.Join(root, "missing", "manifest")); err == nil {
		t.Fatal("manifest installation unexpectedly succeeded")
	}
	for name, want := range map[string]string{base: "previous", staged: "replacement"} {
		got, err := os.ReadFile(filepath.Join(name, "marker"))
		if err != nil || string(got) != want {
			t.Fatalf("rollback %s = %q,%v, want %q", name, got, err, want)
		}
	}
	if got, err := os.ReadFile(manifest); err != nil || string(got) != "new" {
		t.Fatalf("staged manifest lost: %q,%v", got, err)
	}
	backups, err := filepath.Glob(filepath.Join(root, ".previous-source-*"))
	if err != nil || len(backups) != 0 {
		t.Fatalf("successful rollback left backups: %v,%v", backups, err)
	}
}

func TestReviewedSourceCopyHandlesEmptyAndExcessData(t *testing.T) {
	isolateShift(t)
	for _, tc := range []struct {
		name, body string
		size       int64
		wantError  bool
	}{
		{"empty", "", 0, false},
		{"unexpected empty-file byte", "x", 0, true},
		{"exact", "abc", 3, false},
		{"short", "ab", 3, true},
		{"long", "abcd", 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.CreateTemp(cfg.WorkDir, "source-copy-")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			err = copyReviewedSource(context.Background(), f, strings.NewReader(tc.body), tc.size)
			if (err != nil) != tc.wantError {
				t.Fatalf("error = %v, want error %v", err, tc.wantError)
			}
			st, statErr := f.Stat()
			if statErr != nil {
				t.Fatal(statErr)
			}
			if st.Size() > tc.size {
				t.Fatalf("wrote %d bytes past size %d", st.Size(), tc.size)
			}
		})
	}
}

func TestReviewedSourceInstallKeepsBaseAndManifestTogether(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing-staged-base=%v", fail), func(t *testing.T) {
			root := t.TempDir()
			base, staged := filepath.Join(root, "base"), filepath.Join(root, "staged")
			manifest, stagedManifest := filepath.Join(root, "manifest"), filepath.Join(root, "staged-manifest")
			for name, body := range map[string]string{base: "old", staged: "new"} {
				if fail && name == staged {
					continue
				}
				if err := os.Mkdir(name, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(name, "marker"), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for name, body := range map[string]string{manifest: "old", stagedManifest: "new"} {
				if err := os.WriteFile(name, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err := installReviewedSource(staged, stagedManifest, base, manifest)
			if (err != nil) != fail {
				t.Fatalf("install error = %v, want error %v", err, fail)
			}
			want := "new"
			if fail {
				want = "old"
			}
			for _, name := range []string{filepath.Join(base, "marker"), manifest} {
				got, err := os.ReadFile(name)
				if err != nil || string(got) != want {
					t.Fatalf("%s = %q,%v, want %q", name, got, err, want)
				}
			}
		})
	}
}

func TestReviewedSourceRechecksDiskBudgetBeforeWritingBlob(t *testing.T) {
	isolateShift(t)
	cfg.DiskGB = 1
	r, _ := recipes.Lookup("Teraunce/Gex64Decomp")
	p := Project{ID: "source-budget-review"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/tree" {
			json.NewEncoder(w).Encode(map[string]any{"tree": []sourceEntry{reviewedSourceEntry("src/unit.c", "source")}})
			return
		}
		f, err := os.Create(filepath.Join(cfg.WorkDir, "concurrent-sparse-import"))
		if err != nil {
			t.Error(err)
			http.Error(w, "fixture failed", 500)
			return
		}
		err = f.Truncate(1 << 30)
		f.Close()
		if err != nil {
			t.Error(err)
			http.Error(w, "fixture failed", 500)
			return
		}
		fmt.Fprint(w, "source")
	}))
	defer srv.Close()
	if _, err := fetchRecipeSourceFrom(context.Background(), p, r, srv.URL+"/tree", srv.URL+"/blob/"); err == nil {
		t.Fatal("source download installed after the work-folder budget was exhausted")
	}
	if _, err := os.Stat(baseDir(p.ID)); !os.IsNotExist(err) {
		t.Fatalf("over-budget source was installed: %v", err)
	}
}

func TestReviewedSourceManifestFailurePreservesPreviousBase(t *testing.T) {
	isolateShift(t)
	r, _ := recipes.Lookup("Teraunce/Gex64Decomp")
	p := Project{ID: "source-manifest-review"}
	if err := os.MkdirAll(baseDir(p.ID), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(baseDir(p.ID), "previous-verified.txt")
	if err := os.WriteFile(marker, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	// A directory at the manifest destination reliably makes atomic rename fail,
	// including when tests run with privileges that bypass file permission bits.
	if err := os.Mkdir(manifestPath(p.ID), 0700); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/tree" {
			json.NewEncoder(w).Encode(map[string]any{"tree": []sourceEntry{reviewedSourceEntry("src/unit.c", "source")}})
			return
		}
		fmt.Fprint(w, "source")
	}))
	defer srv.Close()
	if _, err := fetchRecipeSourceFrom(context.Background(), p, r, srv.URL+"/tree", srv.URL+"/blob/"); err == nil {
		t.Fatal("manifest-write failure was ignored")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "previous" {
		t.Fatalf("previous verified base lost on manifest failure: %q,%v", b, err)
	}
}
