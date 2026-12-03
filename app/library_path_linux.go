package main

import (
	"fmt"
	"os"
	"syscall"
)

func openLibraryFile(path string) (*os.File, error) {
	// A file can change between WalkDir and open. Do not block on a substituted FIFO.
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func libraryHandlePath(f *os.File) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
}
