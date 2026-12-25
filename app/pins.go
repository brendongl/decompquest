package main

// Building a decomp-toolkit project runs that project's own Python on this computer. So the project list names one
// exact commit for each of them, the newest whose build scripts were checked (docs/service.md, "Checked commits"),
// and nothing else is built. The N64 and PS2 adapters are tied to one commit inside the app, and Champions of
// Norrath's repository holds data only: the program that reads it is tied to one commit as well.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

const pinKey = "__pin" // in manifest.json: the checked commit this copy was downloaded as

func needsPin(p Project) bool {
	_, adapted := recipes.Lookup(p.Repo)
	return !adapted && !isDD(p)
}

// noPin: nobody may build this project yet.
func noPin(p Project) bool { return needsPin(p) && !fullCommit.MatchString(p.Pin) }

// codeChecked: the copy on this computer came from a checked commit, today's or an earlier one.
func codeChecked(p Project) bool {
	if !needsPin(p) {
		return true
	}
	m := readManifest(p.ID)
	commit := m["__commit"]
	return !noPin(p) && commit != "" && (commit == p.Pin || commit == m[pinKey])
}

func uncheckedError(p Project) error {
	return fmt.Errorf("the build steps of this copy of %s have not been checked, so DecompQuest did not run them. Your finished pieces are safe. It continues when a checked version is ready", p.Game)
}

// parkedError: this copy is newer than the checked code and holds finished work that may not fit older code.
var errParked = errors.New("waiting for a newer checked version of this game's code. Your finished pieces are safe and stay as they are")

// moveToChecked replaces a copy from before there were checked commits. Finished pieces are never put on older code:
// if this copy is newer than the checked one, everything stays until the checked one has caught up.
func moveToChecked(p Project) error {
	if noPin(p) {
		return uncheckedError(p)
	}
	if codeChecked(p) || !fileExists(manifestPath(p.ID)) {
		return nil
	}
	ready, sent := len(readyPieces(p.ID)) > 0, false
	stMu.Lock()
	for _, pc := range st.Pieces {
		sent = sent || pc.Project == p.ID && pc.Status == "sent"
	}
	stMu.Unlock()
	if !ready && !sent {
		return startFresh(p.ID) // nothing to lose: the checked code is downloaded next
	}
	how, err := githubClient().Relation(p.Repo, p.Pin, manifestCommit(p.ID))
	if err != nil {
		return err
	}
	if sent || how != "behind" && how != "identical" {
		return errParked
	}
	markRecheck(p.ID) // the usual way to put waiting pieces on newer code
	return nil
}

// waitParked keeps the shift alive without trying again every minute.
func waitParked(ctx context.Context, p Project) {
	setLive("waiting", "Paused for "+p.Game+": "+errParked.Error()+". You can pick another game meanwhile.")
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Minute):
	}
}

type movedFiles struct {
	at     time.Time
	commit string
	files  map[string]bool
}

var (
	movedMu   sync.Mutex
	movedSeen = map[string]movedFiles{}
)

// changedSincePin lists files the team changed after the checked commit. A piece in one of them would be made for
// old code. If GitHub cannot say, nothing is skipped: the same question is asked again before anything is sent.
func changedSincePin(p Project) map[string]bool {
	if !needsPin(p) {
		return nil
	}
	commit := manifestCommit(p.ID)
	movedMu.Lock()
	defer movedMu.Unlock()
	if m := movedSeen[p.ID]; m.commit == commit && time.Since(m.at) < time.Hour {
		return m.files
	}
	m := movedFiles{at: time.Now(), commit: commit, files: map[string]bool{}}
	if list, _, err := githubClient().ChangedSince(p.Repo, commit, p.Branch); err == nil {
		for _, rel := range list {
			m.files[rel] = true
		}
	}
	movedSeen[p.ID] = m
	return m.files
}
