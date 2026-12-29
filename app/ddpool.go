package main

// Several functions can be worked on at once: each worker has its own folder, its own name in the
// decompdecomp database and its own check service. One coordinator hands out functions.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxWorkers = 32
	ddResync   = time.Hour // leave the pool now and then to pick up the project's newest code
)

func ddWorkers() int {
	c := getConfig()
	n := c.Workers
	// Paid API sessions report their cost only when they end, so they run one at a time under the spending cap.
	if n < 1 || c.Provider == "api" {
		return 1
	}
	return min(n, maxWorkers)
}

func ddWorkDir(id string, slot int) string {
	return filepath.Join(projDir(id), "work", fmt.Sprint(slot))
}
func ddAgent(slot int) string { return fmt.Sprintf("decompquest-%d", slot+1) }

// ddServeChecks answers the check script's requests until ctx ends.
func ddServeChecks(ctx context.Context, p Project, slug, name string, slot int) {
	work := ddWorkDir(p.ID, slot)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		token, ok := takeCheckRequest(work)
		if !ok {
			continue
		}
		_ = writeCheckResponse(work, token+"\n"+ddTry(ctx, p, slug, name, slot))
	}
}

// ddTry compiles a private copy of the AI's file in the compiler's own sandbox and returns the comparison.
func ddTry(ctx context.Context, p Project, slug, name string, slot int) string {
	stage := filepath.Join(projDir(p.ID), "stage", fmt.Sprintf("check-%d.c", slot))
	source, err := ddSource(ddWorkDir(p.ID, slot))
	if err != nil {
		return "attempt.c could not be read: it must be an ordinary file"
	}
	_ = os.MkdirAll(filepath.Dir(stage), 0755)
	if err := os.WriteFile(stage, source, 0600); err != nil {
		return "the check could not run"
	}
	cmd := limitedCmd(ctx, scDir(p.ID), ddEnv(), ddPython(), "-I", ddHelperPath(p.ID), "try",
		"--home", ddHome(p.ID), "--slug", slug, "--name", name, "--source", stage)
	out, err := runCaptured(cmd)
	if err != nil {
		out = "the check could not run\n" + tail(out, 800)
	}
	noteCheck(p.ID, name, out)
	return withoutPaths(p, out)
}

// ddPool keeps the workers busy until usage, the shift or a limit stops them.
func ddPool(ctx context.Context, p Project, s ddState, claimed map[string]bool) error {
	workers := ddWorkers()
	capWorkSlice()
	free := make(chan int, workers)
	for i := 0; i < workers; i++ {
		free <- i
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		busy     = map[string]bool{}
		failures int
		lastErr  error
		sending  atomic.Bool
		started  = time.Now()
	)
	defer wg.Wait()
	for ctx.Err() == nil && canWork() == "" && time.Since(started) < ddResync {
		// Send finished batches while the others keep working.
		if sending.CompareAndSwap(false, true) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				maybeHandIn(p)
				select {
				case <-ctx.Done():
				case <-time.After(30 * time.Second):
				}
				sending.Store(false)
			}()
		}
		var slot int
		select {
		case slot = <-free:
		case <-ctx.Done():
			return nil
		case <-time.After(15 * time.Second):
			continue
		}
		if !takeSeat(ctx) {
			break
		}
		if canWork() != "" || ctx.Err() != nil {
			freeSeat()
			break
		}
		mu.Lock()
		broken, why := failures >= 5, lastErr
		skip := map[string]bool{}
		for n := range claimed {
			skip[n] = true
		}
		for n := range busy {
			skip[n] = true
		}
		mu.Unlock()
		if broken {
			freeSeat()
			return why
		}
		t, err := ddPick(ctx, p, s, slot, skip)
		if err != nil {
			freeSeat()
			return err
		}
		if t.Name == "" {
			freeSeat()
			free <- slot
			setLiveFor(p.ID, "waiting", "No open pieces right now for "+p.Game)
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Minute):
			}
			return nil
		}
		mu.Lock()
		busy[t.Name] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := ddAttempt(ctx, p, s, t, slot)
			freeSeat()
			mu.Lock()
			delete(busy, t.Name)
			if err != nil && ctx.Err() == nil {
				failures++
				lastErr = err
				logf("%s: %v", t.Name, err)
			} else {
				failures = 0
			}
			mu.Unlock()
			free <- slot
		}()
	}
	return nil
}

type ddTarget struct {
	Name string `json:"name"`
	Size int    `json:"size"`
	Unit string `json:"unit"` // the overlay or program part the function is in
}

func ddPick(ctx context.Context, p Project, s ddState, slot int, skip map[string]bool) (ddTarget, error) {
	var t ddTarget
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Project == p.ID && (pc.Status == "ready" || pc.Status == "sent" || pc.Status == "working" || retryCoolingDown(pc, time.Now())) {
			skip[pc.Function] = true
		}
	}
	stMu.Unlock()
	names := []string{}
	for n := range skip {
		names = append(names, n)
	}
	b, _ := json.Marshal(names)
	skipFile := filepath.Join(scDir(p.ID), "skip.json")
	if err := os.WriteFile(skipFile, b, 0600); err != nil {
		return t, err
	}
	work := ddWorkDir(p.ID, slot)
	if err := os.RemoveAll(work); err != nil {
		return t, err
	}
	err := ddRun(ctx, p, &t, "pick", "--home", ddHome(p.ID), "--slug", s.Slug, "--work", work, "--skip", skipFile, "--agent", ddAgent(slot))
	if err != nil {
		return t, err
	}
	if t.Name != "" && (!ddName.MatchString(t.Name) || strings.Contains(t.Name, "..")) {
		return t, fmt.Errorf("the project has a function with an unsafe name")
	}
	if t.Name != "" {
		err = os.MkdirAll(filepath.Join(work, ".check"), 0755)
	}
	return t, err
}
