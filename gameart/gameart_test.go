package gameart

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Every file here is made up by the test. No game data belongs in this repository.

func bti(format, w, h int, data []byte) []byte {
	b := make([]byte, 32, 32+len(data))
	b[0] = byte(format)
	binary.BigEndian.PutUint16(b[2:], uint16(w))
	binary.BigEndian.PutUint16(b[4:], uint16(h))
	binary.BigEndian.PutUint32(b[28:], 32)
	return append(b, data...)
}

func rarc(dir string, files map[string][]byte) []byte {
	names, offsets := []byte(dir+"\x00"), map[string]int{}
	var entries, data []byte
	for name, body := range files {
		offsets[name] = len(names)
		names = append(names, name+"\x00"...)
		e := make([]byte, 20)
		binary.BigEndian.PutUint32(e[4:], 0x11<<24|uint32(offsets[name]))
		binary.BigEndian.PutUint32(e[8:], uint32(len(data)))
		binary.BigEndian.PutUint32(e[12:], uint32(len(body)))
		entries, data = append(entries, e...), append(data, body...)
	}
	head := make([]byte, 64)
	copy(head, "RARC")
	put := func(at, v int) { binary.BigEndian.PutUint32(head[at:], uint32(v)) }
	put(32, 1)
	put(36, 32)
	put(40, len(files))
	put(44, 48)
	put(52, 48+len(entries))
	put(12, 48+len(entries)+len(names))
	node := make([]byte, 16)
	binary.BigEndian.PutUint16(node[10:], uint16(len(files)))
	return bytes.Join([][]byte{head, node, entries, names, data}, nil)
}

// yaz packs without compressing, plus one repeat, which is enough to check both paths.
func yaz(b []byte) []byte {
	out := make([]byte, 16)
	copy(out, "Yaz0")
	binary.BigEndian.PutUint32(out[4:], uint32(len(b)))
	for i := 0; i < len(b); i += 8 {
		out = append(out, 0xff)
		out = append(out, b[i:min(len(b), i+8)]...)
	}
	return out
}

func banner(color uint16) []byte {
	b := make([]byte, 0x1960)
	copy(b, "BNR1")
	for i := 0x20; i < 0x1820; i += 2 {
		binary.BigEndian.PutUint16(b[i:], color)
	}
	return b
}

func at(img *image.NRGBA, x, y int) [4]byte { return [4]byte(img.Pix[img.PixOffset(x, y):][:4]) }

func TestReadsConsoleColours(t *testing.T) {
	tile := bytes.Repeat([]byte{0xfc, 0x00}, 16) // RGB5A3, solid red
	tile[0], tile[1] = 0x00, 0xf0                // first dot: see-through green
	img, err := BTI(bti(fRGB5A3, 4, 4, tile))
	if err != nil || at(img, 0, 0) != [4]byte{0, 255, 0, 0} || at(img, 1, 0) != [4]byte{255, 0, 0, 255} {
		t.Fatalf("RGB5A3: %v %v", img, err)
	}
	block := []byte{0xf8, 0, 0, 0x1f, 0x1b, 0x1b, 0x1b, 0x1b} // CMPR: red, blue and two mixes
	img, err = BTI(bti(fCMPR, 8, 8, bytes.Repeat(block, 4)))
	if err != nil || at(img, 0, 0) != [4]byte{255, 0, 0, 255} || at(img, 1, 0) != [4]byte{0, 0, 255, 255} || at(img, 2, 0)[0] <= at(img, 3, 0)[0] {
		t.Fatalf("CMPR: %v", err)
	}
}

func TestUnpackRepeats(t *testing.T) {
	b := append([]byte("Yaz0\x00\x00\x00\x09\x00\x00\x00\x00\x00\x00\x00\x00"), 0b11100000, 'a', 'b', 'c', 0x40, 0x02)
	if got := string(Unpack(b)); got != "abcabcabc" {
		t.Fatalf("got %q", got)
	}
}

func TestExpand(t *testing.T) {
	for in, want := range map[string][]string{
		"a.bti": {"a.bti"}, "a{01-03}.b": {"a01.b", "a02.b", "a03.b"}, "a{00-08:4}": {"a00", "a04", "a08"}, "a{3-1}": {"a3", "a2", "a1"},
	} {
		if got := expand(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v", in, got)
		}
	}
}

func disc(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range files {
		p := filepath.Join(dir, "orig", "GAME01", "files", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadCastsTheGame(t *testing.T) {
	red := bti(fRGB5A3, 8, 8, bytes.Repeat([]byte{0xfc, 0}, 64))
	dir := disc(t, map[string][]byte{
		"opening.bnr":     banner(0xffff),
		"data/game_6.szs": yaz(rarc("timg", map[string][]byte{"mario_icon.bti": red, "balloon_icon.bti": red})),
	})
	set := Load("sms-english", dir)
	if set == nil || len(set.Heroes) != 1 || set.Heroes[0].Head == nil || len(set.Enemies) != 1 || set.Banner == nil {
		t.Fatalf("cast: %+v", set)
	}
	if _, err := png.Decode(bytes.NewReader(set.Sheet)); err != nil {
		t.Fatal(err)
	}
	// A game without a recipe still gets its own sign; a folder without a game gets nothing.
	if set = Load("some-new-game", dir); set == nil || set.Banner == nil || len(set.Heroes) != 0 {
		t.Fatalf("no recipe: %+v", set)
	}
	if Load("fsa", t.TempDir()) != nil {
		t.Fatal("an empty folder has no pictures")
	}
}

func TestDamagedFilesAreHarmless(t *testing.T) {
	good := yaz(rarc("timg", map[string][]byte{"mario_icon.bti": bti(fC8, 64, 64, make([]byte, 64*64))}))
	for cut := 0; cut < len(good); cut += 37 {
		Load("sms-english", disc(t, map[string][]byte{"data/game_6.szs": good[:cut], "opening.bnr": good[:cut]}))
	}
	junk := make([]byte, 4096)
	for seed := range 200 {
		for i := range junk {
			junk[i] = byte((i*7919 + seed*104729) >> (i % 7))
		}
		for _, mark := range []string{"RARC", "Yaz0", "GVRT", "\x00\x20\xaf\x30", "\x15\x00\x00\x00"} {
			copy(junk, mark)
			Archive(junk)
			Unpack(junk)
			UnpackSega(junk)
			_, _ = BTI(junk)
			pictures(junk)
			linkFrame(map[string][]byte{"sob/player_sob.bin": junk, "scl/cu_cl_obj_base_scl.szs": junk, "sch/player_sch.szs": junk}, "3/12")
		}
	}
}

// Recipes may only name files. Keeping the list small and textual keeps game art out of the repository.
func TestRecipesHoldNamesOnly(t *testing.T) {
	var all map[string]recipe
	d := json.NewDecoder(bytes.NewReader(recipesJSON))
	d.DisallowUnknownFields()
	if err := d.Decode(&all); err != nil || len(all) == 0 {
		t.Fatal(err)
	}
	if len(recipesJSON) > 64<<10 || bytes.Contains(recipesJSON, []byte("base64")) {
		t.Fatal("recipes.json should hold file names, not pictures")
	}
}
