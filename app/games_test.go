package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSeatsAreSharedInTurn(t *testing.T) {
	isolateShift(t)
	cfg.Provider, cfg.Workers = "codex", 2
	var now, most, total int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !takeSeat(context.Background()) {
				t.Error("no seat")
				return
			}
			if n := atomic.AddInt32(&now, 1); n > atomic.LoadInt32(&most) {
				atomic.StoreInt32(&most, n)
			}
			time.Sleep(3 * time.Millisecond)
			atomic.AddInt32(&now, -1)
			atomic.AddInt32(&total, 1)
			freeSeat()
		}()
	}
	wg.Wait()
	if total != 12 || most > 2 || seatsUsed != 0 {
		t.Fatalf("total %d, most %d, used %d", total, most, seatsUsed)
	}
	takeSeat(context.Background())
	takeSeat(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if takeSeat(ctx) || len(seatQueue) != 0 {
		t.Fatal("a stopped game kept its place in the queue")
	}
	freeSeat()
	freeSeat()
}

func TestGamesRunSideBySide(t *testing.T) {
	isolateShift(t)
	cfg.ShiftActive = true
	both := make(chan string, 4)
	end := make(chan struct{})
	for _, id := range []string{"one", "two", "one"} { // a game never runs twice
		id := id
		launch(id, func(ctx context.Context) {
			both <- id
			select {
			case <-ctx.Done():
			case <-end:
			}
		})
	}
	seen := map[string]bool{<-both: true, <-both: true}
	if !seen["one"] || !seen["two"] || len(both) != 0 {
		t.Fatalf("seen %v, extra %d", seen, len(both))
	}
	stopRunner("one")
	wait := func(want func() bool) {
		for i := 0; i < 200 && !want(); i++ {
			time.Sleep(5 * time.Millisecond)
		}
		if !want() {
			t.Fatal("timed out")
		}
	}
	wait(func() bool { return !running("one") })
	if !running("two") {
		t.Fatal("stopping one game stopped the other")
	}
	stopShift("Paused by you")
	wait(func() bool { return !anyRunning() })
	launch("one", func(context.Context) { t.Error("started while paused") })
	if running("one") {
		t.Fatal("still listed")
	}
}

func TestHeadlineShowsTheGameThatIsFurthest(t *testing.T) {
	isolateShift(t)
	setLiveFor("one", "setup", "Building")
	setLiveFor("two", "working", "AI is working")
	if live.Project != "two" {
		t.Fatal(live)
	}
	setLiveFor("one", "working", "AI is working")
	if live.Project != "two" {
		t.Fatal("the title jumped to another game")
	}
	setLive("off", "Paused")
	if live.Mode != "off" || len(lives) != 0 {
		t.Fatalf("%+v %v", live, lives)
	}
}
