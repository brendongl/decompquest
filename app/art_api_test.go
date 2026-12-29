package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The banner here is made up. The point of the test is who may see a picture from a game.
func TestGamePicturesAreForTheOwnerOnly(t *testing.T) {
	mapSetup(t, nil)
	banner := make([]byte, 0x1960)
	copy(banner, "BNR1")
	dir := filepath.Join(gameDir("demo"), "orig", "GAME01", "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opening.bnr"), banner, 0o600); err != nil {
		t.Fatal(err)
	}
	if w := mapGet(t, "/api/art?p=demo", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"banner"`) {
		t.Fatalf("owner: %d %s", w.Code, w.Body)
	}
	if w := mapGet(t, "/api/art/sheet?p=demo", nil); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("owner sheet: %d %v", w.Code, w.Header())
	}
	watcher := map[string]string{"X-SC-Remote": "1"}
	for _, path := range []string{"/api/art?p=demo", "/api/art/sheet?p=demo"} {
		if w := mapGet(t, path, watcher); w.Code != 403 || strings.Contains(w.Body.String(), "PNG") {
			t.Fatalf("a watcher got %s: %d", path, w.Code)
		}
	}
	if w := mapGet(t, "/api/art?p=other", nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "null" {
		t.Fatalf("a game the user did not pick: %d %s", w.Code, w.Body)
	}
}

func TestPagesAreNeverKeptByProxies(t *testing.T) {
	mapSetup(t, nil)
	for _, path := range []string{"/", "/app.js", "/sw.js", "/fight.js"} {
		if w := mapGet(t, path, nil); w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-cache" {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}
