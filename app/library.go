package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type libraryProgress struct {
	Running  bool             `json:"running"`
	Done     bool             `json:"done"` // a scan reached the end since the app opened
	Checked  int              `json:"checked"`
	Matched  int              `json:"matched"` // different games, not files or teams
	Current  string           `json:"current"`
	Message  string           `json:"message"`
	Matches  []libraryMatch   `json:"matches"`
	Problems []libraryProblem `json:"problems,omitempty"`
	Import   importProgress   `json:"import"`
}

// libraryMatch says that a file on this computer is the version a project needs.
type libraryMatch struct {
	ID    string `json:"id"`
	File  string `json:"file"`
	Exact bool   `json:"exact"` // the game program was checked byte for byte, not only its label

	root, path string // where to read it from later; never sent to the page
	size       int64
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
	s.Matches = append([]libraryMatch{}, s.Matches...)
	s.Import.Items = append([]importItem{}, s.Import.Items...)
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

// checkLibraryRoot resolves one folder the player chose.
func checkLibraryRoot(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("choose a full folder path on the computer running DecompQuest")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("cannot open that folder; check that the drive or network share is connected")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("choose a folder, not a file")
	}
	if insideLibraryPath(libraryWorkDir(), root) {
		return "", fmt.Errorf("choose your original game folder, not DecompQuest's work folder; saved game copies are already checked")
	}
	return root, nil
}

func libraryWorkDir() string {
	work, _ := filepath.Abs(getConfig().WorkDir)
	if real, e := filepath.EvalSymlinks(work); e == nil {
		work = real
	}
	return work
}

// startLibrary looks through the chosen folders for every game that works on
// this computer. Nothing has to be picked first and nothing is copied yet.
func startLibrary(folders ...string) error {
	var roots []string
	for _, folder := range folders {
		root, err := checkLibraryRoot(folder)
		if err != nil {
			return err
		}
		roots = append(roots, root)
	}
	roots = outerFolders(roots)
	if len(roots) == 0 {
		return fmt.Errorf("choose a folder to look in first")
	}
	if len(roots) > 20 {
		return fmt.Errorf("choose 20 folders or fewer")
	}
	projects := availableProjects()
	if len(projects) == 0 {
		return fmt.Errorf("the game list is empty; check the internet connection and restart DecompQuest")
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if libraryState.Running {
		return fmt.Errorf("a folder scan is already running; cancel it before starting another")
	}
	if libraryState.Import.Running {
		return fmt.Errorf("wait until your games are copied in before starting another scan")
	}
	if !beginUpdateActivity() {
		return fmt.Errorf("wait for the update to finish before scanning folders")
	}
	ctx, cancel := context.WithCancel(context.Background())
	libraryCancel = cancel
	libraryState = libraryProgress{Running: true, Message: "Looking for games", Import: libraryState.Import}
	go scanLibrary(ctx, roots, projects)
	return nil
}

// outerFolders drops repeated folders and folders inside another chosen one.
func outerFolders(roots []string) (out []string) {
	for i, root := range roots {
		keep := true
		for j, other := range roots {
			if i != j && insideLibraryPath(other, root) && (other != root || j < i) {
				keep = false
			}
		}
		if keep {
			out = append(out, root)
		}
	}
	return out
}

func walkLibrary(ctx context.Context, root string, visit func(string) error) error {
	return walkLibraryExcept(ctx, root, "", visit, nil)
}

// walkLibraryExcept visits every file below root. A folder or file below it that cannot be opened is passed to
// unreadable and skipped, so one locked folder does not end the scan.
func walkLibraryExcept(ctx context.Context, root, exclude string, visit func(string) error, unreadable func(string)) error {
	count := 0
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root || unreadable == nil {
				return err
			}
			unreadable(path)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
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

func scanLibrary(ctx context.Context, roots []string, projects []Project) {
	defer endUpdateActivity()
	defer func() {
		libraryMu.Lock()
		libraryState.Running = false
		if libraryCancel != nil {
			libraryCancel()
		}
		libraryCancel = nil
		libraryMu.Unlock()
	}()
	work := libraryWorkDir()
	var err error
	for _, root := range roots {
		root := root
		err = walkLibraryExcept(ctx, root, work, func(path string) error {
			libraryMu.Lock()
			libraryState.Checked++
			libraryState.Current = filepath.Base(path)
			libraryMu.Unlock()
			// One unreadable file must not hide the rest of the collection.
			if err := scanLibraryFile(ctx, root, path, projects); err != nil && ctx.Err() == nil {
				addLibraryProblem(libraryProblem{File: filepath.Base(path), Message: err.Error()})
			}
			return ctx.Err()
		}, func(path string) {
			addLibraryProblem(libraryProblem{File: filepath.Base(path), Message: "DecompQuest is not allowed to open this, so it was skipped. The rest was checked."})
		})
		if err != nil && ctx.Err() == nil && len(roots) > 1 {
			// Another chosen folder can still hold the game.
			addLibraryProblem(libraryProblem{File: filepath.Base(root), Message: "This folder could not be checked completely: " + tail(err.Error(), 180)})
			err = nil
		}
		if err != nil {
			break
		}
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	libraryState.Current = ""
	switch {
	case ctx.Err() != nil:
		libraryState.Message = "Scan cancelled. Your files were not changed."
	case err != nil:
		libraryState.Done = true
		libraryState.Message = "The scan stopped early: a folder could not be opened, or it holds more than 100,000 files. Try a smaller folder. Your files were not changed."
	default:
		libraryState.Done = true
		libraryState.Message = "Scan finished. Your files were not changed."
	}
}

func addLibraryProblem(p libraryProblem) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	libraryState.Problems = append(libraryState.Problems, p)
	if len(libraryState.Problems) > 12 {
		libraryState.Problems = libraryState.Problems[len(libraryState.Problems)-12:]
	}
}

// addLibraryMatch keeps the first file for each project, unless a later one was
// checked more thoroughly.
func addLibraryMatch(m libraryMatch) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	found := false
	for i, old := range libraryState.Matches {
		if old.ID == m.ID {
			found = true
			if m.Exact && !old.Exact {
				libraryState.Matches[i] = m
			}
		}
	}
	if !found {
		libraryState.Matches = append(libraryState.Matches, m)
	}
	games := map[string]bool{}
	for _, m := range libraryState.Matches {
		key := m.ID
		if p, ok := projectByID(m.ID); ok && p.SHA1 != "" {
			key = strings.ToLower(p.SHA1)
		}
		games[key] = true
	}
	libraryState.Matched = len(games)
}

func setLibraryMessage(message string) {
	libraryMu.Lock()
	libraryState.Message = message
	libraryMu.Unlock()
}

// scanLibraryFile takes a cheap look first and opens the file further only when
// its game code belongs to a listed project.
func scanLibraryFile(ctx context.Context, root, path string, projects []Project) error {
	input, err := openLibraryCandidate(root, path)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("This file could not be opened. Check that you are allowed to read it.")
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return fmt.Errorf("This file could not be opened. Check that you are allowed to read it.")
	}
	base := libraryMatch{File: filepath.Base(path), root: root, path: path, size: info.Size()}
	if archiveExtension(path) {
		return scanLibraryArchive(ctx, input, base, projects)
	}
	id, err := identifyGame(ctx, path, input)
	if err != nil {
		return err
	}
	pinned, err := pinnedLibraryPath(input)
	if err != nil {
		return fmt.Errorf("This file could not be opened. Check that you are allowed to read it.")
	}
	matches, problem, err := matchIdentity(ctx, id, pinned, projects)
	recordLibraryResult(base, matches, problem)
	return err
}

func scanLibraryArchive(ctx context.Context, input *os.File, base libraryMatch, projects []Project) error {
	ids, known, err := peekArchive(ctx, base.File, input, base.size)
	if err == nil && !known {
		var pinned string
		if pinned, err = pinnedLibraryPath(input); err == nil {
			ids, err = peekSevenZip(ctx, pinned)
		}
	}
	if err != nil {
		return err
	}
	var problem *libraryProblem
	worthwhile := false
	for _, id := range ids {
		if exact := hashMatches(id.SHA1, projects); len(exact) > 0 {
			recordLibraryResult(base, exactMatches(exact), nil)
			return nil
		}
		if id.PS2 && hasConsole(projects, "PS2") {
			worthwhile = true
		}
		if id.Disc != nil {
			same, near := discCandidates(*id.Disc, projects)
			if near == nil && len(same) == 0 && problem == nil {
				near = unlistedDisc(*id.Disc)
			}
			if near != nil {
				problem = near
			}
			worthwhile = worthwhile || len(same) > 0
		}
	}
	if !worthwhile {
		recordLibraryResult(base, nil, problem)
		return nil
	}
	// Only now is unpacking worth the time and the space.
	work := getConfig().WorkDir
	if err := os.MkdirAll(work, 0700); err != nil {
		return fmt.Errorf("DecompQuest could not write to its work folder.")
	}
	temp, err := os.MkdirTemp(work, ".scan-candidate-")
	if err != nil {
		return fmt.Errorf("DecompQuest could not write to its work folder.")
	}
	defer os.RemoveAll(temp)
	copied, err := os.CreateTemp(temp, "candidate-*"+importSuffix(base.File))
	if err != nil {
		return fmt.Errorf("DecompQuest could not write to its work folder.")
	}
	_, err = input.Seek(0, 0)
	if err == nil {
		err = copyImport(ctx, copied, input, importBudget(work))
	}
	if closed := copied.Close(); err == nil {
		err = closed
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("There is not enough free space to unpack this archive. Unpack it yourself, then scan again.")
	}
	paths, err := unpackGameArchive(ctx, copied.Name(), temp, importBudget(work))
	if err != nil {
		return err
	}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		id, err := identifyGame(ctx, path, f)
		f.Close()
		if err != nil {
			return err
		}
		matches, near, err := matchIdentity(ctx, id, path, projects)
		if err != nil {
			return err
		}
		if len(matches) > 0 {
			recordLibraryResult(base, matches, nil)
			return nil
		}
		if near != nil {
			problem = near
		}
	}
	recordLibraryResult(base, nil, problem)
	return nil
}

func unlistedDisc(id discIdentity) *libraryProblem {
	if id.Title == "" {
		return nil
	}
	return &libraryProblem{Message: "\"" + id.Title + "\" is not one of the games that work yet."}
}

func hasConsole(ps []Project, console string) bool {
	for _, p := range ps {
		if strings.EqualFold(p.Console, console) {
			return true
		}
	}
	return false
}

func recordLibraryResult(base libraryMatch, matches []libraryMatch, problem *libraryProblem) {
	for _, m := range matches {
		full := base
		full.ID, full.Exact = m.ID, m.Exact
		addLibraryMatch(full)
	}
	if len(matches) > 0 {
		return
	}
	if problem == nil {
		problem = &libraryProblem{Message: "Not one of the games that work yet."}
	}
	problem.File = base.File
	addLibraryProblem(*problem)
}

func exactMatches(ps []Project) (out []libraryMatch) {
	for _, p := range ps {
		out = append(out, libraryMatch{ID: p.ID, Exact: true})
	}
	return out
}

// matchIdentity turns a cheap identity into matching projects. path must stay
// readable while it runs; it is only read.
func matchIdentity(ctx context.Context, id gameIdentity, path string, projects []Project) ([]libraryMatch, *libraryProblem, error) {
	if id.SHA1 != "" {
		return exactMatches(hashMatches(id.SHA1, projects)), nil, ctx.Err()
	}
	if id.PS2 {
		matches := matchPS2Disc(ctx, path, projects)
		return matches, nil, ctx.Err()
	}
	if id.Disc == nil {
		return nil, nil, ctx.Err()
	}
	same, near := discCandidates(*id.Disc, projects)
	if len(same) == 0 {
		if near == nil {
			near = unlistedDisc(*id.Disc)
		}
		return nil, near, ctx.Err()
	}
	sha, err := discProgramSHA1(ctx, path)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		// Offline, or no helper for this computer: the label matches, and the copy
		// step repeats the exact check before anything is used.
		logf("library: exact check postponed: %v", err)
		var likely []libraryMatch
		for _, p := range same {
			likely = append(likely, libraryMatch{ID: p.ID})
		}
		return likely, nil, nil
	}
	exact := hashMatches(sha, same)
	if len(exact) == 0 {
		return nil, &libraryProblem{Game: same[0].Game, Message: "Right game and region, but a different edition of the disc than the one the team works with."}, nil
	}
	return exactMatches(exact), nil, nil
}

func matchPS2Disc(ctx context.Context, path string, projects []Project) (out []libraryMatch) {
	for _, p := range projects {
		if p.Console != "PS2" {
			continue
		}
		serial := filepath.Base(filepath.FromSlash(p.DolPath))
		if !ps2SerialName.MatchString(serial) {
			serial = p.Version
		}
		if !ps2SerialName.MatchString(serial) {
			continue
		}
		r, err := ps2ExecutableFromISO(ctx, path, serial)
		if err != nil {
			continue
		}
		id, err := identifyGame(ctx, serial, r)
		r.Close()
		if err != nil {
			return out
		}
		if exact := strings.EqualFold(id.SHA1, p.SHA1); exact || isDD(p) {
			out = append(out, libraryMatch{ID: p.ID, Exact: exact})
		}
	}
	return out
}

// discHelperMB is the size of the decomp-toolkit download (8 to 10 MB depending
// on the computer, checked December 2026).
const discHelperMB = 9

func discHelperReady() bool { return fileExists(filepath.Join(toolsDir(), "bin", exe("dtk"))) }

// discProgramSHA1 reads only the main program out of a disc image of any
// supported format, so a 4 GB disc is checked in a moment and never copied.
func discProgramSHA1(ctx context.Context, path string) (string, error) {
	if !discHelperReady() {
		setLibraryMessage(fmt.Sprintf("Getting a small free disc reader (about %d MB, one time)", discHelperMB))
		defer setLibraryMessage("Looking for games")
	}
	dtk, err := ensureDTK(ctx)
	if err != nil {
		return "", err
	}
	temp, err := os.MkdirTemp("", "decompquest-check-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	out := filepath.Join(temp, "main.dol")
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// dtk separates the path inside the disc with a colon. A relative name keeps
	// Windows drive letters ("C:") out of it.
	cmd := newCmdContext(ctx, dtk, "vfs", "cp", "-q", "."+string(filepath.Separator)+filepath.Base(path)+":sys/main.dol", out)
	cmd.Dir = filepath.Dir(path)
	if _, err := runCaptured(cmd); err != nil {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		return "", fmt.Errorf("disc reader: %v", err)
	}
	return hashImport(ctx, out)
}

func newCmdContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	prepareCmdOS(c)
	return c
}

// pinnedLibraryPath names the file that is already open, so a folder swapped
// after the safety check cannot redirect a second read. On Windows an open file
// and its parent folders cannot be moved, so the resolved path is enough.
func pinnedLibraryPath(f *os.File) (string, error) {
	if runtime.GOOS == "linux" {
		return fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), f.Fd()), nil
	}
	return libraryHandlePath(f)
}
