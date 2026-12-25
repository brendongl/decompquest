package main

// Drafts are local retry inputs, never accepted work. Every later candidate must
// still pass the normal independent verifier against the canonical baseline.
import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const draftLimit = 8 << 20

type retryDraft struct {
	Base    string            `json:"base"`
	Match   float64           `json:"match"`
	Files   map[string][]byte `json:"files"`
	Deleted []string          `json:"deleted"`
}

func draftPath(id string, t FnInfo) string {
	h := sha256.Sum256([]byte(t.Unit + "|" + t.Name))
	return filepath.Join(projDir(id), "drafts", hex.EncodeToString(h[:])+".json")
}

func treeFingerprint(want map[string]string) (string, error) {
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		f, err := os.Open(want[k])
		if err != nil {
			return "", err
		}
		fh := sha256.New()
		_, err = io.Copy(fh, f)
		f.Close()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%d:%s:%x\n", len(k), k, fh.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func safeDraftPath(rel string) bool {
	return rel != "" && !strings.ContainsAny(rel, "\\:\x00") && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, "/") &&
		filepath.ToSlash(filepath.Clean(rel)) == rel && rel != ".." && !strings.HasPrefix(rel, "../") && allowedSource(rel)
}

func loadDraft(id string, t FnInfo, base string) *retryDraft {
	f, err := os.Open(draftPath(id, t))
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, draftLimit+1))
	if err != nil || len(b) > draftLimit {
		return nil
	}
	var d retryDraft
	if json.Unmarshal(b, &d) != nil || d.Base != base || !(d.Match > t.Match && d.Match < 100) {
		return nil
	}
	for rel := range d.Files {
		if !safeDraftPath(rel) {
			return nil
		}
	}
	for _, rel := range d.Deleted {
		if !safeDraftPath(rel) {
			return nil
		}
		if _, ok := d.Files[rel]; ok {
			return nil
		}
	}
	return &d
}

func saveDraft(id string, t FnInfo, base string, match float64, files map[string]string, deleted []string) error {
	d := retryDraft{Base: base, Match: match, Files: map[string][]byte{}, Deleted: deleted}
	if !(match > t.Match && match < 100) {
		return fmt.Errorf("not an improvement")
	}
	if old := loadDraft(id, t, base); old != nil && old.Match >= match {
		return nil
	}
	total := 0
	for rel, path := range files {
		if !safeDraftPath(rel) {
			return fmt.Errorf("invalid draft path")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(f, int64(draftLimit-total+1)))
		f.Close()
		if err != nil {
			return err
		}
		total += len(b)
		if total > draftLimit {
			return fmt.Errorf("draft too large")
		}
		d.Files[rel] = b
	}
	for _, rel := range deleted {
		if !safeDraftPath(rel) {
			return fmt.Errorf("invalid deletion")
		}
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if len(b) > draftLimit {
		return fmt.Errorf("draft too large")
	}
	path := draftPath(id, t)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

func restoreDraft(id string, d *retryDraft) error {
	// src has just been reconstructed by resetSrc; do not apply a draft elsewhere.
	for rel := range d.Files {
		if err := checkDraftDestination(srcDir(id), rel); err != nil {
			return err
		}
	}
	for _, rel := range d.Deleted {
		if err := checkDraftDestination(srcDir(id), rel); err != nil {
			return err
		}
	}
	for rel, b := range d.Files {
		if !safeDraftPath(rel) {
			return fmt.Errorf("invalid draft path")
		}
		path := filepath.Join(srcDir(id), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(path, b, 0644); err != nil {
			return err
		}
	}
	for _, rel := range d.Deleted {
		if !safeDraftPath(rel) {
			return fmt.Errorf("invalid deletion")
		}
		if err := os.Remove(filepath.Join(srcDir(id), filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func checkDraftDestination(root, rel string) error {
	if !safeDraftPath(rel) {
		return fmt.Errorf("invalid draft path")
	}
	path := root
	parts := append([]string{""}, strings.Split(rel, "/")...)
	for _, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("draft destination contains a symbolic link")
		}
	}
	return nil
}
