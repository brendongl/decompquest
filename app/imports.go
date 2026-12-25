package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var importSlot = make(chan struct{}, 1)
var importCopySlot = make(chan struct{}, 1)

func importSuffix(name string) string {
	lower := strings.ToLower(name)
	if ps2SerialName.MatchString(filepath.Base(lower)) {
		return ".elf"
	}
	if strings.HasSuffix(lower, ".gz") {
		inner := strings.TrimSuffix(lower, ".gz")
		if ps2SerialName.MatchString(filepath.Base(inner)) {
			return ".elf.gz"
		}
		if gameExtension(inner) || strings.HasSuffix(inner, ".tar") {
			return filepath.Ext(inner) + ".gz"
		}
	}
	return strings.ToLower(filepath.Ext(name))
}

func importBudget(dir string) int64 {
	budget := int64(20 << 30)
	if free := freeGBAt(dir); free >= 0 {
		if n := int64((free - 5) * (1 << 30)); n < budget {
			budget = n
		}
	}
	if limit := getConfig().DiskGB; limit > 0 {
		// The dashboard's cached value can lag behind consecutive imports.
		used, err := importWorkSize(getConfig().WorkDir)
		if err != nil {
			return 0
		}
		if n := int64(limit)*(1<<30) - used; n < budget {
			budget = n
		}
	}
	if budget < 0 {
		return 0
	}
	return budget
}

func importWorkSize(root string) (int64, error) {
	var used int64
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			used += info.Size()
		}
		return nil
	})
	return used, err
}

func copyImport(ctx context.Context, out io.Writer, in io.Reader, budget int64) error {
	select {
	case importCopySlot <- struct{}{}:
		defer func() { <-importCopySlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if f, ok := out.(*os.File); ok {
		if fresh := importBudget(filepath.Dir(f.Name())); fresh < budget {
			budget = fresh
		}
	}
	if budget <= 0 {
		return fmt.Errorf("not enough free space within your disk limit")
	}
	n, err := io.Copy(out, io.LimitReader(contextReader{ctx, in}, budget))
	if err != nil {
		return err
	}
	if n == budget {
		var b [1]byte
		n, err := contextReader{ctx, in}.Read(b[:])
		if n != 0 {
			return fmt.Errorf("file exceeds available storage budget")
		}
		if err != io.EOF {
			return err
		}
	}
	return nil
}

// One extraction watchdog, no retries: stops with its command. Disk checks are
// a best-effort guard for the external decoder, not an OS filesystem quota.
func guardDiscSpace(ctx context.Context, root string, budget int64, cancel context.CancelFunc, done <-chan struct{}, result chan<- string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			result <- ""
			return
		case <-ctx.Done():
			result <- ""
			return
		case <-ticker.C:
			var used int64
			err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
				if err != nil {
					return err
				}
				if !info.IsDir() {
					used += info.Size()
				}
				if used > budget {
					return fmt.Errorf("extraction exceeded storage budget")
				}
				return nil
			})
			workUsed, sizeErr := importWorkSize(getConfig().WorkDir)
			limit := getConfig().DiskGB
			if err != nil || sizeErr != nil || (limit > 0 && workUsed > int64(limit)*(1<<30)) || freeGBAt(root) >= 0 && freeGBAt(root) < 5 {
				cancel()
				result <- "Disc extraction stopped to protect your free space. Free space or increase the work-folder disk limit, then retry. Original files were not changed."
				return
			}
		}
	}
}

func openLibraryCandidate(root, path string) (*os.File, error) {
	f, err := openLibraryFile(path)
	if err != nil {
		return nil, err
	}
	actual, err := libraryHandlePath(f)
	if err == nil {
		var rel string
		rel, err = filepath.Rel(root, actual)
		if err == nil && (rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)) {
			err = fmt.Errorf("file moved outside selected folder")
		}
	}
	if err == nil {
		var info os.FileInfo
		info, err = f.Stat()
		if err == nil && !info.Mode().IsRegular() {
			err = fmt.Errorf("not a regular game file")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func hashImport(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha1.New()
	if _, err = io.Copy(h, contextReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// The previous verified copy remains recoverable until the new copy is installed.
func replaceImported(staged, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	backup, err := os.MkdirTemp(filepath.Dir(dest), ".previous-game-")
	if err != nil {
		return err
	}
	old := filepath.Join(backup, "game")
	moved := false
	if _, err = os.Stat(dest); err == nil {
		if err = renameRetry(dest, old); err != nil {
			os.Remove(backup)
			return err
		}
		moved = true
	} else if !os.IsNotExist(err) {
		os.Remove(backup)
		return err
	}
	if err = renameRetry(staged, dest); err != nil {
		if moved {
			if restore := renameRetry(old, dest); restore != nil {
				return fmt.Errorf("could not install game or restore previous copy; previous copy retained in %s", backup)
			}
		}
		os.Remove(backup)
		return err
	}
	if err := os.RemoveAll(backup); err != nil {
		logf("old game backup cleanup failed: %v", err)
	}
	return nil
}

func importFailure(gc GameCheck, err error) GameCheck {
	gc.Title = "Game import stopped"
	gc.Message = "The new game copy was not installed. Your original file was not changed. Check free space and try again."
	if err == context.Canceled || err == context.DeadlineExceeded {
		gc.Message = "Import cancelled. Your original file was not changed; you can try again whenever you are ready."
	}
	return gc
}
