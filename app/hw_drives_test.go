package main

import (
	"testing"
	"time"
)

// A network drive that never answers used to keep the app from opening at all.
func TestDriveSpacesSkipsASilentDrive(t *testing.T) {
	release, finished, asked := make(chan struct{}), make(chan struct{}), make(chan string, 8)
	old := askSpace
	askSpace = func(p string) (uint64, uint64, bool) {
		asked <- p
		if p == "/silent" {
			defer close(finished)
			<-release
		}
		return 5, 10, p != "/gone"
	}
	defer func() { close(release); <-finished; askSpace = old }()

	start := time.Now()
	got := driveSpaces([]string{"/silent", "/a", "", "/gone", "/b"}, 200*time.Millisecond)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("waited %s for a drive that does not answer", took)
	}
	if len(got) != 2 || got["/a"].total != 10 || got["/b"].free != 5 {
		t.Fatalf("the other drives must still be listed: %+v", got)
	}
	for len(asked) > 0 {
		<-asked
	}
	if got = driveSpaces([]string{"/silent", "/a"}, 200*time.Millisecond); len(got) != 1 {
		t.Fatalf("second scan: %+v", got)
	}
	for len(asked) > 0 {
		if p := <-asked; p == "/silent" {
			t.Fatal("a drive that is still silent was asked again")
		}
	}
}
