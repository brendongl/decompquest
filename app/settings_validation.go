package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
)

func validateConfigPatch(patch map[string]json.RawMessage) error {
	raw, err := json.Marshal(patch)
	var typed Config
	if err != nil || json.Unmarshal(raw, &typed) != nil {
		return errors.New("A setting has the wrong type. Nothing was changed; enter numbers in numeric fields and try again.")
	}
	if raw, ok := patch["moneyCap"]; ok && (bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || !validSpendingCap(typed.MoneyCap)) {
		return errors.New("Set a weekly spending cap greater than zero. Zero does not mean unlimited; nothing was changed.")
	}
	if _, ok := patch["diskGB"]; ok && (typed.DiskGB < 5 || typed.DiskGB > 1000000) {
		return errors.New("Set a work-folder disk limit between 5 and 1,000,000 GB. Nothing was changed.")
	}
	if _, ok := patch["workDir"]; ok && !workDirUsable(runtime.GOOS, typed.WorkDir) {
		return errors.New("The original game compilers cannot work in that folder, because its name has letters outside plain English (like é or ü). Pick a folder such as C:\\DecompQuest instead. Nothing was changed.")
	}
	return nil
}

// workDirUsable: on Windows the 20-year-old compilers these projects need cannot start from a folder whose
// path has non-English letters.
func workDirUsable(goos, dir string) bool {
	if goos != "windows" {
		return true
	}
	for _, r := range dir {
		if r > 126 {
			return false
		}
	}
	return true
}

// defaultWorkDir is a folder in the user's home, or next to it for a Windows user called, say, José.
func defaultWorkDir(home string) string {
	dir := filepath.Join(home, "SpareCycles")
	if workDirUsable(runtime.GOOS, dir) {
		return dir
	}
	// Any user may create a folder on the system drive; the shared folder is the fallback where that is locked down.
	for _, dir := range []string{filepath.Join(os.Getenv("SystemDrive")+`\`, "DecompQuest"), filepath.Join(os.Getenv("PUBLIC"), "DecompQuest")} {
		if filepath.IsAbs(dir) && os.MkdirAll(dir, 0o755) == nil {
			return dir
		}
	}
	return dir
}

func validSpendingCap(cap float64) bool {
	return cap > 0 && !math.IsNaN(cap) && !math.IsInf(cap, 0)
}
