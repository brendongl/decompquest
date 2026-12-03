package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

type sourceEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// The Gex fork contains a separate Findings research directory. It is not a
// build dependency and may contain extracted assets, so never request it from
// GitHub at all (not even inside an archive that would later be filtered).
func recipeSourceAllowed(r recipes.Recipe, name string) bool {
	if r.ID != "n64-gex" || name == "" || strings.ContainsAny(name, "\\:\x00\r\n") || path.Clean(name) != name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(name), "src/findings/") {
		return false
	}
	if strings.HasPrefix(name, "src/") || strings.HasPrefix(name, "include/") {
		switch path.Ext(name) {
		case ".c", ".h", ".s", ".inc":
			return true
		}
	}
	switch name {
	case "Makefile", "makefile", "README.md", ".gitignore", "requirements.txt", "diffcheck.py", "genobjdiff.py", "gexenterthegecko.yaml", "gexenterthegecko.sha1", "symbol_addrs.txt", "undefined_funcs.txt", "undefined_syms.txt", "mips1.source.txt", "mips3.source.txt", "libkmc.source.txt", "hasm.source.txt", "tools/gcc", "tools/cc1", "tools/as", "tools/objdiff":
		return true
	}
	return false
}

func fetchRecipeSource(ctx context.Context, p Project, r recipes.Recipe) (string, error) {
	return fetchRecipeSourceFrom(ctx, p, r,
		"https://api.github.com/repos/"+r.Repo+"/git/trees/"+r.Commit+"?recursive=1",
		"https://raw.githubusercontent.com/"+r.Repo+"/"+r.Commit+"/")
}

func fetchRecipeSourceFrom(ctx context.Context, p Project, r recipes.Recipe, treeURL, blobBase string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 60 * time.Second}
	get := func(u string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "DecompQuest")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("project download returned %s", resp.Status)
		}
		return resp, nil
	}
	resp, err := get(treeURL)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	resp.Body.Close()
	if err != nil || len(b) > 4<<20 {
		return "", fmt.Errorf("project file list is incomplete or too large")
	}
	var tree struct {
		Truncated bool          `json:"truncated"`
		Tree      []sourceEntry `json:"tree"`
	}
	if err := json.Unmarshal(b, &tree); err != nil {
		return "", err
	}
	if tree.Truncated || len(tree.Tree) == 0 || len(tree.Tree) > 10000 {
		return "", fmt.Errorf("project file list cannot be checked safely")
	}
	var entries []sourceEntry
	var total int64
	seen := map[string]bool{}
	for _, e := range tree.Tree {
		if !recipeSourceAllowed(r, e.Path) {
			continue
		}
		if seen[e.Path] || e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755") || e.Size < 0 || e.Size > 64<<20 || len(e.SHA) != 40 {
			return "", fmt.Errorf("project source has an unsafe or duplicate file entry")
		}
		if _, err := hex.DecodeString(e.SHA); err != nil {
			return "", fmt.Errorf("project source hash is invalid")
		}
		seen[e.Path] = true
		total += e.Size
		entries = append(entries, e)
	}
	if total > 256<<20 || len(entries) == 0 {
		return "", fmt.Errorf("project source exceeds the reviewed download limit")
	}
	if err := os.MkdirAll(projDir(p.ID), 0700); err != nil {
		return "", err
	}
	if total > importBudget(projDir(p.ID)) {
		return "", fmt.Errorf("there is not enough room within your work-folder limit for the project source")
	}
	tmp, err := os.MkdirTemp(projDir(p.ID), ".reviewed-source-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	manifest := map[string]string{"__commit": r.Commit}
	for i, e := range entries {
		setInstall("proj:"+p.ID, fmt.Sprintf("Downloading reviewed source files: %d of %d", i+1, len(entries)), nil, false)
		parts := strings.Split(e.Path, "/")
		for j := range parts {
			parts[j] = url.PathEscape(parts[j])
		}
		resp, err := get(blobBase + strings.Join(parts, "/"))
		if err != nil {
			return "", err
		}
		dest := filepath.Join(tmp, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			resp.Body.Close()
			return "", err
		}
		mode := os.FileMode(0644)
		if e.Mode == "100755" {
			mode = 0755
		}
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			resp.Body.Close()
			return "", err
		}
		h, plain := sha1.New(), sha1.New()
		fmt.Fprintf(h, "blob %d\x00", e.Size)
		copyErr := copyReviewedSource(ctx, f, io.TeeReader(resp.Body, io.MultiWriter(h, plain)), e.Size)
		closeErr := f.Close()
		resp.Body.Close()
		if copyErr != nil {
			return "", fmt.Errorf("project source download stopped: %w", copyErr)
		}
		if closeErr != nil {
			return "", closeErr
		}
		if hex.EncodeToString(h.Sum(nil)) != e.SHA {
			return "", fmt.Errorf("project source file did not match its pinned Git hash: %s", e.Path)
		}
		manifest[e.Path] = hex.EncodeToString(plain.Sum(nil))
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	mb, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	mf, err := os.CreateTemp(projDir(p.ID), ".reviewed-manifest-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(mf.Name())
	copyErr := copyReviewedSource(ctx, mf, bytes.NewReader(mb), int64(len(mb)))
	closeErr := mf.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := installReviewedSource(tmp, mf.Name(), baseDir(p.ID), manifestPath(p.ID)); err != nil {
		return "", err
	}
	setInstall("proj:"+p.ID, "Downloaded reviewed source (research assets excluded)", nil, true)
	return r.Commit, nil
}

// Serialize with game imports and recheck space after each HTTP response. The
// one-byte excess check never writes beyond the advertised size or disk budget.
func copyReviewedSource(ctx context.Context, out *os.File, in io.Reader, size int64) error {
	select {
	case importCopySlot <- struct{}{}:
		defer func() { <-importCopySlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if size < 0 || size > importBudget(filepath.Dir(out.Name())) {
		return fmt.Errorf("not enough free space within your work-folder disk limit")
	}
	reader := contextReader{ctx, in}
	n, err := io.Copy(out, io.LimitReader(reader, size))
	if err != nil {
		return err
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	var extra [1]byte
	nExtra, err := io.ReadFull(reader, extra[:])
	if nExtra != 0 {
		return fmt.Errorf("project source file exceeds its advertised size")
	}
	if err != io.EOF {
		return err
	}
	return nil
}

// Keep both old files until both new paths have been installed. A normal
// filesystem error rolls the pair back together; a failed rollback keeps the
// backup directory for recovery instead of deleting the previous source.
func installReviewedSource(stagedBase, stagedManifest, base, manifest string) error {
	for _, target := range []struct {
		path string
		dir  bool
	}{{base, true}, {manifest, false}} {
		st, err := os.Lstat(target.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if st.IsDir() != target.dir || (!target.dir && !st.Mode().IsRegular()) || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("project source or manifest destination has an unexpected file type")
		}
	}
	backup, err := os.MkdirTemp(filepath.Dir(base), ".previous-source-*")
	if err != nil {
		return err
	}
	type move struct{ from, to string }
	var moved []move
	rename := func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		moved = append(moved, move{from, to})
		return nil
	}
	rollback := func(cause error) error {
		var failures []error
		for i := len(moved) - 1; i >= 0; i-- {
			if err := os.Rename(moved[i].to, moved[i].from); err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) != 0 {
			return fmt.Errorf("source installation failed; previous files retained for recovery in %s: %w", backup, errors.Join(append([]error{cause}, failures...)...))
		}
		_ = os.RemoveAll(backup)
		return cause
	}
	for _, target := range []move{{base, filepath.Join(backup, "base")}, {manifest, filepath.Join(backup, "manifest")}} {
		if _, err := os.Lstat(target.from); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return rollback(err)
		}
		if err := rename(target.from, target.to); err != nil {
			return rollback(err)
		}
	}
	for _, target := range []move{{stagedBase, base}, {stagedManifest, manifest}} {
		if err := rename(target.from, target.to); err != nil {
			return rollback(err)
		}
	}
	_ = os.RemoveAll(backup)
	return nil
}
