package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// dolphinConfigFiles lists where Dolphin may keep Dolphin.ini, following
// SetUserDirectory in Dolphin's Source/Core/UICommon/UICommon.cpp: a folder set
// in the registry, then Documents, then AppData. A portable copy keeps a "User"
// folder next to Dolphin.exe, so the usual places to unzip it are tried too.
func dolphinConfigFiles(home string, env func(string) string) []string {
	var out []string
	add := func(user string) {
		if filepath.IsAbs(user) {
			out = append(out, filepath.Join(user, "Config", "Dolphin.ini"))
		}
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Dolphin Emulator`, registry.QUERY_VALUE); err == nil {
		if user, _, err := k.GetStringValue("UserConfigPath"); err == nil {
			add(user)
		}
		k.Close()
	}
	documents, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
	if err != nil {
		documents = filepath.Join(home, "Documents")
	}
	add(filepath.Join(documents, "Dolphin Emulator"))
	add(filepath.Join(env("APPDATA"), "Dolphin Emulator"))
	for _, base := range []string{env("ProgramFiles"), env("LOCALAPPDATA"), filepath.Join(home, "Downloads"),
		filepath.Join(home, "Desktop"), documents, env("SystemDrive") + `\`, home} {
		if !filepath.IsAbs(base) {
			continue
		}
		for _, pattern := range []string{`Dolphin*\User\Config\Dolphin.ini`, `Dolphin*\Dolphin*\User\Config\Dolphin.ini`} {
			found, _ := filepath.Glob(filepath.Join(base, pattern))
			out = append(out, found...)
		}
	}
	return out
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}
