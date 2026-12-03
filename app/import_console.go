package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

var ps2SerialName = regexp.MustCompile(`(?i)^(?:SLUS|SCUS|SLES|SCES|SLPS|SLPM|SCPS)_[0-9]{3}\.[0-9]{2}$`)

func checkAdapterGameFile(ctx context.Context, p Project, path string, gc GameCheck) GameCheck {
	r, ok := recipes.Lookup(p.Repo)
	if !ok {
		return consoleImportFailure(gc, fmt.Errorf("no reviewed build recipe for this project"))
	}
	return importConsoleInput(ctx, p, r, path, gc)
}

func importConsoleInput(ctx context.Context, p Project, r recipes.Recipe, path string, gc GameCheck) GameCheck {
	if err := ctx.Err(); err != nil {
		return consoleImportFailure(gc, err)
	}
	var input io.ReadCloser
	var err error
	if r.Console == "PS2" && strings.EqualFold(filepath.Ext(path), ".iso") {
		input, err = ps2ExecutableFromISO(ctx, path, filepath.Base(r.Input))
	} else {
		input, err = os.Open(path)
	}
	if err != nil {
		return consoleImportFailure(gc, err)
	}
	defer input.Close()
	reader := bufio.NewReaderSize(contextReader{ctx, input}, 64<<10)
	header, err := reader.Peek(4)
	if err != nil {
		if ctx.Err() != nil {
			return consoleImportFailure(gc, ctx.Err())
		}
		return consoleImportFailure(gc, fmt.Errorf("the game file is incomplete; choose a complete original copy"))
	}
	var source io.Reader = reader
	switch r.Console {
	case "N64":
		switch string(header) {
		case "\x80\x37\x12\x40": // canonical big-endian .z64
		case "\x37\x80\x40\x12":
			source = &n64SwapReader{r: reader, swap: 2}
		case "\x40\x12\x37\x80":
			source = &n64SwapReader{r: reader, swap: 4}
		default:
			return consoleImportFailure(gc, fmt.Errorf("this is not an N64 cartridge image. Choose your .z64, .v64 or .n64 copy of %s; renaming a different file will not make it a match", p.Game))
		}
	case "PS2":
		if string(header) != "\x7fELF" {
			return consoleImportFailure(gc, fmt.Errorf("this is not the PS2 game executable. Choose an uncompressed ISO or the %s file from your own disc", filepath.Base(r.Input)))
		}
	default:
		return consoleImportFailure(gc, fmt.Errorf("this game file format has no reviewed importer"))
	}
	dest := filepath.Join(gameDir(p.ID), filepath.FromSlash(r.Input))
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return consoleImportFailure(gc, err)
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".console-import-*")
	if err != nil {
		return consoleImportFailure(gc, err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	budget := importBudget(filepath.Dir(dest))
	// Both reviewed originals are below 64 MiB. A disc reader streams only the
	// bounded executable, never the whole ISO into memory or the work folder.
	if budget > 64<<20 {
		budget = 64 << 20
	}
	err = copyImport(ctx, f, source, budget)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return consoleImportFailure(gc, err)
	}
	got, err := hashImport(ctx, tmp)
	if err != nil {
		return consoleImportFailure(gc, err)
	}
	if !strings.EqualFold(got, r.InputSHA1) {
		gc.Title = "Wrong game version"
		gc.Message = fmt.Sprintf("This project needs %s, %s (%s). The contents of your file do not match that exact release. Your original and any previously verified copy are unchanged. Choose the required release and try again. Expected SHA-1: %s; this file: %s.", p.Game, r.Region, r.Version, r.InputSHA1, got)
		return gc
	}
	if err := ctx.Err(); err != nil {
		return consoleImportFailure(gc, err)
	}
	if err := replaceImported(tmp, dest); err != nil {
		return consoleImportFailure(gc, err)
	}
	gc.OK, gc.Title, gc.Message = true, "", "Correct version"
	return gc
}

// consoleImportFailure keeps format-specific advice visible while stripping
// local filesystem paths from OS errors. Every caller uses staged replacement,
// so failure before installation leaves the original and saved copy untouched.
func consoleImportFailure(gc GameCheck, err error) GameCheck {
	gc.OK, gc.Title = false, "Game import stopped"
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		gc.Message = "Import cancelled. Your original and any previously verified copy are unchanged; you can try again whenever you are ready."
		return gc
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	reason := err.Error()
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		reason = "The game file is incomplete. Choose a complete original copy and try again."
	}
	gc.Message = reason + " Your original and any previously verified copy are unchanged. The new copy was not installed."
	return gc
}

// Normalize the two common N64 byte orders without modifying the user's file.
// Partial words are rejected rather than silently padded or truncated.
type n64SwapReader struct {
	r       io.Reader
	swap    int
	word    [4]byte
	pending []byte
}

func (r *n64SwapReader) Read(out []byte) (int, error) {
	if len(out) == 0 {
		return 0, nil
	}
	written := 0
	for written < len(out) {
		if len(r.pending) == 0 {
			if _, err := io.ReadFull(r.r, r.word[:]); err != nil {
				return written, err
			}
			if r.swap == 2 {
				r.word[0], r.word[1], r.word[2], r.word[3] = r.word[1], r.word[0], r.word[3], r.word[2]
			} else {
				r.word[0], r.word[1], r.word[2], r.word[3] = r.word[3], r.word[2], r.word[1], r.word[0]
			}
			r.pending = r.word[:]
		}
		n := copy(out[written:], r.pending)
		written += n
		r.pending = r.pending[n:]
	}
	return written, nil
}
