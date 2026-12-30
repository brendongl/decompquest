package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Drive struct {
	Path    string `json:"path"`
	FreeGB  int    `json:"freeGB"`
	TotalGB int    `json:"totalGB"`
}

type Hardware struct {
	OS     string  `json:"os"`
	Cores  int     `json:"cores"`
	RAMGB  float64 `json:"ramGB"`
	Home   string  `json:"home"`
	Drives []Drive `json:"drives"`
}

func scanHardware(extra string) Hardware {
	home, _ := os.UserHomeDir()
	h := Hardware{OS: runtime.GOOS, Cores: effectiveCPUs(), RAMGB: float64(totalRAM()) / (1 << 30), Home: home}
	seen := map[string]bool{}
	drives := append(candidateDrives(home), extra)
	spaces := driveSpaces(drives, driveCheckTime)
	for _, p := range drives {
		sp, ok := spaces[p]
		if !ok || sp.total == 0 {
			continue
		}
		free, total := sp.free, sp.total
		key := strconv.FormatUint(total, 10) + "/" + strconv.FormatUint(free/(1<<28), 10)
		if seen[key] && p != extra {
			continue
		}
		seen[key] = true
		h.Drives = append(h.Drives, Drive{Path: p, FreeGB: int(free >> 30), TotalGB: int(total >> 30)})
	}
	return h
}

// driveCheckTime is how long start-up waits for the drives at most.
const driveCheckTime = 1500 * time.Millisecond

type driveSpace struct{ free, total uint64 }

var (
	askSpace    = diskSpace // replaced in tests by a drive that never answers
	askingMu    sync.Mutex
	askingDrive = map[string]time.Time{} // a silent drive is not asked again while an old question still waits
)

// driveSpaces asks all drives side by side. A network drive that is asleep or gone can block such a
// question for ever, and the window only opens after this; what does not answer in time is left out.
func driveSpaces(paths []string, wait time.Duration) map[string]driveSpace {
	type answer struct {
		path string
		driveSpace
		ok bool
	}
	answers := make(chan answer, len(paths))
	asked, ask := 0, askSpace
	for _, p := range paths {
		askingMu.Lock()
		since, waiting := askingDrive[p]
		skip := p == "" || waiting && time.Since(since) >= wait
		if !skip && !waiting {
			askingDrive[p] = time.Now()
		}
		askingMu.Unlock()
		if skip {
			continue
		}
		asked++
		go func(p string) {
			free, total, ok := ask(p)
			askingMu.Lock()
			delete(askingDrive, p)
			askingMu.Unlock()
			answers <- answer{p, driveSpace{free, total}, ok}
		}(p)
	}
	out := map[string]driveSpace{}
	limit := time.After(wait)
	for ; asked > 0; asked-- {
		select {
		case a := <-answers:
			if a.ok {
				out[a.path] = a.driveSpace
			}
		case <-limit:
			return out
		}
	}
	return out
}

func candidateDrives(home string) []string {
	if runtime.GOOS == "windows" {
		return windowsDrives()
	}
	out := []string{home}
	for _, base := range []string{"/mnt", "/media", "/run/media/" + filepath.Base(home), "/Volumes"} {
		ents, _ := os.ReadDir(base)
		for _, e := range ents {
			if e.IsDir() {
				out = append(out, filepath.Join(base, e.Name()))
			}
		}
	}
	return out
}

// freeGB of the drive holding dir (walks up to an existing parent).
func freeGBAt(dir string) int {
	for d := dir; d != ""; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			f, _, ok := diskSpace(d)
			if ok {
				return int(f >> 30)
			}
			return -1
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return -1
}

func dirSizeBytes(dir string) int64 {
	var n int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n += info.Size()
		}
		return nil
	})
	return n
}

// userAIActiveWithin reports whether the user (not us) used Claude Code or Codex recently.
// It looks at the CLI's own session folders and skips sessions that ran inside our work folder.
func userAIActiveWithin(d time.Duration, workDir string) bool {
	home, _ := os.UserHomeDir()
	cut := time.Now().Add(-d)
	enc := encodeClaudeDir(workDir)
	projDir := filepath.Join(home, ".claude", "projects")
	ents, _ := os.ReadDir(projDir)
	for _, e := range ents {
		if !e.IsDir() || (enc != "" && strings.HasPrefix(e.Name(), enc)) {
			continue
		}
		if newestMod(filepath.Join(projDir, e.Name()), 1).After(cut) {
			return true
		}
	}
	// Codex rollouts: sessions/YYYY/MM/DD/rollout-*.jsonl; first line has cwd.
	for _, f := range recentFiles(filepath.Join(home, ".codex", "sessions"), cut, 20) {
		b := make([]byte, 4096)
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		n, _ := fh.Read(b)
		fh.Close()
		if !strings.Contains(string(b[:n]), filepath.ToSlash(workDir)) && !strings.Contains(string(b[:n]), strings.ReplaceAll(workDir, `\`, `\\`)) {
			return true
		}
	}
	return false
}

func encodeClaudeDir(p string) string {
	if p == "" {
		return ""
	}
	// Claude Code names project folders by replacing every non-alphanumeric character with "-"
	// (long names are cut); compare a shorter prefix so both forms match.
	e := nonAlnum.ReplaceAllString(p, "-")
	if len(e) > 180 {
		e = e[:180]
	}
	return e
}

var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

func newestMod(dir string, depth int) time.Time {
	var t time.Time
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(t) {
			t = info.ModTime()
		}
		if e.IsDir() && depth > 0 {
			if s := newestMod(filepath.Join(dir, e.Name()), depth-1); s.After(t) {
				t = s
			}
		}
	}
	return t
}

func recentFiles(root string, after time.Time, max int) []string {
	type fm struct {
		p string
		t time.Time
	}
	var fs []fm
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && info.ModTime().After(after) {
			fs = append(fs, fm{p, info.ModTime()})
		}
		return nil
	})
	sort.Slice(fs, func(i, j int) bool { return fs[i].t.After(fs[j].t) })
	var out []string
	for i := 0; i < len(fs) && i < max; i++ {
		out = append(out, fs[i].p)
	}
	return out
}

// procUsage returns CPU% (of the whole machine) and RSS bytes for a set of process trees (unix via ps).
func procUsage(roots []int) (cpu float64, rss int64) {
	if len(roots) == 0 || runtime.GOOS == "windows" {
		return procUsageOS(roots)
	}
	out, err := newCmd("ps", "-axo", "pid=,ppid=,pcpu=,rss=").Output()
	if err != nil {
		return 0, 0
	}
	type p struct {
		ppid int
		cpu  float64
		rss  int64
	}
	ps := map[int]p{}
	kids := map[int][]int{}
	for _, ln := range strings.Split(string(out), "\n") {
		f := strings.Fields(ln)
		if len(f) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		pp, _ := strconv.Atoi(f[1])
		c, _ := strconv.ParseFloat(f[2], 64)
		r, _ := strconv.ParseInt(f[3], 10, 64)
		ps[pid] = p{pp, c, r * 1024}
		kids[pp] = append(kids[pp], pid)
	}
	seen := map[int]bool{}
	var walk func(int)
	walk = func(id int) {
		if seen[id] {
			return
		}
		seen[id] = true
		if x, ok := ps[id]; ok {
			cpu += x.cpu
			rss += x.rss
		}
		for _, k := range kids[id] {
			walk(k)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return cpu / float64(effectiveCPUs()), rss
}
