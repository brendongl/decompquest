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
	maxWorkers = 16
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

// ddServeChecks answers the AI's check requests until ctx ends. Compiling happens here, in the
// compiler's own sandbox, on a private copy of the AI's file.
func ddServeChecks(ctx context.Context, p Project, slug, name string, slot int) {
	work := ddWorkDir(p.ID, slot)
	stage := filepath.Join(projDir(p.ID), "stage", fmt.Sprintf("check-%d.c", slot))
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
		answer := func(text string) { _ = writeCheckResponse(work, token+"\n"+text) }
		source, err := ddSource(work)
		if err != nil {
			answer("attempt.c could not be read: it must be an ordinary file")
			continue
		}
		_ = os.MkdirAll(filepath.Dir(stage), 0755)
		if err := os.WriteFile(stage, source, 0600); err != nil {
			answer("the check could not run")
			continue
		}
		cmd := limitedCmd(ctx, scDir(p.ID), ddEnv(), ddPython(), "-I", ddHelperPath(p.ID), "try",
			"--home", ddHome(p.ID), "--slug", slug, "--name", name, "--source", stage)
		out, err := runCaptured(cmd)
		if err != nil {
			out = "the check could not run\n" + tail(out, 800)
		}
		answer(out)
	}
}

// Publish the effective size under the same gate as provider changes. Keep it
// until all attempts have returned, even if Pause has already ended the shift.
func beginDDPool(ctx context.Context) (context.Context, int) {
	updateMu.Lock()
	defer updateMu.Unlock()
	workers := ddWorkers()
	return beginAI(ctx, workers), workers
}

// The ordinary build loop also needs a cancellable AI session separate from
// its local rebuild. Check for quota changes during setup before dispatch.
func beginAI(ctx context.Context, workers int) context.Context {
	aiCtx, cancel := context.WithCancel(ctx)
	stMu.Lock()
	live.PoolSize, aiCancel = workers, cancel
	checkPoolUsageLocked()
	stMu.Unlock()
	return aiCtx
}

func endDDPool() {
	stMu.Lock()
	defer stMu.Unlock()
	if aiCancel != nil {
		aiCancel()
	}
	live.PoolSize, aiCancel = 0, nil
}

// ddPool keeps the workers busy until usage, the shift or a limit stops them.
func ddPool(ctx context.Context, p Project, s ddState, claimed map[string]bool) error {
	aiCtx, workers := beginDDPool(ctx)
	defer endDDPool()
	setLive("waiting", "Looking for an open piece for "+p.Game)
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
	for aiCtx.Err() == nil && canWork() == "" && time.Since(started) < ddResync {
		// Send finished batches while the others keep working.
		if sending.CompareAndSwap(false, true) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				maybeHandIn(p)
				select {
				case <-aiCtx.Done():
				case <-time.After(30 * time.Second):
				}
				sending.Store(false)
			}()
		}
		var slot int
		select {
		case slot = <-free:
		case <-aiCtx.Done():
			return nil
		case <-time.After(15 * time.Second):
			continue
		}
		if canWork() != "" || aiCtx.Err() != nil {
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
			return why
		}
		t, err := ddPick(aiCtx, p, s, slot, skip)
		if aiCtx.Err() != nil || canWork() != "" {
			return nil
		}
		if err != nil {
			return err
		}
		if t.Name == "" {
			free <- slot
			setLive("waiting", "No open pieces right now for "+p.Game)
			select {
			case <-aiCtx.Done():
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
			err := ddAttempt(ctx, aiCtx, p, s, t, slot)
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
