package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type libraryProgress struct {
	Running  bool             `json:"running"`
	Checked  int              `json:"checked"`
	Matched  int              `json:"matched"`
	Current  string           `json:"current"`
	Message  string           `json:"message"`
	Problems []libraryProblem `json:"problems,omitempty"`
}

type libraryProblem struct {
	File    string `json:"file"`
	Game    string `json:"game"`
	Message string `json:"message"`
}

var libraryMu sync.Mutex
var libraryState libraryProgress
var libraryCancel context.CancelFunc

func libraryStatus() libraryProgress {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	s := libraryState
	s.Problems = append([]libraryProblem(nil), s.Problems...)
	return s
}

func insideLibraryPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
func gameExtension(path string) bool {
	if ps2SerialName.MatchString(filepath.Base(path)) {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".iso", ".rvz", ".ciso", ".gcm", ".gcz", ".wbfs", ".wia", ".nfs", ".dol", ".z64", ".v64", ".n64", ".elf":
		return true
	}
	return false
}

func startLibrary(root string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("choose a full folder path on the computer running DecompQuest")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("cannot open that folder; check that the drive or network share is connected")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("choose a folder, not a file")
	}
	work, _ := filepath.Abs(getConfig().WorkDir)
	if real, e := filepath.EvalSymlinks(work); e == nil {
		work = real
	}
	if insideLibraryPath(work, root) {
		return fmt.Errorf("choose your original game folder, not DecompQuest's work folder; saved game copies are already checked")
	}
	var projects []Project
	for _, choice := range getConfig().Projects {
		if choice.Enabled && !choice.GameOK {
			if p, ok := projectByID(choice.ID); ok && projectAvailable(p) {
				projects = append(projects, p)
			}
		}
	}
	if len(projects) == 0 {
		return fmt.Errorf("select at least one supported game that still needs a game file")
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if libraryState.Running {
		return fmt.Errorf("a folder scan is already running; cancel it before starting another")
	}
	if !beginUpdateActivity() {
		return fmt.Errorf("wait for the update to finish before scanning folders")
	}
	ctx, cancel := context.WithCancel(context.Background())
	libraryCancel = cancel
	libraryState = libraryProgress{Running: true, Message: "Looking for game files in the chosen folder"}
	go scanLibrary(ctx, root, projects)
	return nil
}

func walkLibrary(ctx context.Context, root string, visit func(string) error) error {
	return walkLibraryExcept(ctx, root, "", visit)
}

func walkLibraryExcept(ctx context.Context, root, exclude string, visit func(string) error) error {
	count := 0
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		count++
		if count > 100000 {
			return fmt.Errorf("folder contains more than 100,000 entries; choose a smaller folder")
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if exclude != "" && insideLibraryPath(exclude, path) {
				return filepath.SkipDir
			}
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if gameExtension(path) || archiveExtension(path) {
			return visit(path)
		}
		return nil
	})
}

func scanLibrary(ctx context.Context, root string, projects []Project) {
	defer endUpdateActivity()
	defer func() { libraryMu.Lock(); libraryState.Running = false; libraryCancel = nil; libraryMu.Unlock() }()
	found := map[string]bool{}
	work, _ := filepath.Abs(getConfig().WorkDir)
	if real, e := filepath.EvalSymlinks(work); e == nil {
		work = real
	}
	err := walkLibraryExcept(ctx, root, work, func(path string) error {
		if len(found) == len(projects) {
			return fs.SkipAll
		}
		input, err := openLibraryCandidate(root, path)
		if err != nil {
			return err
		}
		defer input.Close()
		work := getConfig().WorkDir
		if err := os.MkdirAll(work, 0700); err != nil {
			return err
		}
		temp, err := os.MkdirTemp(work, ".scan-candidate-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temp)
		copy, err := os.CreateTemp(temp, "candidate-*"+importSuffix(path))
		if err != nil {
			return err
		}
		err = copyImport(ctx, copy, input, importBudget(work))
		closed := copy.Close()
		if err != nil {
			return err
		}
		if closed != nil {
			return closed
		}
		libraryMu.Lock()
		libraryState.Checked++
		libraryState.Current = filepath.Base(path)
		libraryMu.Unlock()
		for _, p := range projects {
			if found[p.ID] {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			result := checkGameFileContext(ctx, p, copy.Name())
			if result.OK {
				found[p.ID] = true
				withConfig(func(c *Config) {
					for i := range c.Projects {
						if c.Projects[i].ID == p.ID {
							c.Projects[i].GameOK = true
							c.Projects[i].GameFile = filepath.Base(path)
						}
					}
				})
				libraryMu.Lock()
				libraryState.Matched++
				libraryMu.Unlock()
			} else if ctx.Err() == nil {
				libraryMu.Lock()
				libraryState.Problems = append(libraryState.Problems, libraryProblem{filepath.Base(path), p.Game, result.Message})
				if len(libraryState.Problems) > 12 {
					libraryState.Problems = libraryState.Problems[len(libraryState.Problems)-12:]
				}
				libraryMu.Unlock()
			}
		}
		return nil
	})
	libraryMu.Lock()
	defer libraryMu.Unlock()
	libraryState.Current = ""
	switch {
	case ctx.Err() != nil:
		libraryState.Message = "Scan cancelled. Games already verified stay saved; original files were not changed."
	case err != nil:
		libraryState.Message = "Scan stopped before all folders could be checked. Check folder access or choose a smaller folder. Games already verified stay saved."
	default:
		libraryState.Message = "Scan finished. Only exact matching versions were saved. Unmatched games still need a different file or version."
	}
}
