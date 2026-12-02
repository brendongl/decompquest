package main

// Archive member paths are never used as filesystem destinations. Only regular
// game candidates are streamed into generated names under a private temporary root.
import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var archiveSlot = make(chan struct{}, 1)

func archiveExtension(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".7z") || strings.HasSuffix(lower, ".rar") || strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".gz")
}

func unpackGameArchive(ctx context.Context, path, root string, budget int64) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if budget <= 0 {
		return nil, fmt.Errorf("archive exceeds the temporary storage limit")
	}
	if strings.HasSuffix(strings.ToLower(path), ".7z") {
		return unpackSevenZip(ctx, path, root, budget)
	}
	if strings.HasSuffix(strings.ToLower(path), ".rar") {
		return unpackRAR(ctx, path, root, budget)
	}
	var paths []string
	remaining := budget
	entries := 0
	save := func(name string, size int64, r io.Reader) error {
		entries++
		if entries > 2000 {
			return fmt.Errorf("archive has too many entries; extract it yourself or choose a smaller archive")
		}
		if !gameExtension(name) {
			return nil
		}
		if size < 0 || size > remaining {
			return fmt.Errorf("archive exceeds the temporary storage limit")
		}
		f, err := os.CreateTemp(root, "game-*"+strings.ToLower(filepath.Ext(name)))
		if err != nil {
			return err
		}
		n, err := io.Copy(f, io.LimitReader(contextReader{ctx, r}, remaining+1))
		closed := f.Close()
		if err != nil {
			return err
		}
		if closed != nil {
			return closed
		}
		if n > remaining {
			return fmt.Errorf("archive exceeds the temporary storage limit")
		}
		remaining -= n
		paths = append(paths, f.Name())
		return nil
	}
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".zip") {
		z, err := zip.OpenReader(path)
		if err != nil {
			return nil, fmt.Errorf("ZIP archive could not be opened; check that it is complete and not password protected")
		}
		defer z.Close()
		if len(z.File) > 2000 {
			return nil, fmt.Errorf("archive has too many entries")
		}
		for _, f := range z.File {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !f.Mode().IsRegular() {
				continue
			}
			if f.UncompressedSize64 > uint64(remaining) && gameExtension(f.Name) {
				return nil, fmt.Errorf("archive exceeds the temporary storage limit")
			}
			if !gameExtension(f.Name) {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("archive member cannot be read; encrypted or unsupported ZIP files must be extracted first")
			}
			err = save(f.Name, int64(f.UncompressedSize64), r)
			r.Close()
			if err != nil {
				return nil, err
			}
		}
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		var reader io.Reader = contextReader{ctx, f}
		if strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz") {
			gz, err := gzip.NewReader(reader)
			if err != nil {
				return nil, fmt.Errorf("gzip archive could not be opened")
			}
			defer gz.Close()
			reader = gz
		}
		// Limit the entire expanded stream, including ignored tar members.
		bounded := &io.LimitedReader{R: reader, N: budget + 1}
		if strings.HasSuffix(lower, ".tar") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
			tr := tar.NewReader(bounded)
			for {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				h, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					return nil, err
				}
				if bounded.N <= 0 {
					return nil, fmt.Errorf("archive exceeds the temporary storage limit")
				}
				if h.Typeflag != tar.TypeReg {
					entries++
					if entries > 2000 {
						return nil, fmt.Errorf("too many archive entries")
					}
					continue
				}
				if err = save(h.Name, h.Size, tr); err != nil {
					return nil, err
				}
			}
		} else {
			if err = save(strings.TrimSuffix(path, filepath.Ext(path)), 0, bounded); err != nil {
				return nil, err
			}
		}
		if bounded.N <= 0 {
			return nil, fmt.Errorf("archive exceeds the temporary storage limit")
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("archive contains no supported game images; nested archives must be extracted first")
	}
	return paths, nil
}

func checkGameArchive(ctx context.Context, p Project, path string) GameCheck {
	gc := GameCheck{Name: filepath.Base(path), Title: "Archive could not be imported"}
	select {
	case archiveSlot <- struct{}{}:
		defer func() { <-archiveSlot }()
	case <-ctx.Done():
		return importFailure(gc, ctx.Err())
	}
	if err := os.MkdirAll(projDir(p.ID), 0755); err != nil {
		return importFailure(gc, err)
	}
	temp, err := os.MkdirTemp(projDir(p.ID), ".archive-import-")
	if err != nil {
		return importFailure(gc, err)
	}
	defer os.RemoveAll(temp)
	select {
	case importCopySlot <- struct{}{}:
	case <-ctx.Done():
		return importFailure(gc, ctx.Err())
	}
	budget := importBudget(temp)
	if budget <= 0 {
		<-importCopySlot
		gc.Message = "Not enough free space to safely unpack this archive. Free some space or increase your work-folder disk limit."
		return gc
	}
	paths, err := unpackGameArchive(ctx, path, temp, budget)
	<-importCopySlot
	if err != nil {
		gc.Message = err.Error()
		if ctx.Err() != nil {
			return importFailure(gc, ctx.Err())
		}
		return gc
	}
	for _, candidate := range paths {
		result := checkGameFileContext(ctx, p, candidate)
		if result.OK {
			result.Name = gc.Name
			return result
		}
		if ctx.Err() != nil {
			return importFailure(gc, ctx.Err())
		}
	}
	gc.Title = "No matching version in archive"
	gc.Message = "The archive opened, but none of its game files matched the exact version this project requires. Original files were not changed."
	return gc
}
