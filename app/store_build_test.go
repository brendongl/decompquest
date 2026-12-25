package main

import (
	"context"
	"strings"
	"testing"
)

func TestStoreBuildNeverUpdatesItself(t *testing.T) {
	oldStore, oldKey := storeBuild, updatePublicKey
	t.Cleanup(func() { storeBuild, updatePublicKey = oldStore, oldKey })
	storeBuild, updatePublicKey = "true", strings.Repeat("A", 43)+"="
	if updateConfigured() {
		t.Fatal("a Store copy offers its own updates")
	}
	if _, _, err := downloadUpdateEnvelope(context.Background()); err == nil || !strings.Contains(err.Error(), "Microsoft Store") {
		t.Fatalf("a Store copy looked for an update: %v", err)
	}
	if s := formatUpdateStatus(desktopUpdateStatus{}, updateConfigured(), false); !strings.Contains(s.Message, "Microsoft Store") {
		t.Fatal(s.Message)
	}
}
