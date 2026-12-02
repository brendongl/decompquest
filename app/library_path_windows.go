package main

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"strings"
)

func openLibraryFile(path string) (*os.File, error) { return os.Open(path) }

func libraryHandlePath(f *os.File) (string, error) {
	b := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &b[0], uint32(len(b)), 0)
	if err != nil {
		return "", err
	}
	if n >= uint32(len(b)) {
		return "", fmt.Errorf("folder path is too long")
	}
	p := windows.UTF16ToString(b[:n])
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return `\\` + strings.TrimPrefix(p, `\\?\UNC\`), nil
	}
	return strings.TrimPrefix(p, `\\?\`), nil
}
