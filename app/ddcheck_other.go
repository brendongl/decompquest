//go:build !linux

package main

import "errors"

// decompdecomp saves are only supported on Linux (see ddHostSupported).
func takeCheckRequest(string) (string, bool) { return "", false }

func writeCheckResponse(string, string) error { return errors.New("not supported on this system") }
