package main

import (
	"errors"
	"github.com/sparecycles/sparecycles/internal/releasemeta"
	"os"
	"runtime"
	"strings"
)

var releaseMetadataRequired = "false"

// A release trailer is packaging consistency evidence, not source proof.
func validateReleaseMetadata() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if releaseMetadataRequired != "true" && !releasemeta.Present(exe) {
		return nil
	}
	m, err := releasemeta.Read(exe)
	if err != nil {
		return err
	}
	if m.PublicKey != updatePublicKey || m.Sequence != currentUpdateSequence() || m.Version != strings.TrimPrefix(version, "v") || m.OS != runtime.GOOS || m.Arch != runtime.GOARCH {
		return errors.New("Release metadata does not match this app's compiled update settings. Reinstall an official download.")
	}
	return nil
}
