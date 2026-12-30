package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const consentNeeded = "Before the first shift, read the short notice and tick it on the computer running DecompQuest. Nothing was started."

// registerSetupRoutes adds the endpoints of the game-first setup.
func registerSetupRoutes(post postRoute) {
	// POST because the answer holds folder names of this computer.
	post("/api/library/folders", true, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"folders": suggestedGameFolders(), "helperReady": discHelperReady(), "helperMB": discHelperMB})
	})
	post("/api/library/import", true, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ IDs []string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
			httpErr(w, 400, "Choose at least one game first.")
			return
		}
		if err := startGameImport(in.IDs); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, libraryStatus())
	})
	post("/api/setup/consent", true, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Agree bool }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || !in.Agree {
			httpErr(w, 400, "Tick the notice first. Nothing was started.")
			return
		}
		withConfig(func(c *Config) {
			if c.ConsentAt == "" {
				c.ConsentAt = time.Now().UTC().Format(time.RFC3339)
			}
		})
		writeJSON(w, getConfig().public())
	})
	post("/api/setup/limits", true, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ IDs []string }
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
		var chosen []Project
		for _, id := range in.IDs {
			if p, ok := projectByID(id); ok {
				chosen = append(chosen, p)
			}
		}
		c := getConfig()
		hw := scanHardware(c.WorkDir)
		writeJSON(w, recommendLimits(hw.Cores, hw.RAMGB, freeGBAt(c.WorkDir), chosen))
	})
}

type gameFolder struct {
	Path   string `json:"path"`
	Source string `json:"source"` // "dolphin" or "common"
}

// suggestedGameFolders lists folders worth offering. It only checks that they
// exist: nothing inside is opened until the player presses Scan.
func suggestedGameFolders() []gameFolder {
	home, _ := os.UserHomeDir()
	paths := []gameFolder{}
	for _, path := range dolphinGameFolders() {
		paths = append(paths, gameFolder{path, "dolphin"})
	}
	local := commonGameFolders(runtime.GOOS, home, nil)
	for _, path := range local {
		paths = append(paths, gameFolder{path, "common"})
	}
	// Listing the drives can hang on a network drive too, so it shares the time limit.
	drives := make(chan []string, 1)
	go func() { drives <- commonGameFolders(runtime.GOOS, home, candidateDrives(home)) }()
	deadline := time.Now().Add(folderCheckTime)
	select {
	case more := <-drives:
		for _, path := range more {
			paths = append(paths, gameFolder{path, "common"})
		}
	case <-time.After(time.Until(deadline)):
	}
	return existingFolders(paths, time.Until(deadline))
}

// folderCheckTime is how long the player waits for folder suggestions at most.
const folderCheckTime = 1500 * time.Millisecond

var resolveFolder = filepath.EvalSymlinks // replaced in tests by a drive that never answers

// existingFolders keeps the folders that exist, in order. They are checked side by side: one
// sleeping or unreachable network drive must not hold up the others. What does not answer in
// time is left out; the player can still choose it by hand.
func existingFolders(paths []gameFolder, wait time.Duration) []gameFolder {
	type answer struct {
		i    int
		real string
	}
	work := libraryWorkDir()
	answers := make(chan answer, len(paths))
	for i, f := range paths {
		go func(i int, path string) {
			real := ""
			if filepath.IsAbs(path) {
				if r, err := resolveFolder(path); err == nil && !insideLibraryPath(work, r) {
					if st, err := os.Stat(r); err == nil && st.IsDir() {
						real = r
					}
				}
			}
			answers <- answer{i, real}
		}(i, f.Path)
	}
	found := make([]string, len(paths))
	limit := time.After(max(wait, 100*time.Millisecond))
wait:
	for range paths {
		select {
		case a := <-answers:
			found[a.i] = a.real
		case <-limit:
			break wait
		}
	}
	out, seen := []gameFolder{}, map[string]bool{}
	for i, f := range paths {
		if found[i] != "" && !seen[found[i]] && len(out) < 8 {
			seen[found[i]] = true
			out = append(out, gameFolder{filepath.Clean(f.Path), f.Source})
		}
	}
	return out
}

func commonGameFolders(goos, home string, drives []string) (out []string) {
	names := []string{"Games", "ROMs", "Roms", "roms", filepath.Join("Emulation", "roms")}
	bases := []string{home, filepath.Join(home, "Documents")}
	if goos == "windows" {
		bases = append(bases, drives...)
	} else {
		for _, d := range drives {
			if d != home {
				bases = append(bases, d)
			}
		}
	}
	if os.Getenv("SPARECYCLES_CONTAINER") == "1" {
		out = append(out, "/games", "/roms")
	}
	for _, base := range bases {
		if base == "" {
			continue
		}
		for _, name := range names {
			out = append(out, filepath.Join(base, name))
		}
	}
	return append(out, filepath.Join(home, "Downloads"))
}

type limitAdvice struct {
	CPUPct  int  `json:"cpuPct"`
	RAMPct  int  `json:"ramPct"`
	DiskGB  int  `json:"diskGB"`
	FreeGB  int  `json:"freeGB"`
	NeedGB  int  `json:"needGB"`
	TooFull bool `json:"tooFull"` // the drive cannot hold the chosen games
}

// recommendLimits keeps the computer usable: half the processor (more on small
// ones, which would otherwise crawl), at least about 3 GB of memory when that is
// no more than half of it, and room for the chosen games.
func recommendLimits(cores int, ramGB float64, freeGB int, chosen []Project) limitAdvice {
	a := limitAdvice{CPUPct: 50, RAMPct: 25, FreeGB: freeGB}
	if cores > 0 && cores < 4 {
		a.CPUPct = 75
	}
	for ramGB > 0 && a.RAMPct < 50 && ramGB*float64(a.RAMPct)/100 < 3 {
		a.RAMPct += 5
	}
	need, largest := 8, 0 // build tools and compilers
	for _, p := range chosen {
		size := 1
		switch p.Console {
		case "GameCube":
			size = 2
		case "Wii":
			size = 5
		}
		need += size + 3 // the game's files, the project and its builds
		if size > largest {
			largest = size
		}
	}
	a.NeedGB = need
	a.DiskGB = (need + largest + 4) / 5 * 5
	if a.DiskGB < 20 {
		a.DiskGB = 20
	}
	// Work stops when less than 5 GB is left, so never promise that space.
	if freeGB >= 0 && a.DiskGB > freeGB-5 {
		a.DiskGB = (freeGB - 5) / 5 * 5
		if a.DiskGB < 10 {
			a.DiskGB = 10
		}
		a.TooFull = freeGB-5 < need
	}
	return a
}
