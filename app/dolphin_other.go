//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
)

// dolphinConfigFiles lists where Dolphin may keep Dolphin.ini, following
// SetUserDirectory in Dolphin's Source/Core/UICommon/UICommon.cpp.
func dolphinConfigFiles(home string, env func(string) string) []string {
	var out []string
	if user := env("DOLPHIN_EMU_USERPATH"); user != "" {
		out = append(out, filepath.Join(user, "Config", "Dolphin.ini"))
	}
	if runtime.GOOS == "darwin" {
		return append(out, filepath.Join(home, "Library", "Application Support", "Dolphin", "Config", "Dolphin.ini"))
	}
	// The old folder wins over the XDG one when it exists.
	if old := filepath.Join(home, ".dolphin-emu"); isDir(old) {
		out = append(out, filepath.Join(old, "Config", "Dolphin.ini"))
	}
	config := env("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	return append(out,
		filepath.Join(config, "dolphin-emu", "Dolphin.ini"),
		filepath.Join(home, ".var", "app", "org.DolphinEmu.dolphin-emu", "config", "dolphin-emu", "Dolphin.ini"))
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}
