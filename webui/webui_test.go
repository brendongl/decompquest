package webui

import (
	"encoding/json"
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

func TestProviderPolling(t *testing.T) {
	if out, err := exec.Command("node", "--test", "providers_test.js").CombinedOutput(); err != nil {
		t.Fatalf("provider polling: %v\n%s", err, out)
	}
}

func TestEmbeddedPWAAssets(t *testing.T) {
	for _, name := range []string{"index.html", "manifest.json", "sw.js", "pwa.js", "icon-192.png", "icon-512.png"} {
		if _, err := fs.Stat(FS, name); err != nil {
			t.Errorf("embedded PWA asset %q: %v", name, err)
		}
	}
	b, err := fs.ReadFile(FS, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name     string `json:"name"`
		StartURL string `json:"start_url"`
		Scope    string `json:"scope"`
		Display  string `json:"display"`
		Icons    []struct {
			Sizes string `json:"sizes"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("manifest JSON: %v", err)
	}
	if m.Name == "" || m.StartURL != "./" || m.Scope != "./" || m.Display != "standalone" {
		t.Fatalf("manifest missing install fields: %+v", m)
	}
	sizes := map[string]bool{}
	for _, icon := range m.Icons {
		sizes[icon.Sizes] = true
	}
	if !sizes["192x192"] || !sizes["512x512"] {
		t.Fatalf("manifest icons: %#v", sizes)
	}

	sw, err := fs.ReadFile(FS, "sw.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sw), "url.pathname.includes('/api/')") {
		t.Fatal("service worker must explicitly exclude /api/ from caching")
	}
}
