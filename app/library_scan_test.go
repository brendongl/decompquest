package main

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// syntheticDisc is a made-up disc header: no game data.
func syntheticDisc(code string, revision byte) []byte {
	b := make([]byte, 0x20000)
	copy(b, code)
	b[7] = revision
	binary.BigEndian.PutUint32(b[0x1c:], 0xC2339F3D)
	copy(b[0x20:], "Synthetic Quest")
	return b
}

func sha1Hex(b []byte) string { h := sha1.Sum(b); return hex.EncodeToString(h[:]) }

func wrapGCZ(disc []byte) []byte {
	const block = 0x4000
	n := len(disc) / block
	var data bytes.Buffer
	pointers := make([]uint64, n)
	for i := range pointers {
		pointers[i] = uint64(data.Len())
		z := zlib.NewWriter(&data)
		z.Write(disc[i*block : (i+1)*block])
		z.Close()
	}
	var out bytes.Buffer
	for _, v := range []any{uint32(0xB10BC001), uint32(0), uint64(data.Len()), uint64(len(disc)), uint32(block), uint32(n), pointers, make([]uint32, n)} {
		binary.Write(&out, binary.LittleEndian, v)
	}
	out.Write(data.Bytes())
	return out.Bytes()
}

func TestIdentifyDiscFormats(t *testing.T) {
	disc := syntheticDisc("GMSJ01", 2)
	rvz := append([]byte("RVZ\x01"), make([]byte, 0x400)...)
	copy(rvz[0x58:], disc[:0x80])
	ciso := make([]byte, 0x8000)
	copy(ciso, "CISO")
	ciso[8] = 1
	ciso = append(ciso, disc...)
	wbfs := make([]byte, 0x200)
	copy(wbfs, "WBFS")
	wbfs[8] = 9
	wbfs = append(wbfs, disc...)
	for name, b := range map[string][]byte{"iso": disc, "rvz": rvz, "ciso": ciso, "wbfs": wbfs, "gcz": wrapGCZ(disc)} {
		id := identifyDisc(bytes.NewReader(b))
		if id.Disc == nil || id.Disc.Code != "GMSJ01" || id.Disc.Revision != 2 || id.Disc.Title != "Synthetic Quest" {
			t.Errorf("%s: %+v", name, id.Disc)
		}
	}
	for name, b := range map[string][]byte{"empty": nil, "text": []byte(strings.Repeat("not a game ", 100)),
		"short rvz": []byte("RVZ\x01"), "broken gcz": wrapGCZ(disc)[:40], "no magic": append([]byte("GMSJ01"), make([]byte, 0x400)...)} {
		if id := identifyDisc(bytes.NewReader(b)); id.Disc != nil || id.PS2 {
			t.Errorf("%s identified as a game: %+v", name, id)
		}
	}
}

func TestDiscCandidatesExplainNearMisses(t *testing.T) {
	ps := []Project{
		{ID: "a", Game: "Quest", Console: "GameCube", Region: "USA", Version: "GABE01"},
		{ID: "b", Game: "Quest", Console: "GameCube", Region: "USA", Version: "GABE01"},
		{ID: "r", Game: "Racer", Console: "Wii", Region: "EUR", Version: "RACP99-rev1", Revision: "1"},
		{ID: "p", Game: "Other", Console: "PS2", Region: "USA", Version: "GABE01"},
	}
	same, near := discCandidates(discIdentity{Code: "GABE01"}, ps)
	if len(same) != 2 || near != nil {
		t.Fatalf("both teams of one game must match: %v %v", same, near)
	}
	same, near = discCandidates(discIdentity{Code: "GABP01"}, ps)
	if len(same) != 0 || near == nil || !strings.Contains(near.Message, "European version. It has to be the American one") {
		t.Fatalf("region: %v %+v", same, near)
	}
	same, near = discCandidates(discIdentity{Code: "RACP99", Revision: 0}, ps)
	if len(same) != 0 || near == nil || !strings.Contains(near.Message, "revision 1") {
		t.Fatalf("revision: %v %+v", same, near)
	}
	if same, near = discCandidates(discIdentity{Code: "ZZZE01"}, ps); same != nil || near != nil {
		t.Fatal("unrelated game matched")
	}
}

func scanFixture(t *testing.T, ps []Project) string {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("folder scanning is not available on this system")
	}
	isolateShift(t)
	cfg.WorkDir = filepath.Join(dataDir, "work")
	cfg.DiskGB, cfg.CPUPct = 20, 50
	projMu.Lock()
	old := projects
	projects = ps
	projMu.Unlock()
	oldState := libraryState
	libraryState = libraryProgress{}
	t.Cleanup(func() {
		projMu.Lock()
		projects = old
		projMu.Unlock()
		libraryState = oldState
	})
	return t.TempDir()
}

func waitLibrary(t *testing.T) libraryProgress {
	t.Helper()
	for i := 0; i < 500; i++ {
		if s := libraryStatus(); !s.Running && !s.Import.Running {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("scan did not finish")
	return libraryProgress{}
}

// fakeDTK stands in for the disc reader: "vfs cp SRC:sys/main.dol OUT" copies
// what the fixture keeps after the header.
func fakeDTK(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	bin := filepath.Join(toolsDir(), "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "dtk"), []byte("#!/bin/sh\n"+script), 0755); err != nil {
		t.Fatal(err)
	}
}

func TestScanFindsEveryGameWithoutChoosingFirst(t *testing.T) {
	program := []byte("synthetic program for the first game")
	discProgram := []byte("synthetic program on the disc")
	root := scanFixture(t, []Project{
		{ID: "loose", Game: "Loose", Console: "GameCube", Version: "GLLE01", SHA1: sha1Hex(program), Pin: testPin, Supported: true, AIPolicy: "assisted"},
		{ID: "team-a", Game: "Quest", Console: "GameCube", Version: "GABE01", SHA1: sha1Hex(discProgram), Pin: testPin, Supported: true, AIPolicy: "assisted"},
		{ID: "team-b", Game: "Quest", Console: "GameCube", Version: "GABE01", SHA1: sha1Hex(discProgram), Pin: testPin, Supported: true, AIPolicy: "welcomes"},
		{ID: "done", Game: "Done", Console: "GameCube", Version: "GDDE01", SHA1: sha1Hex(program), Pin: testPin, Supported: true, Finished: true, AIPolicy: "assisted"},
	})
	fakeDTK(t, `[ "$1 $2 $3" = "vfs cp -q" ] || exit 3
printf 'synthetic program on the disc' > "$5"
`)
	write := func(name string, b []byte) {
		t.Helper()
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0755)
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("deep/er/main.dol", program)
	write("Quest (USA).iso", syntheticDisc("GABE01", 0))
	write("Quest (Europe).gcz", wrapGCZ(syntheticDisc("GABP01", 0)))
	write("holiday.iso", bytes.Repeat([]byte("x"), 70000))
	write("notes.txt", []byte("ignored"))
	var zipped bytes.Buffer
	z := zip.NewWriter(&zipped)
	w, _ := z.Create("inside.iso")
	w.Write(syntheticDisc("ZZZE01", 0))
	z.Close()
	write("unrelated.zip", zipped.Bytes())
	outside := filepath.Join(t.TempDir(), "outside.dol")
	os.WriteFile(outside, program, 0600)
	os.Symlink(outside, filepath.Join(root, "link.dol"))

	if err := startLibrary(root, filepath.Join(root, "deep")); err != nil {
		t.Fatal(err)
	}
	s := waitLibrary(t)
	got := map[string]libraryMatch{}
	for _, m := range s.Matches {
		got[m.ID] = m
	}
	if len(got) != 3 || !got["loose"].Exact || !got["team-a"].Exact || !got["team-b"].Exact {
		t.Fatalf("matches: %+v", s.Matches)
	}
	if s.Matched != 2 {
		t.Fatalf("two teams on one game version count as one game, got %d", s.Matched)
	}
	if s.Checked != 5 {
		t.Fatalf("checked %d files (links, notes and repeated folders must be left out)", s.Checked)
	}
	all := fmt.Sprintf("%+v", s.Problems)
	for _, want := range []string{"Quest (Europe).gcz", "European version", "holiday.iso", "unrelated.zip"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q missing from %s", want, all)
		}
	}
	if len(getConfig().Projects) != 0 {
		t.Fatal("a scan alone must not choose or copy games")
	}
	if left, _ := filepath.Glob(filepath.Join(cfg.WorkDir, "*")); len(left) != 0 {
		t.Fatalf("scan left files behind: %v", left)
	}
}

func TestScanKeepsLikelyMatchWhenDiscReaderFails(t *testing.T) {
	root := scanFixture(t, []Project{{ID: "q", Game: "Quest", Console: "Wii", Version: "RABE01", SHA1: strings.Repeat("a", 40), Pin: testPin, Supported: true, AIPolicy: "assisted"}})
	fakeDTK(t, "exit 1\n")
	os.WriteFile(filepath.Join(root, "q.iso"), syntheticDisc("RABE01", 0), 0600)
	if err := startLibrary(root); err != nil {
		t.Fatal(err)
	}
	if s := waitLibrary(t); len(s.Matches) != 1 || s.Matches[0].Exact {
		t.Fatalf("%+v", s.Matches)
	}
	// The label is right but the program is not: that is not a match.
	fakeDTK(t, "printf 'other edition' > \"$5\"\n")
	if err := startLibrary(root); err != nil {
		t.Fatal(err)
	}
	if s := waitLibrary(t); len(s.Matches) != 0 || len(s.Problems) != 1 || !strings.Contains(s.Problems[0].Message, "different edition") {
		t.Fatalf("%+v %+v", s.Matches, s.Problems)
	}
}

func TestImportChecksAgainAndUnlocksTheGame(t *testing.T) {
	program := []byte("synthetic program for the import test")
	root := scanFixture(t, []Project{
		{ID: "one", Game: "One", Console: "GameCube", Version: "GONE01", SHA1: sha1Hex(program), DolPath: "orig/sys/main.dol", OrigDir: "orig", Pin: testPin, Supported: true, AIPolicy: "assisted"},
	})
	file := filepath.Join(root, "one.dol")
	os.WriteFile(file, program, 0600)
	if err := startLibrary(root); err != nil {
		t.Fatal(err)
	}
	waitLibrary(t)
	withConfig(func(c *Config) { c.Projects = []ProjectChoice{{ID: "one", Enabled: true}} })
	if err := startGameImport([]string{"one", "never-found"}); err != nil {
		t.Fatal(err)
	}
	s := waitLibrary(t)
	if len(s.Import.Items) != 1 || s.Import.Items[0].Status != "done" || !getConfig().Projects[0].GameOK {
		t.Fatalf("%+v %+v", s.Import, getConfig().Projects)
	}
	if b, _ := os.ReadFile(file); !bytes.Equal(b, program) {
		t.Fatal("original changed")
	}
	// A file replaced after the scan is refused, however it was labelled then.
	withConfig(func(c *Config) { c.Projects[0].GameOK = false })
	os.WriteFile(file, []byte("something else"), 0600)
	if err := startGameImport([]string{"one"}); err != nil {
		t.Fatal(err)
	}
	if s := waitLibrary(t); s.Import.Items[0].Status != "failed" || getConfig().Projects[0].GameOK {
		t.Fatalf("%+v", s.Import)
	}
	if !strings.HasPrefix(noGameReason(), "Your game could not be copied in") {
		t.Fatal(noGameReason())
	}
}

// The disc reader panics on a name without an extension, and must never be
// pointed at a second copy of a multi-gigabyte disc.
func TestDiscImportReadsTheOriginalUnderItsOwnType(t *testing.T) {
	program := []byte("synthetic disc program")
	root := scanFixture(t, []Project{{ID: "d", Game: "Disc", Console: "GameCube", Version: "GABE01", SHA1: sha1Hex(program), DolPath: "orig/sys/main.dol", OrigDir: "orig", Pin: testPin, Supported: true, AIPolicy: "assisted"}})
	fakeDTK(t, `if [ "$1" = vfs ]; then printf 'synthetic disc program' > "$5"; exit 0; fi
case "$4" in *.rvz) ;; *) exit 9;; esac
[ -r "$4" ] && [ -L "$4" ] || exit 8
mkdir -p "$5/sys" && printf 'synthetic disc program' > "$5/sys/main.dol"
`)
	rvz := append([]byte("RVZ\x01"), make([]byte, 0x400)...)
	copy(rvz[0x58:], syntheticDisc("GABE01", 0)[:0x80])
	os.WriteFile(filepath.Join(root, "Disc (USA).rvz"), rvz, 0600)
	if err := startLibrary(root); err != nil {
		t.Fatal(err)
	}
	waitLibrary(t)
	withConfig(func(c *Config) { c.Projects = []ProjectChoice{{ID: "d", Enabled: true}} })
	if err := startGameImport([]string{"d"}); err != nil {
		t.Fatal(err)
	}
	if s := waitLibrary(t); s.Import.Items[0].Status != "done" || !gameReady(projects[0]) {
		t.Fatalf("%+v", s.Import)
	}
}

func TestSevenZipIsOnlyPeekedAt(t *testing.T) {
	tool := installedSevenZip()
	if tool == "" {
		t.Skip("7-Zip is not installed")
	}
	isolateShift(t)
	cfg.CPUPct = 50
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Quest.iso"), append(syntheticDisc("GABE01", 0), make([]byte, 64<<20)...), 0600)
	archive := filepath.Join(dir, "quest.7z")
	cmd := exec.Command(tool, "a", "-mx=1", archive, "Quest.iso")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("7-Zip cannot create the fixture: %s", out)
	}
	ids, err := peekSevenZip(context.Background(), archive)
	if err != nil || len(ids) != 1 || ids[0].Disc == nil || ids[0].Disc.Code != "GABE01" {
		t.Fatalf("%+v %v", ids, err)
	}
}

func TestScanCanBeCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := identifyGame(ctx, "a.dol", strings.NewReader("x")); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestDolphinSettings(t *testing.T) {
	ini := "\ufeff# comment\n[Core]\nISOPath0 = /wrong\n[General]\r\nISOPaths = 3\r\nISOPath0 = /games/gc\r\nisopath1 = \"C:\\My Games\"\r\nISOPath2 =\r\nISOPath3 = /stale\n[Interface]\nISOPaths = 9\n"
	got := parseDolphinFolders(strings.NewReader(ini))
	if len(got) != 2 || got[0] != "/games/gc" || got[1] != `C:\My Games` {
		t.Fatalf("%q", got)
	}
	for _, bad := range []string{"", "[General]\nISOPaths = -1\nISOPath0=/x", "[General]\nISOPath0=/x", "[General]\nISOPaths = many"} {
		if got := parseDolphinFolders(strings.NewReader(bad)); len(got) != 0 {
			t.Errorf("%q gave %q", bad, got)
		}
	}
	if runtime.GOOS != "linux" {
		return
	}
	home := t.TempDir()
	env := map[string]string{}
	files := dolphinConfigFiles(home, func(k string) string { return env[k] })
	if len(files) != 2 || files[0] != filepath.Join(home, ".config/dolphin-emu/Dolphin.ini") || !strings.Contains(files[1], ".var/app/org.DolphinEmu.dolphin-emu/config/") {
		t.Fatalf("%q", files)
	}
	os.Mkdir(filepath.Join(home, ".dolphin-emu"), 0755)
	env["DOLPHIN_EMU_USERPATH"] = "/custom"
	files = dolphinConfigFiles(home, func(k string) string { return env[k] })
	if files[0] != "/custom/Config/Dolphin.ini" || files[1] != filepath.Join(home, ".dolphin-emu/Config/Dolphin.ini") {
		t.Fatalf("%q", files)
	}
}

func TestRecommendedLimits(t *testing.T) {
	gc, wii := Project{Console: "GameCube"}, Project{Console: "Wii"}
	for _, tc := range []struct {
		cores, free int
		ram         float64
		games       []Project
		want        limitAdvice
	}{
		{16, 400, 32, []Project{gc}, limitAdvice{50, 25, 20, 400, 13, false}},
		{2, 400, 8, []Project{wii}, limitAdvice{75, 40, 25, 400, 16, false}},
		{8, 400, 4, []Project{gc, wii, wii}, limitAdvice{50, 50, 35, 400, 29, false}},
		{8, 14, 16, []Project{wii}, limitAdvice{50, 25, 10, 14, 16, true}},
	} {
		if got := recommendLimits(tc.cores, tc.ram, tc.free, tc.games); got != tc.want {
			t.Errorf("%+v: got %+v", tc, got)
		}
	}
}

func TestLaterReasonsArePlainAndMainListWorks(t *testing.T) {
	for _, p := range []Project{
		{Console: "GBA", AIPolicy: "assisted"},
		{Console: "GameCube", AIPolicy: "welcomes"},
		{Console: "Wii", AIPolicy: "unconfirmed"},
		{Console: "Wii", AIPolicy: "assisted", Pin: testPin, Supported: true, Finished: true},
	} {
		if laterReason(p) == "" {
			t.Errorf("%+v has no reason", p)
		}
		if projectAvailable(p) && laterReason(p) != "" {
			t.Errorf("%+v is available and has a reason", p)
		}
	}
}

func TestFirstShiftNeedsConsent(t *testing.T) {
	isolateShift(t)
	cfg.ConsentAt = ""
	cfg.Provider = "claude"
	h := newMux()
	call := func(path, body string) int {
		r := httptest.NewRequest("POST", "http://127.0.0.1"+path, strings.NewReader(body))
		r.Header.Set("X-SC", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := call("/api/shift", `{"action":"start"}`); code != http.StatusConflict || getConfig().ShiftActive {
		t.Fatalf("shift started without consent: %d", code)
	}
	startShift(1) // the tray menu takes this route
	call("/api/config", `{"consentAt":"2026-01-01T00:00:00Z"}`)
	if c := getConfig(); c.ShiftActive || c.ConsentAt != "" {
		t.Fatal("consent bypassed")
	}
	if code := call("/api/setup/consent", `{}`); code != 400 || getConfig().ConsentAt != "" {
		t.Fatal("consent recorded without the tick")
	}
	if code := call("/api/setup/consent", `{"agree":true}`); code != 200 {
		t.Fatal(code)
	}
	if _, err := time.Parse(time.RFC3339, getConfig().ConsentAt); err != nil {
		t.Fatal(err)
	}
	if code := call("/api/shift", `{"action":"start"}`); code != 200 || !getConfig().ShiftActive {
		t.Fatal("shift refused after consent")
	}
}

func TestDefaultKeepsWorkHere(t *testing.T) {
	if got := defaultConfig().HandIn; got != "" {
		t.Fatalf("new installs must not send work before the player chooses: %q", got)
	}
}

func TestLockedFolderDoesNotEndTheScan(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot open")
	}
	root := scanFixture(t, []Project{{ID: "q", Game: "Quest", Console: "Wii", Version: "RABE01", SHA1: strings.Repeat("a", 40), Pin: testPin, Supported: true, AIPolicy: "assisted"}})
	fakeDTK(t, "exit 1\n")
	first, second := filepath.Join(root, "first"), filepath.Join(root, "second")
	locked := filepath.Join(first, "a-locked")
	for _, d := range []string{locked, second} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(second, "q.iso"), syntheticDisc("RABE01", 0), 0600)
	os.Chmod(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0700) })
	if err := startLibrary(first, second); err != nil {
		t.Fatal(err)
	}
	s := waitLibrary(t)
	if len(s.Matches) != 1 || len(s.Problems) != 1 || s.Problems[0].File != "a-locked" {
		t.Fatalf("matches %+v, problems %+v", s.Matches, s.Problems)
	}
}
