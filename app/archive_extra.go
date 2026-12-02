package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nwaples/rardecode/v2"
)

// unpackRAR never opens another volume or uses a member name as a destination.
// Consume even ignored members explicitly: Next can otherwise decode unlimited
// preceding solid members while searching for the next game image.
func unpackRAR(ctx context.Context, path, root string, budget int64) ([]string, error) {
	if budget <= 0 {
		return nil, fmt.Errorf("archive exceeds the temporary storage limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := rardecode.NewReader(contextReader{ctx, f}, rardecode.MaxDictionarySize(64<<20))
	if err != nil {
		return nil, rarImportError(ctx, err)
	}
	var paths []string
	remaining := budget
	for entries := 0; ; entries++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, rarImportError(ctx, err)
		}
		if entries >= 2000 {
			return nil, fmt.Errorf("archive has too many entries; extract it yourself or choose a smaller archive")
		}
		if h.Encrypted || h.HeaderEncrypted {
			return nil, fmt.Errorf("this RAR archive is password protected; unlock and extract it yourself, then choose the game file. Your original archive was not changed")
		}
		if h.UnKnownSize || h.UnPackedSize < 0 || h.UnPackedSize > remaining {
			return nil, fmt.Errorf("RAR member is too large or has an unknown expanded size; extract it yourself within your disk limit")
		}
		var out *os.File
		var dst io.Writer = io.Discard
		if !h.IsDir && h.LinkType == 0 && h.Mode().IsRegular() && gameExtension(h.Name) {
			out, err = os.CreateTemp(root, "game-*"+strings.ToLower(filepath.Ext(h.Name)))
			if err != nil {
				return nil, err
			}
			dst = out
		}
		n, readErr := io.Copy(dst, io.LimitReader(contextReader{ctx, r}, remaining+1))
		if out != nil {
			if closeErr := out.Close(); readErr == nil {
				readErr = closeErr
			}
		}
		if readErr != nil {
			return nil, rarImportError(ctx, readErr)
		}
		if n > remaining || n != h.UnPackedSize {
			return nil, fmt.Errorf("RAR expanded data exceeds its declared size or your temporary storage limit")
		}
		remaining -= n
		if out != nil {
			paths = append(paths, out.Name())
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("archive contains no supported game images; nested archives must be extracted first")
	}
	return paths, nil
}

func rarImportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, rardecode.ErrMultiVolume) {
		return fmt.Errorf("this RAR is split into several files. DecompQuest cannot safely import split RAR archives yet. Extract all parts together yourself, then choose the game file. Your original files were not changed")
	}
	if errors.Is(err, rardecode.ErrArchiveEncrypted) || errors.Is(err, rardecode.ErrArchivedFileEncrypted) {
		return fmt.Errorf("this RAR is password protected. Unlock and extract it yourself, then choose the game file. Your original archive was not changed")
	}
	// Do not expose member names or decoder internals in user-facing errors.
	return fmt.Errorf("RAR could not be read safely. It may be damaged, password protected, split into multiple volumes, or require more than the 64 MiB decoder limit. Extract the complete archive yourself, then choose the game file. Your original archive was not changed")
}
