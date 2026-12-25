package main

import (
	"context"
	"testing"
	"time"
)

func TestDetachedProviderHelperHoldingStdout(t *testing.T) {
	isolateShift(t)
	cfg.CPUPct, cfg.RAMPct = 50, 25
	t.Setenv("HOME", dataDir)
	fakeProvider(t, "codex", `
if read -r line; then exit 1; fi
setsid sh -c '
  echo $$ > "$HOME/helper.pid"
  echo "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"detached\"}}"
  exec sleep 15
' 2>/dev/null &
exit 0`)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	r := runCodex(ctx, dataDir, "test", "", "", nil)
	if r.Err != context.DeadlineExceeded || r.Text != "detached" || time.Since(start) > 5*time.Second {
		t.Fatalf("detached session returned after %v: %+v", time.Since(start), r)
	}
	assertHelperStopped(t)
}
