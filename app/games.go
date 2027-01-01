package main

// Several games can be worked on at the same time. Each one has its own runner (one loop that builds, picks a piece
// and checks it) and its own line on the dashboard. The AI sessions are shared: Workers seats for all games together,
// handed out in the order they were asked for, so a big game cannot keep a small one waiting.

import (
	"context"
	"sync"
	"time"
)

var (
	lives    = map[string]*Live{}              // project -> what is happening there; guarded by stMu
	runners  = map[string]context.CancelFunc{} // projects being worked on now; guarded by stMu
	sessions = map[*Piece]context.CancelFunc{} // only the AI calls, including parallel pieces; guarded by stMu

	checkMu sync.Mutex // rechecks of waiting pieces share folders and maps, so they run one at a time
	toolsMu sync.Mutex // two games must not install the same tool at once

	seatMu    sync.Mutex
	seatsUsed int
	seatQueue []chan struct{}
)

var liveRank = map[string]int{"working": 3, "verifying": 3, "setup": 2, "waiting": 1}

// liveOf returns the line of one project. Call with stMu held, and headline() after changing it.
func liveOf(id string) *Live {
	if id == "" {
		return &live
	}
	l := lives[id]
	if l == nil {
		l = &Live{Project: id, Since: time.Now()}
		lives[id] = l
	}
	return l
}

// headline copies the most interesting project into live, which the top of the page shows. It only moves to
// another project when that one is further along, so the title does not flicker. Call with stMu held.
func headline() {
	best := lives[live.Project]
	for _, l := range lives {
		if best == nil || liveRank[l.Mode] > liveRank[best.Mode] {
			best = l
		}
	}
	if best != nil {
		live = *best
	}
}

func setLiveFor(id, mode, reason string) {
	stMu.Lock()
	defer stMu.Unlock()
	l := liveOf(id)
	if l.Mode != mode || l.Reason != reason {
		l.Since = time.Now()
	}
	l.Mode, l.Reason = mode, reason
	headline()
}

func liveLogFor(id string) func(string) {
	return func(s string) {
		stMu.Lock()
		defer stMu.Unlock()
		l := liveOf(id)
		l.Log = addLog(l.Log, s)
		headline()
	}
}

func running(id string) bool {
	stMu.Lock()
	defer stMu.Unlock()
	return runners[id] != nil
}

func anyRunning() bool {
	stMu.Lock()
	defer stMu.Unlock()
	return len(runners) > 0
}

// stopRunner ends the work on one game, or on all games when id is empty.
func stopRunner(id string) {
	stMu.Lock()
	defer stMu.Unlock()
	for game, cancel := range runners {
		if id == "" || id == game {
			cancel()
		}
	}
}

// launch starts work for one game unless it is still busy.
func launch(id string, work func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	stMu.Lock()
	if runners[id] != nil {
		stMu.Unlock()
		cancel()
		return
	}
	runners[id] = cancel
	stMu.Unlock()
	done := func() {
		cancel()
		stMu.Lock()
		delete(runners, id)
		stMu.Unlock()
	}
	// Checked after joining the list: a Pause before this is seen here, one after it cancels us.
	if !getConfig().ShiftActive || !beginUpdateActivity() {
		done()
		return
	}
	go func() {
		defer endUpdateActivity()
		defer done()
		go watchLimits(ctx, cancel, id, projectStopReason)
		work(ctx)
	}()
}

// watchLimits stops an attempt halfway when a limit is hit.
func watchLimits(ctx context.Context, cancel context.CancelFunc, id string, reason func() string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
			if r := reason(); r != "" {
				liveLogFor(id)("Stopping: " + r)
				cancel()
				return
			}
		}
	}
}

// A reserve stops AI calls, including retries, but the project still owns
// independent verification and saving. Pause cancels both through parent.
func runAI(parent context.Context, c Config, piece *Piece, run func(context.Context) RunResult) RunResult {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stMu.Lock()
	revision := quotaRevision
	sessions[piece] = cancel
	stMu.Unlock()
	// Register before the last admission check so a concurrent refresh cannot miss us.
	res := RunResult{WeeklyPct: -1, Err: context.Canceled}
	if canWork() == "" && getConfig().Provider == c.Provider && ctx.Err() == nil {
		go watchLimits(ctx, cancel, piece.Project, stopReason)
		res = run(ctx)
		if ctx.Err() != nil && res.Err != nil {
			res.Err = context.Canceled
		}
	}
	noteUsage(c, piece, res, revision)
	return res
}

func cancelLimitedAILocked(c Config) {
	if usageLimitLocked(c, time.Now()) != "" {
		for _, cancel := range sessions {
			cancel()
		}
	}
}

// takeSeat waits for a free AI seat. It returns false when ctx ends first.
func takeSeat(ctx context.Context) bool {
	turn := make(chan struct{})
	seatMu.Lock()
	seatQueue = append(seatQueue, turn)
	seatMu.Unlock()
	for {
		nextSeats()
		select {
		case <-turn:
			return true
		case <-time.After(2 * time.Second): // the number of seats may have been raised in Settings
		case <-ctx.Done():
			seatMu.Lock()
			for i, q := range seatQueue {
				if q == turn {
					seatQueue = append(seatQueue[:i], seatQueue[i+1:]...)
					seatMu.Unlock()
					return false
				}
			}
			seatMu.Unlock()
			freeSeat() // the seat was given to us in the same moment
			return false
		}
	}
}

func nextSeats() {
	n := ddWorkers()
	seatMu.Lock()
	defer seatMu.Unlock()
	for seatsUsed < n && len(seatQueue) > 0 {
		close(seatQueue[0])
		seatQueue = seatQueue[1:]
		seatsUsed++
	}
}

func freeSeat() {
	seatMu.Lock()
	seatsUsed--
	seatMu.Unlock()
	nextSeats()
}
