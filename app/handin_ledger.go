package main

// The queue of verified pieces for decomp-toolkit projects. Pieces are verified one on top of the other,
// so each one is recorded as "these files went from this content to that content". Work can then leave in
// order and in small batches, and a piece whose starting point has changed is never sent unchecked.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	ledMu     sync.Mutex
	recheckAt = map[string]time.Time{} // newest code downloaded for a check; used by the work loop only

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

// recordVerified adds newly verified pieces to the queue as one step. Ready pieces that no step mentions
// come from versions of the app that kept no queue; their changes are part of this step too.
func recordVerified(id string, pieces ...string) error {
	ready := readyPieces(id)
	ledMu.Lock()
	defer ledMu.Unlock()
	l := loadLedger(id)
	known := map[string]bool{}
	for _, s := range l.Steps {
		for _, pc := range s.Pieces {
			known[pc] = true
		}
	}
	for _, pc := range pieces {
		known[pc] = true
	}
	for _, pc := range ready {
		if !known[pc.ID] {
			pieces = append(pieces, pc.ID)
		}
	}
	if len(pieces) == 0 {
		return nil
	}
	now, err := overlayNow(id)
	if err != nil {
		return err
	}
	base := readManifest(id)
	step := ledgerStep{Pieces: pieces, Before: map[string]string{}, After: map[string]string{}}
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
	l.Steps, l.Overlay = append(l.Steps, step), now
	return saveLedger(id, l)
}

type batch struct {
	Pieces  []*Piece
	Files   map[string]string // file -> SHA-1, "" = remove
	Blocked map[string]string // piece -> why it is not in this batch
	Stale   bool              // something no longer fits on the code it was checked with
}

// pickBatch takes ready steps in order, up to max pieces. A step is left out when somebody else's open
// pull request covers one of its files, and so is everything that was built on top of it.
func pickBatch(l ledger, ready map[string]*Piece, base map[string]string, claimed map[string]string, max int) batch {
	b := batch{Files: map[string]string{}, Blocked: map[string]string{}}
	skippedShared := false
	for _, s := range l.Steps {
		var mine []*Piece
		for _, id := range s.Pieces {
			if pc := ready[id]; pc != nil {
				mine = append(mine, pc)
			}
		}
		if len(mine) == 0 {
			continue
		}
		block := func(why string) {
			for _, pc := range mine {
				b.Blocked[pc.ID] = why
			}
			for rel := range s.After {
				if !claimsFile(rel) && rel != "configure.py" {
					skippedShared = true // a header can matter to any later piece
				}
			}
		}
		why := ""
		for rel := range s.After {
			if claimed[rel] != "" {
				why = "Waiting: somebody else's open pull request covers the same file."
			}
		}
		if why == "" && skippedShared {
			why = "Waiting: it builds on a piece that has to wait."
		}
		if why == "" {
			for rel, was := range s.Before {
				now, ok := b.Files[rel]
				if !ok {
					now = base[rel]
				}
				if now != was {
					why = "Waiting: it builds on a piece that has to wait."
					if len(b.Blocked) == 0 {
						b.Stale = true
					}
				}
			}
		}
		if why != "" {
			block(why)
			continue
		}
		if len(b.Pieces) > 0 && len(b.Pieces)+len(mine) > max {
			break
		}
		b.Pieces = append(b.Pieces, mine...)
		for rel, sha := range s.After {
			b.Files[rel] = sha
		}
	}
	return b
}

// checkWaitingWork runs before new work starts, after one of our pull requests was decided or the
// project changed a file we also changed. It downloads the newest code, puts the waiting pieces back on
// top and builds: only what still matches stays in the queue.
func checkWaitingWork(ctx context.Context, p Project) error {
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
	setLive("setup", "Checking your waiting pieces against the newest code of "+p.Game)
	if time.Since(recheckAt[p.ID]) > time.Hour { // not again on every retry when the project does not build
		if err := newestCode(ctx, p); err != nil {
			return err
		}
		recheckAt[p.ID] = time.Now()
	}
	keep, lost := replay(p, l, ready)
	if err := setOverlay(p.ID, nil); err != nil {
		return err
	}
	before, err := buildReport(ctx, p, false)
	if err != nil {
		return err
	}
	if len(keep) > 0 {
		fits, err := fitsNewest(ctx, p, before, keep, ready)
		if err != nil {
			return err
		}
		if len(fits) == 0 {
			for _, s := range keep {
				lost = append(lost, s.Pieces...)
			}
			if err := setOverlay(p.ID, nil); err != nil {
				return err
			}
		}
		keep = fits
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
	delete(recheckAt, p.ID)
	if err != nil {
		return err
	}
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

// fitsNewest builds the steps on the newest code and compares with the project's own result.
func fitsNewest(ctx context.Context, p Project, before *Report, keep []ledgerStep, ready map[string]*Piece) ([]ledgerStep, error) {
	try := func(steps []ledgerStep, full bool) (bool, error) {
		if err := setOverlay(p.ID, steps); err != nil {
			return false, err
		}
		after, err := buildReport(ctx, p, full)
		if ctx.Err() != nil {
			return false, ctx.Err() // paused, not a result
		}
		return err == nil && stillGood(before, after, steps, ready), nil
	}
	flips := false
	for _, s := range keep {
		_, flip := s.After["configure.py"]
		flips = flips || flip
	}
	// A finished file is only marked "Matching" when the whole game still links to the exact original.
	ok, err := try(keep, flips)
	if err != nil || ok {
		return keep, err
	}
	if flips {
		var plain []ledgerStep
		for _, s := range keep {
			delete(s.Before, "configure.py")
			delete(s.After, "configure.py")
			plain = append(plain, s)
		}
		if ok, err := try(plain, false); err != nil || ok {
			return plain, err
		}
	}
	return nil, nil // together they no longer fit; do not guess which one is at fault
}

// replay puts ready steps on top of the newest code. A step stays only if every file it changed is
// still exactly what it was checked against; "Matching" flags in configure.py are simply set again.
func replay(p Project, l ledger, ready map[string]*Piece) (keep []ledgerStep, lost []string) {
	base, now := readManifest(p.ID), map[string]string{}
	get := func(rel string) string {
		if sha, ok := now[rel]; ok {
			return sha
		}
		return base[rel]
	}
	for _, s := range l.Steps {
		var mine []string
		for _, id := range s.Pieces {
			if ready[id] != nil {
				mine = append(mine, id)
			}
		}
		if len(mine) == 0 {
			continue
		}
		n := ledgerStep{Pieces: mine, Before: map[string]string{}, After: map[string]string{}}
		fits := true
		for rel, was := range s.Before {
			if get(rel) == was {
				n.Before[rel], n.After[rel] = was, s.After[rel]
				continue
			}
			sha := ""
			if rel == "configure.py" {
				sha = flipAgain(p, get(rel), ready[mine[0]].Source)
			}
			if sha == "" {
				fits = false
				break
			}
			if sha != get(rel) {
				n.Before[rel], n.After[rel] = get(rel), sha
			}
		}
		if !fits || len(n.After) == 0 {
			lost = append(lost, mine...)
			continue
		}
		for rel, sha := range n.After {
			now[rel] = sha
		}
		keep = append(keep, n)
	}
	return keep, lost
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
