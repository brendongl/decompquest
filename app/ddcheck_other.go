//go:build !linux

package main

import (
	"errors"
	"fmt"
)

// decompdecomp saves are only supported on Linux (see ddHostSupported).
func takeCheckRequest(string) (string, bool) { return "", false }

func writeCheckResponse(string, string) error { return errors.New("not supported on this system") }

func readOrdinary(path string, _ int64) ([]byte, error) {
	return nil, fmt.Errorf("%s: not supported on this system", path)
}
