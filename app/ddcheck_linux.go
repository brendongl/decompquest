package main

// The AI's sandbox can write only its own folder, so these files are untrusted: every access goes
// through a descriptor that refuses symlinks, or an agent could point the app at another file.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func openCheckDir(work string) (int, error) {
	return syscall.Open(filepath.Join(work, ".check"), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
}

// takeCheckRequest returns the token of a waiting request, removing it.
func takeCheckRequest(work string) (string, bool) {
	dir, err := openCheckDir(work)
	if err != nil {
		return "", false
	}
	defer syscall.Close(dir)
	fd, err := syscall.Openat(dir, "request", syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", false
	}
	buf := make([]byte, 64)
	n, _ := syscall.Read(fd, buf)
	syscall.Close(fd)
	if n <= 0 {
		return "", false
	}
	_ = syscall.Unlinkat(dir, "request")
	return string(buf[:n]), true
}

func writeCheckResponse(work, text string) error {
	dir, err := openCheckDir(work)
	if err != nil {
		return err
	}
	defer syscall.Close(dir)
	// Written whole under another name, then renamed, so the script never reads half an answer.
	_ = syscall.Unlinkat(dir, "response.new")
	fd, err := syscall.Openat(dir, "response.new", syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), "response")
	_, err = f.WriteString(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return syscall.Renameat(dir, "response.new", dir, "response")
}

// readOrdinary reads a regular file of at most max bytes. The file is checked after it is open, so it cannot
// be swapped for a link or a pipe in between.
func readOrdinary(path string, max int64) ([]byte, error) {
	dir, err := syscall.Open(filepath.Dir(path), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(dir)
	fd, err := syscall.Openat(dir, filepath.Base(path), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Size() > max {
		return nil, fmt.Errorf("%s is not an ordinary file of a sensible size", filepath.Base(path))
	}
	return io.ReadAll(io.LimitReader(f, max))
}
