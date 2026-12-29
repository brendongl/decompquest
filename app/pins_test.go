package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const olderCommit = "0123456789abcdef0123456789abcdef01234567"

func TestNothingIsBuiltWithoutACheckedCommit(t *testing.T) {
	setupHandIn(t)
	ctx, ran := context.Background(), filepath.Join(t.TempDir(), "ran")
	p := Project{ID: "game", Game: "Quest", Repo: "them/game", Branch: "main", Supported: true, Report: "report.json"}
	_ = os.MkdirAll(baseDir("game"), 0o755)
	script := fmt.Sprintf("open(%q, 'w').write('x')\n", filepath.ToSlash(ran))
	if err := os.WriteFile(filepath.Join(baseDir("game"), "configure.py"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	copyOf := func(manifest string) {
		if err := os.WriteFile(manifestPath("game"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(name string) {
		t.Helper()
		if err := buildIn(ctx, p, baseDir("game"), false, func(string) {}); err == nil || !strings.Contains(err.Error(), "have not been checked") {
			t.Errorf("%s: %v", name, err)
		}
		if fileExists(ran) {
			t.Errorf("%s: the project's script ran", name)
		}
	}
	copyOf(`{"__commit":"` + testPin + `"}`)
	refused("no checked commit at all")
	if projectAvailable(p) || laterReason(p) == "" {
		t.Error("offered without a checked commit")
	}
	if _, err := fetchProject(ctx, p); err == nil || !strings.Contains(err.Error(), "have not been checked") {
		t.Errorf("downloaded without a checked commit: %v", err)
	}
	p.Pin = testPin
	copyOf(`{"__commit":"` + olderCommit + `"}`)
	refused("a copy from before there were checked commits")
	copyOf(`{}`)
	refused("a copy without a record")
	copyOf(`{"__commit":"` + olderCommit + `","__pin":"` + olderCommit + `"}`)
	if !codeChecked(p) {
		t.Error("an earlier checked commit stays good while waiting pieces need it")
	}
}

func TestOtherAdaptersKeepTheirOwnPins(t *testing.T) {
	for _, repo := range []string{"Teraunce/Gex64Decomp", "ensapra/champions-of-norrath"} {
		p := applyProjectRecipe(Project{ID: "x", Repo: repo, AIPolicy: "assisted"})
		if noPin(p) || projectAvailable(p) != p.Supported {
			t.Errorf("%s must not need a checked commit in the project list", repo)
		}
	}
}

func bytesOf(path string) []byte { b, _ := os.ReadFile(path); return b }

// An install from before there were checked commits.
func oldCopy(t *testing.T, stands string) (*handInFixture, *standIn) {
	f, c := useStandIn(t, map[string]string{"src/a.c": "a\n", "src/b.c": "b\n"})
	disableHandIn = true
	t.Cleanup(func() { parkedOn, movedSeen = map[string]string{}, map[string]movedFiles{} })
	if err := os.WriteFile(manifestPath("game"), []byte(strings.Replace(string(bytesOf(manifestPath("game"))), testPin, olderCommit, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	f.stands = stands
	return f, c
}

func TestOldCopiesMoveToTheCheckedCommit(t *testing.T) {
	ctx := context.Background()
	t.Run("nothing finished", func(t *testing.T) {
		f, _ := oldCopy(t, "ahead")
		if err := checkWaitingWork(ctx, f.p); err != nil || fileExists(manifestPath("game")) {
			t.Fatalf("the old copy must be replaced: %v", err)
		}
	})
	t.Run("older than the checked one", func(t *testing.T) {
		f, c := oldCopy(t, "behind")
		one := f.verified("fn_1", "src/a.c", "a\nfn_1\n")
		if err := checkWaitingWork(ctx, f.p); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, map[*Piece]string{one: "ready"})
		if manifestCommit("game") != testPin || !accepted("src/a.c") || c.builds == 0 {
			t.Fatal("the finished piece must be checked on the new code")
		}
	})
	t.Run("newer than the checked one", func(t *testing.T) {
		f, c := oldCopy(t, "ahead")
		one := f.verified("fn_1", "src/a.c", "a\nfn_1\n")
		if err := checkWaitingWork(ctx, f.p); !errors.Is(err, errParked) {
			t.Fatal(err)
		}
		wantStatus(t, map[*Piece]string{one: "ready"})
		if manifestCommit("game") != olderCommit || !accepted("src/a.c") || c.builds != 0 || loadLedger("game").Recheck {
			t.Fatal("everything must stay as it was, and still be sendable")
		}
		disableHandIn = false
		if w := f.tick(); w != nil || one.Status != "sent" {
			t.Fatalf("sending needs no build: %+v %s", w, one.Status)
		}
		f.stands = "behind" // the checked commit caught up while the piece is being reviewed
		if err := checkWaitingWork(ctx, f.p); err != nil || manifestCommit("game") != testPin || !accepted("src/a.c") {
			t.Fatalf("work goes on, and the piece under review stays in place: %v", err)
		}
	})
	t.Run("the file under review changed", func(t *testing.T) {
		f, _ := oldCopy(t, "behind")
		disableHandIn = false
		one := f.verified("fn_1", "src/a.c", "a\nfn_1\n")
		if f.tick(); one.Status != "sent" {
			t.Fatal("not sent")
		}
		f.compare = []string{"src/a.c"}
		if err := checkWaitingWork(ctx, f.p); !errors.Is(err, errParked) || manifestCommit("game") != olderCommit || !accepted("src/a.c") {
			t.Fatalf("must wait for the review: %v", err)
		}
	})
}

// Our first piece was merged, but the checked commit is still the one before it.
func TestCheckedCodeBehindTheTeamCostsNothing(t *testing.T) {
	f, c := useStandIn(t, map[string]string{"src/a.c": "a\n"})
	t.Cleanup(func() { parkedOn, movedSeen = map[string]string{}, map[string]movedFiles{} })
	ctx := context.Background()
	one, two := f.verified("fn_1", "src/a.c", "a\nfn_1\n"), f.verified("fn_2", "src/a.c", "a\nfn_1\nfn_2\n")
	withState(func() { one.Status = "accepted" })
	markRecheck("game")
	f.compare = []string{"src/a.c"}
	for range 2 {
		if err := checkWaitingWork(ctx, f.p); !errors.Is(err, errParked) {
			t.Fatal(err)
		}
		wantStatus(t, map[*Piece]string{two: "ready"})
		if string(bytesOf(filepath.Join(acceptedDir("game"), "src/a.c"))) != "a\nfn_1\nfn_2\n" || c.builds != 0 {
			t.Fatal("the finished file must stay")
		}
	}
	if !retryCoolingDown(one, one.Updated) {
		t.Error("accepted work must not be done again on older code")
	}
	c.upstream["src/a.c"], c.commit = "a\nfn_1\n", olderCommit // the pin moved to the merged code
	f.p.Pin, f.compare = olderCommit, nil
	projects[0] = f.p
	delete(recheckAt, "game")
	if err := checkWaitingWork(ctx, f.p); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, map[*Piece]string{two: "ready"})
	if l := loadLedger("game"); l.Recheck || len(l.Steps) != 1 {
		t.Fatalf("%+v", l)
	}
}
