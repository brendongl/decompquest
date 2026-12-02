//go:build !linux && !windows

package main

import (
	"fmt"
	"os"
)

func openLibraryFile(path string) (*os.File, error) {
	return nil, fmt.Errorf("safe folder scanning is not available on this platform yet; use file upload")
}

func libraryHandlePath(f *os.File) (string, error) {
	return "", fmt.Errorf("safe folder scanning is not available on this platform yet; use file upload")
}
