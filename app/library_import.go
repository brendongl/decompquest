package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// importProgress shows the games being copied into the work folder after the
// player pressed Start (or Add).
type importProgress struct {
	Running bool         `json:"running"`
	Items   []importItem `json:"items"`
}

type importItem struct {
	ID      string    `json:"id"`
	File    string    `json:"file"`
	Status  string    `json:"status"` // waiting | copying | done | failed
	Started time.Time `json:"started"`
	Title   string    `json:"title,omitempty"`
	Message string    `json:"message,omitempty"`
}

// startGameImport copies the chosen matches in, one at a time, with the same
// full check a hand-picked file gets.
func startGameImport(ids []string) error {
	ready := map[string]bool{}
	for _, c := range getConfig().Projects {
		ready[c.ID] = c.GameOK
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if libraryState.Running {
		return fmt.Errorf("wait for the scan to finish first")
	}
	if libraryState.Import.Running {
		return fmt.Errorf("your games are already being copied in")
	}
	var jobs []libraryMatch
	var items []importItem
	for _, id := range ids {
		if ready[id] {
			continue
		}
		for _, m := range libraryState.Matches {
			if m.ID == id {
				jobs = append(jobs, m)
				items = append(items, importItem{ID: id, File: m.File, Status: "waiting"})
				break
			}
		}
	}
	if len(jobs) == 0 {
		libraryState.Import = importProgress{}
		return nil
	}
	if !beginUpdateActivity() {
		return fmt.Errorf("wait for the update to finish before adding games")
	}
	ctx, cancel := context.WithCancel(context.Background())
	libraryCancel = cancel
	libraryState.Import = importProgress{Running: true, Items: items}
	go runGameImport(ctx, jobs)
	return nil
}

func setImportItem(i int, f func(*importItem)) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if i < len(libraryState.Import.Items) {
		f(&libraryState.Import.Items[i])
	}
}

func runGameImport(ctx context.Context, jobs []libraryMatch) {
	defer endUpdateActivity()
	defer func() {
		libraryMu.Lock()
		libraryState.Import.Running = false
		if libraryCancel != nil {
			libraryCancel()
		}
		libraryCancel = nil
		libraryMu.Unlock()
		wakeShift()
	}()
	for i, job := range jobs {
		setImportItem(i, func(it *importItem) { it.Status, it.Started = "copying", time.Now() })
		result := importLibraryMatch(ctx, job)
		if result.OK {
			withConfig(func(c *Config) {
				for k := range c.Projects {
					if c.Projects[k].ID == job.ID {
						c.Projects[k].GameOK, c.Projects[k].GameFile = true, job.File
					}
				}
			})
			wakeShift() // the first game is enough to start working
		}
		setImportItem(i, func(it *importItem) {
			it.Status, it.Title, it.Message = "failed", result.Title, result.Message
			if result.OK {
				it.Status, it.Title, it.Message = "done", "", ""
			}
		})
	}
}

func wakeShift() {
	select {
	case shiftWake <- struct{}{}:
	default:
	}
}

func importLibraryMatch(ctx context.Context, job libraryMatch) GameCheck {
	p, ok := projectByID(job.ID)
	if !ok || !projectAvailable(p) {
		return GameCheck{Title: "This project is no longer available", Message: "Pick another game."}
	}
	input, err := openLibraryCandidate(job.root, job.path)
	if err != nil {
		return GameCheck{Title: "The game file has moved", Message: "DecompQuest could not find it where the scan saw it. Check that the drive is connected, then scan again."}
	}
	defer input.Close()
	work := getConfig().WorkDir
	if err := os.MkdirAll(work, 0700); err != nil {
		return importFailure(GameCheck{}, err)
	}
	temp, err := os.MkdirTemp(work, ".scan-candidate-")
	if err != nil {
		return importFailure(GameCheck{}, err)
	}
	defer os.RemoveAll(temp)
	if isDiscConsole(p) && !archiveExtension(job.path) && !strings.EqualFold(filepath.Ext(job.path), ".dol") {
		// The disc reader copies what it needs straight from the original.
		pinned, err := pinnedLibraryPath(input)
		if err != nil {
			return importFailure(GameCheck{}, err)
		}
		if runtime.GOOS == "linux" {
			// The disc reader decides by file name, which the open handle does not have.
			named := filepath.Join(temp, "disc"+strings.ToLower(filepath.Ext(job.path)))
			if err := os.Symlink(pinned, named); err != nil {
				return importFailure(GameCheck{}, err)
			}
			pinned = named
		}
		return checkGameFileContext(ctx, p, pinned)
	}
	copied, err := os.CreateTemp(temp, "candidate-*"+importSuffix(job.path))
	if err != nil {
		return importFailure(GameCheck{}, err)
	}
	err = copyImport(ctx, copied, input, importBudget(work))
	if closed := copied.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return importFailure(GameCheck{}, err)
	}
	return checkGameFileContext(ctx, p, copied.Name())
}

// noGameReason explains a running shift that has no game to work on yet.
func noGameReason() string {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	for _, it := range libraryState.Import.Items {
		if it.Status == "waiting" || it.Status == "copying" {
			return "Copying your game in"
		}
	}
	for _, it := range libraryState.Import.Items {
		if it.Status == "failed" {
			return "Your game could not be copied in. Choose Add another game to try again"
		}
	}
	return "Pick a game and add your copy of it"
}
