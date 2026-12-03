package main

import "testing"

func TestReleaseMetadataRequired(t *testing.T) {
	old := releaseMetadataRequired
	defer func() { releaseMetadataRequired = old }()
	releaseMetadataRequired = "false"
	if err := validateReleaseMetadata(); err != nil {
		t.Fatal(err)
	}
	releaseMetadataRequired = "true"
	if err := validateReleaseMetadata(); err == nil {
		t.Fatal("release executable without trailer accepted")
	}
}
