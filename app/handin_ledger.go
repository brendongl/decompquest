package main

// The queue of verified pieces for decomp-toolkit projects. Pieces are verified one on top of the other,
// so each one is recorded as "these files went from this content to that content". Work can then leave in
// order and in small batches, and a piece whose starting point has changed is never sent unchecked.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

type ledgerStep struct {
	Pieces []string          `json:"pieces"` // one, except for work verified by versions without this file
	Before map[string]string `json:"before"` // file -> SHA-1, "" = not there
	After  map[string]string `json:"after"`
}

type ledger struct {
	Steps   []ledgerStep      `json:"steps"`
	Overlay map[string]string `json:"overlay"` // all changed files after the last step
	Recheck bool              `json:"recheck"` // the project moved: check again on its newest code first
}

var (
	ledMu       sync.Mutex
	recheckAt   = map[string]time.Time{} // newest code downloaded for a check; used by the work loop only
	recheckNext = map[string]time.Time{} // after a problem, not before this; used by the work loop only

	// The two steps that need the network and the project's own compiler; tests replace them.
	newestCode = func(ctx context.Context, p Project) error {
		if err := ensureBuildTools(); err != nil {
			return err
		}
		_, err := fetchProject(ctx, p)
		return err
	}
	buildReport = func(ctx context.Context, p Project, full bool) (*Report, error) {
		if err := syncTree(p.ID, verifyDir(p.ID), desired(p.ID)); err != nil {
			return nil, err
		}
		if err := buildIn(ctx, p, verifyDir(p.ID), full, liveLog); err != nil {
			return nil, err
		}
		return readReportIn(p, verifyDir(p.ID))
	}
)

func ledgerDir(id string) string  { return filepath.Join(projDir(id), "handin") }
func ledgerPath(id string) string { return filepath.Join(ledgerDir(id), "queue.json") }
func ledgerBlob(id, sha string) string {
	return filepath.Join(ledgerDir(id), "files", filepath.Base(sha))
}

func loadLedger(id string) ledger {
	var l ledger
	if b, err := os.ReadFile(ledgerPath(id)); err == nil {
		_ = json.Unmarshal(b, &l)
	}
	if l.Overlay == nil {
		l.Overlay = map[string]string{}
	}
	return l
}

func saveLedger(id string, l ledger) error {
	if err := os.MkdirAll(filepath.Join(ledgerDir(id), "files"), 0o755); err != nil {
		return err
	}
	b, _ := json.Marshal(l)
	return writeFileAtomic(ledgerPath(id), b)
}

func markRecheck(id string) {
	ledMu.Lock()
	defer ledMu.Unlock()
	l := loadLedger(id)
	l.Recheck = true
	if err := saveLedger(id, l); err != nil {
		logf("hand-in queue %s: %v", id, err)
	}
}

func readManifest(id string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(manifestPath(id)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// overlayNow describes every file our accepted work changes, keeping a copy of each content.
func overlayNow(id string) (map[string]string, error) {
	out := map[string]string{}
	var failed error
	walkTracked(acceptedDir(id), func(rel, abs string) {
		if rel == ".deleted.json" || strings.HasSuffix(rel, ".tmp") {
			return
		}
		sha := fileSHA1(abs)
		if sha == "" {
			failed = fmt.Errorf("%s could not be read", rel)
			return
		}
		out[rel] = sha
		if keep := ledgerBlob(id, sha); !fileExists(keep) {
			_ = os.MkdirAll(filepath.Dir(keep), 0o755)
			if err := copyFile(abs, keep); err != nil {
				failed = err
			}
		}
	})
	for rel := range readDeleted(id) {
		out[rel] = ""
	}
	return out, failed
}

// recordVerified adds newly verified pieces to the queue. Ready pieces that no step mentions come from
// versions of the app that kept no queue; they are added too, split up as far as is safe.
func recordVerified(id string, pieces ...string) error {
	stMu.Lock()
	byID, order := map[string]*Piece{}, []string{}
	for _, pc := range st.Pieces {
		if pc.Project == id {
			byID[pc.ID] = pc
			if pc.Status == "ready" {
				order = append(order, pc.ID)
			}
		}
	}
	stMu.Unlock()
	ledMu.Lock()
	defer ledMu.Unlock()
	l := loadLedger(id)
	known := map[string]bool{}
	for _, s := range l.Steps {
		for _, pc := range s.Pieces {
			known[pc] = true
		}
	}
	var fresh []*Piece
	for _, pc := range append(order, pieces...) {
		if !known[pc] && byID[pc] != nil {
			known[pc] = true
			fresh = append(fresh, byID[pc])
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	now, err := overlayNow(id)
	if err != nil {
		return err
	}
	base := readManifest(id)
	step := ledgerStep{Pieces: pieceIDs(fresh), Before: map[string]string{}, After: map[string]string{}}
	for rel, sha := range now {
		was, ok := l.Overlay[rel]
		if !ok {
			was = base[rel]
		}
		if was != sha {
			step.Before[rel], step.After[rel] = was, sha
		}
	}
	// A file that went back to the project's own version is no longer in the accepted folder.
	for rel, was := range l.Overlay {
		if _, still := now[rel]; !still && was != base[rel] {
			step.Before[rel], step.After[rel] = was, base[rel]
		}
	}
	l.Steps, l.Overlay = append(l.Steps, splitStep(Project{ID: id}, step, fresh)...), now
	return saveLedger(id, l)
}

func pieceIDs(pieces []*Piece) []string {
	var out []string
	for _, pc := range pieces {
		out = append(out, pc.ID)
	}
	return out
}

var includeLine = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*include[ \t]*["<]([^">]+)[">]`)

// includedFiles follows #include lines from file through the project's tree. A name that fits several
// headers counts as all of them.
func includedFiles(tree map[string]string, file string) map[string]bool {
	byName := map[string][]string{}
	for rel := range tree {
		name := strings.ToLower(path.Base(rel))
		byName[name] = append(byName[name], rel)
	}
	seen, next := map[string]bool{file: true}, []string{file}
	for len(next) > 0 {
		text, _ := os.ReadFile(tree[next[0]])
		next = next[1:]
		for _, m := range includeLine.FindAllStringSubmatch(string(text), -1) {
			want := strings.ToLower(strings.ReplaceAll(m[1], "\\", "/"))
			for _, rel := range byName[path.Base(want)] {
				fits := strings.Contains(want, "./") || strings.HasSuffix("/"+strings.ToLower(rel), "/"+want)
				if fits && !seen[rel] {
					seen[rel] = true
					next = append(next, rel)
				}
			}
		}
	}
	return seen
}

// splitStep divides work that was saved as one lump. Pieces stay together when they share a source file
// or a changed header, directly or through other headers: then neither was checked without the other.
// If any change cannot be traced to a piece, the lump stays whole.
func splitStep(p Project, step ledgerStep, pieces []*Piece) []ledgerStep {
	whole := []ledgerStep{step}
	if len(pieces) < 2 {
		return whole
	}
	const flags = "configure.py"
	tree, owner := desired(p.ID), map[string]int{} // changed file -> group
	group := make([]int, len(pieces))
	join := func(a, b int) {
		for i := range group {
			if group[i] == a {
				group[i] = b
			}
		}
		for rel := range owner {
			if owner[rel] == a {
				owner[rel] = b
			}
		}
	}
	for i := range pieces {
		group[i] = i
	}
	for i, pc := range pieces {
		for rel := range includedFiles(tree, pc.Source) {
			if _, changed := step.After[rel]; !changed && rel != pc.Source {
				continue
			}
			if g, taken := owner[rel]; taken {
				join(g, group[i])
			}
			owner[rel] = group[i]
		}
	}
	for rel := range step.After {
		if _, ok := owner[rel]; !ok && rel != flags {
			return whole
		}
	}
	var out []ledgerStep
	running, final := step.Before[flags], step.After[flags]
	seen := map[int]bool{}
	for _, g := range group { // in the order of each group's first piece
		if seen[g] {
			continue
		}
		seen[g] = true
		s := ledgerStep{Before: map[string]string{}, After: map[string]string{}}
		for i, pc := range pieces {
			if group[i] == g {
				s.Pieces = append(s.Pieces, pc.ID)
			}
		}
		for rel := range step.After {
			if o, ok := owner[rel]; ok && o == g && rel != flags {
				s.Before[rel], s.After[rel] = step.Before[rel], step.After[rel]
			}
		}
		if final != "" {
			next := running
			for i, pc := range pieces {
				if group[i] == g && flipAgain(p, final, pc.Source) == final {
					if next = flipAgain(p, next, pc.Source); next == "" {
						return whole
					}
				}
			}
			if next != running {
				s.Before[flags], s.After[flags], running = running, next, next
			}
		}
		if len(s.After) == 0 {
			return whole
		}
		out = append(out, s)
	}
	if final != running {
		return whole // configure.py holds more than "Matching" flags
	}
	return out
}

type batch struct {
	Pieces  []*Piece
	Files   map[string]string // file -> SHA-1, "" = remove
	Blocked map[string]string // piece -> why it is not in this batch
	Why     string            // the first of those reasons
	Held    bool              // that reason is the team's own limit
	Stale   bool              // something no longer fits on the code it was checked with
}

// pickBatch takes ready steps in order, up to max pieces. A step is left out when somebody else covers
// one of its files or it is larger than the team takes, and so is everything that was built on top of it.
func pickBatch(p Project, l ledger, ready map[string]*Piece, base map[string]string, taken func(string) string, max int) batch {
	b := batch{Files: map[string]string{}, Blocked: map[string]string{}}
	skipped := map[string]bool{} // changed headers and other shared files that are not in this batch
	needsSkipped := func(pieces []*Piece) bool {
		if len(skipped) == 0 {
			return false
		}
		tree := desired(p.ID)
		used := map[string]bool{}
		for _, pc := range pieces {
			for rel := range includedFiles(tree, pc.Source) {
				used[rel] = true
			}
		}
		for rel := range skipped {
			if _, there := tree[rel]; used[rel] || !there || !isCSource(rel) { // a list or a removed file can matter to anything
				return true
			}
		}
		return false
	}
	get := func(rel string) string {
		if sha, ok := b.Files[rel]; ok {
			return sha
		}
		return base[rel]
	}
	for _, s := range l.Steps {
		mine := stillReady(s, ready)
		if len(mine) == 0 {
			continue
		}
		why, held := "", false
		for rel := range s.After {
			if w := taken(rel); w != "" {
				why = w
			}
		}
		if why == "" && len(mine) > max {
			held, why = true, fmt.Sprintf("Waiting: %d pieces belong together, and this team takes at most %d at a time.", len(mine), max)
		}
		n, fits := place(p, s, mine, get)
		if why == "" && (!fits || needsSkipped(mine)) {
			why = "Waiting: it builds on a piece that has to wait."
			b.Stale = b.Stale || len(b.Blocked) == 0
		}
		if why != "" {
			if b.Why == "" {
				b.Why, b.Held = why, held
			}
			for _, pc := range mine {
				b.Blocked[pc.ID] = why
			}
			for rel := range s.After {
				if !claimsFile(rel) && rel != "configure.py" {
					skipped[rel] = true
				}
			}
			continue
		}
		if len(b.Pieces) > 0 && len(b.Pieces)+len(mine) > max {
			break
		}
		b.Pieces = append(b.Pieces, mine...)
		for rel, sha := range n.After {
			b.Files[rel] = sha
		}
	}
	return b
}

func stillReady(s ledgerStep, ready map[string]*Piece) []*Piece {
	var out []*Piece
	for _, id := range s.Pieces {
		if pc := ready[id]; pc != nil {
			out = append(out, pc)
		}
	}
	return out
}

// place puts a step on top of the files get describes. It fits only if every file it changed is still
// exactly what it was checked against; "Matching" flags in configure.py are simply set again.
func place(p Project, s ledgerStep, pieces []*Piece, get func(string) string) (ledgerStep, bool) {
	n := ledgerStep{Pieces: pieceIDs(pieces), Before: map[string]string{}, After: map[string]string{}}
	for rel, was := range s.Before {
		now := get(rel)
		if now == was {
			n.Before[rel], n.After[rel] = was, s.After[rel]
			continue
		}
		if rel != "configure.py" {
			return n, false
		}
		sha := now
		for _, pc := range pieces {
			if flipAgain(p, s.After[rel], pc.Source) != s.After[rel] {
				continue // this step did not set a flag for that file
			}
			if sha = flipAgain(p, sha, pc.Source); sha == "" {
				return n, false
			}
		}
		if sha != now {
			n.Before[rel], n.After[rel] = now, sha
		}
	}
	return n, len(n.After) > 0
}

// checkWaitingWork runs before new work starts, after one of our pull requests was decided or the
// project changed a file we also changed. It downloads the newest code, puts the waiting pieces back on
// top and builds: only what still matches stays in the queue.
func checkWaitingWork(ctx context.Context, p Project) error {
	if !isDD(p) { // work from versions without a queue joins it before anything is built on top
		if err := recordVerified(p.ID); err != nil {
			return err
		}
	}
	if err := moveToChecked(ctx, p); err != nil {
		return err
	}
	ledMu.Lock()
	l := loadLedger(p.ID)
	ledMu.Unlock()
	if !l.Recheck {
		return nil
	}
	ready := map[string]*Piece{}
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Project != p.ID {
			continue
		}
		if pc.Status == "sent" { // still being reviewed; it stays part of the picture
			stMu.Unlock()
			return nil
		}
		if pc.Status == "ready" {
			ready[pc.ID] = pc
		}
	}
	stMu.Unlock()
	if len(ready) == 0 {
		return startFresh(p.ID)
	}
	if isDD(p) { // every file is compiled again when it is sent; only the project copy needs refreshing
		ledMu.Lock()
		defer ledMu.Unlock()
		_ = os.Remove(manifestPath(p.ID))
		l.Recheck = false
		return saveLedger(p.ID, l)
	}
	if _, pinned := recipes.Lookup(p.Repo); pinned || !gameReady(p) {
		return nil
	}
	if p.Pin != "" && parkedOn[p.ID] == p.Pin { // nothing new to try since the last look
		return errParked
	}
	setLive("setup", "Checking your waiting pieces against the newest code of "+p.Game)
	if time.Since(recheckAt[p.ID]) > time.Hour { // not again on every retry when the project does not build
		if err := newestCode(ctx, p); err != nil {
			return err
		}
		recheckAt[p.ID] = time.Now()
	}
	if _, lost := replay(p, l, ready); checkedCodeLags(p, l.Steps, lost) {
		parkedOn[p.ID] = p.Pin
		return errParked
	}
	done := false
	defer func() { // whatever stopped us, the finished files stay in place until they were really checked
		if !done {
			if err := setOverlay(p.ID, []ledgerStep{{After: l.Overlay}}); err != nil {
				logf("%s: %v", p.ID, err) // the queue still holds every file
			}
		}
	}()
	if err := setOverlay(p.ID, nil); err != nil {
		return err
	}
	before, err := buildReport(ctx, p, false)
	if err != nil {
		return err
	}
	keep, lost, err := fitsNewest(ctx, p, before, l.Steps, ready)
	if err != nil {
		return err
	}
	if err := setOverlay(p.ID, keep); err != nil {
		return err
	}
	ledMu.Lock()
	next := ledger{Steps: keep, Overlay: map[string]string{}}
	for _, s := range keep {
		for rel, sha := range s.After {
			next.Overlay[rel] = sha
		}
	}
	err = saveLedger(p.ID, next)
	ledMu.Unlock()
	if err != nil {
		return err
	}
	done = true
	delete(recheckAt, p.ID)
	withState(func() {
		for _, id := range lost {
			if pc := ready[id]; pc != nil {
				pc.Status, pc.Note, pc.Attempts = "tricky", "The team changed this part of the game since. It was not sent and will be worked on again.", 0
				if f, ok := before.Fns[pc.Unit+"|"+pc.Function]; ok {
					pc.Match = f.Match
					if f.Match >= 100 {
						pc.Status, pc.Note = "declined", "Somebody else matched it first"
					}
				}
			}
		}
	})
	return nil
}

// passing: the computer had a problem, which says nothing about the work.
func passing(err error) bool {
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, sign := range []string{"no space left", "not enough space", "disk quota", "disk full", "cannot allocate memory", "out of memory", "too many open files", "resource temporarily unavailable", "input/output error"} {
		if strings.Contains(text, sign) {
			return true
		}
	}
	return false
}

// fitsNewest finds the steps that still work on the newest code. It tries them together first, then
// halves the group until the step at fault is alone. Only that step is lost, and what was built on it.
// An error means nothing was decided and everything keeps waiting.
func fitsNewest(ctx context.Context, p Project, before *Report, steps []ledgerStep, ready map[string]*Piece) (keep []ledgerStep, lost []string, err error) {
	build := func(steps []ledgerStep, full bool) (*Report, error) {
		if err := setOverlay(p.ID, steps); err != nil {
			return nil, err
		}
		return buildReport(ctx, p, full)
	}
	try := func(steps []ledgerStep) (bool, error) {
		full := false // a "Matching" flag is only right when the whole game still links to the exact original
		for _, s := range steps {
			_, flag := s.After["configure.py"]
			full = full || flag
		}
		after, err := build(steps, full)
		if err != nil && ctx.Err() == nil && !passing(err) {
			// Is it the work or the computer? The project's own code must build now, and this must fail again.
			if _, broken := build(nil, false); broken != nil {
				return false, broken
			}
			if after, err = build(steps, full); err != nil && !passing(err) && ctx.Err() == nil {
				return false, nil
			}
		}
		if ctx.Err() != nil {
			return false, ctx.Err() // paused, not a result
		}
		if err != nil {
			return false, err
		}
		return stillGood(before, after, steps, ready), nil
	}
	var add func(steps []ledgerStep) error
	add = func(steps []ledgerStep) error {
		placed, gone := replayOn(p, keep, steps, ready)
		lost = append(lost, gone...)
		if len(placed) == 0 {
			return nil
		}
		ok, err := try(append(slices.Clone(keep), placed...))
		if err != nil {
			return err
		}
		if ok {
			keep = append(keep, placed...)
			return nil
		}
		if len(placed) > 1 {
			if err := add(placed[:len(placed)/2]); err != nil {
				return err
			}
			return add(placed[len(placed)/2:])
		}
		one := placed[0]
		if _, flag := one.After["configure.py"]; flag && len(one.After) > 1 {
			delete(one.Before, "configure.py") // the piece may be fine and only the flag premature
			delete(one.After, "configure.py")
			if ok, err := try(append(slices.Clone(keep), one)); err != nil {
				return err
			} else if ok {
				keep = append(keep, one)
				return nil
			}
		}
		lost = append(lost, one.Pieces...)
		return nil
	}
	err = add(steps)
	return keep, lost, err
}

// replay puts ready steps on top of the newest code.
func replay(p Project, l ledger, ready map[string]*Piece) (keep []ledgerStep, lost []string) {
	return replayOn(p, nil, l.Steps, ready)
}

// replayOn does so on top of steps that are already there. It returns the steps that fit and the pieces
// of those that do not.
func replayOn(p Project, there, steps []ledgerStep, ready map[string]*Piece) (keep []ledgerStep, lost []string) {
	base, now := readManifest(p.ID), map[string]string{}
	get := func(rel string) string {
		if sha, ok := now[rel]; ok {
			return sha
		}
		return base[rel]
	}
	for _, s := range there {
		for rel, sha := range s.After {
			now[rel] = sha
		}
	}
	for _, s := range steps {
		mine := stillReady(s, ready)
		if len(mine) == 0 {
			continue
		}
		n, fits := place(p, s, mine, get)
		if !fits {
			lost = append(lost, pieceIDs(mine)...)
			continue
		}
		for rel, sha := range n.After {
			now[rel] = sha
		}
		keep = append(keep, n)
	}
	return keep, lost
}

// projectsToCheck lists projects other than current whose finished pieces wait for a check: the user
// switched to another game, or that game needs no more work.
func projectsToCheck(current string) []Project {
	var ids []string
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Status == "ready" && pc.Project != current && !slices.Contains(ids, pc.Project) {
			ids = append(ids, pc.Project)
		}
	}
	stMu.Unlock()
	var out []Project
	for _, id := range ids {
		p, ok := projectByID(id)
		if !ok || !gameReady(p) || time.Now().Before(recheckNext[id]) {
			continue
		}
		if _, pinned := recipes.Lookup(p.Repo); pinned || len(ownPulls(id)) > 0 {
			continue
		}
		ledMu.Lock()
		waiting := loadLedger(id).Recheck
		ledMu.Unlock()
		if waiting {
			out = append(out, p)
		}
	}
	return out
}

// checkOthers must not keep the user's chosen game from being worked on, so a problem only postpones it.
func checkOthers(ctx context.Context, list []Project) {
	for _, p := range list {
		if ctx.Err() != nil {
			return
		}
		stMu.Lock()
		live.Project = p.ID
		stMu.Unlock()
		if err := checkWaitingWork(ctx, p); err != nil && ctx.Err() == nil {
			logf("%s: waiting pieces could not be checked: %v", p.ID, err)
			recheckNext[p.ID] = time.Now().Add(30 * time.Minute)
		}
	}
}

func flipAgain(p Project, sha, source string) string {
	dir := filepath.Join(projDir(p.ID), "stage", "flip")
	_ = os.RemoveAll(dir)
	if os.MkdirAll(dir, 0o755) != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	from, file := ledgerBlob(p.ID, sha), filepath.Join(dir, "configure.py")
	if !fileExists(from) {
		from = filepath.Join(baseDir(p.ID), "configure.py")
	}
	if copyFile(from, file) != nil || fileSHA1(file) != sha {
		return ""
	}
	if _, ok := tryFlipMatching(p, dir, source); !ok {
		return sha // the team set it already
	}
	next := fileSHA1(file)
	if next == "" || copyFile(file, ledgerBlob(p.ID, next)) != nil {
		return ""
	}
	return next
}

// setOverlay rewrites the accepted folder to hold exactly these steps.
func setOverlay(id string, steps []ledgerStep) error {
	files, gone := map[string]string{}, map[string]bool{}
	for _, s := range steps {
		for rel, sha := range s.After {
			files[rel] = sha
		}
	}
	handMu.Lock()
	defer handMu.Unlock()
	if err := os.RemoveAll(acceptedDir(id)); err != nil {
		return err
	}
	for rel, sha := range files {
		if sha == "" {
			gone[rel] = true
			continue
		}
		to := filepath.Join(acceptedDir(id), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := copyFile(ledgerBlob(id, sha), to); err != nil {
			return err
		}
	}
	writeDeleted(id, gone)
	if len(readDeleted(id)) != len(gone) {
		return fmt.Errorf("the list of removed files could not be saved")
	}
	return nil
}

func stillGood(before, after *Report, keep []ledgerStep, ready map[string]*Piece) bool {
	for _, s := range keep {
		for _, id := range s.Pieces {
			if f, ok := after.Fns[ready[id].Unit+"|"+ready[id].Function]; !ok || f.Match < 100 {
				return false
			}
		}
	}
	for k, b := range before.Fns {
		if a, ok := after.Fns[k]; !ok || a.Match+0.0001 < b.Match {
			return false
		}
	}
	return after.TotalCode == before.TotalCode
}

// startFresh: nothing of ours is waiting, so the next pull request starts from the project's newest
// code and does not send old work again.
func startFresh(id string) error {
	handMu.Lock()
	defer handMu.Unlock()
	ledMu.Lock()
	defer ledMu.Unlock()
	if err := os.RemoveAll(acceptedDir(id)); err != nil {
		return err
	}
	_ = os.Remove(manifestPath(id)) // the newest code is downloaded before the next piece
	return os.RemoveAll(ledgerDir(id))
}
