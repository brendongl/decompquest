package webui

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io/fs"
	"strings"
	"testing"
)

func TestBrandAssetsAndOfflineCache(t *testing.T) {
	sw, err := fs.ReadFile(FS, "sw.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"icon.svg", "logo.svg", "favicon.ico", "apple-touch-icon.png", "icon-maskable-512.png"} {
		if _, err := fs.Stat(FS, name); err != nil {
			t.Errorf("missing brand asset %s: %v", name, err)
		}
		if !strings.Contains(string(sw), "'"+name+"'") {
			t.Errorf("brand asset %s unavailable offline", name)
		}
	}
	if strings.Contains(string(sw), "spare-cycles-shell-v5") || strings.Contains(string(sw), "spare-cycles-shell-v6") {
		t.Fatal("old shell version would leave previous artwork cached")
	}
	for name, size := range map[string]int{"icon-192.png": 192, "icon-512.png": 512, "apple-touch-icon.png": 180, "icon-maskable-512.png": 512} {
		data, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if im.Bounds().Dx() != size || im.Bounds().Dy() != size {
			t.Errorf("%s is not %dx%d", name, size, size)
		}
		if name != "icon-maskable-512.png" {
			continue
		}
		// Maskable artwork must remain inside the central 80%-diameter circle.
		br, bg, bb, _ := im.At(0, 0).RGBA()
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				r, g, b, a := im.At(x, y).RGBA()
				if a != 65535 {
					t.Fatalf("maskable icon has transparency at %d,%d", x, y)
				}
				dx, dy := float64(x)-255.5, float64(y)-255.5
				if dx*dx+dy*dy > 204.8*204.8 && (r != br || g != bg || b != bb) {
					t.Fatalf("maskable artwork outside safe circle at %d,%d", x, y)
				}
			}
		}
	}
	data, err := fs.ReadFile(FS, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Name      string
		ShortName string `json:"short_name"`
		Icons     []struct{ Src, Purpose string }
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "DecompQuest" || manifest.ShortName != "DecompQuest" {
		t.Fatal("installed app must use the DecompQuest name")
	}
	for _, icon := range manifest.Icons {
		if icon.Src == "icon-maskable-512.png" && icon.Purpose == "maskable" {
			return
		}
	}
	t.Fatal("manifest must expose the safe maskable icon")
}
