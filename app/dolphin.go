package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Dolphin keeps its game folders in Dolphin.ini, section [General]:
// ISOPaths = <count>, then ISOPath0, ISOPath1 and so on
// (Source/Core/Core/Config/MainSettings.cpp, GetIsoPaths).
func parseDolphinFolders(r io.Reader) []string {
	values := map[string]string{}
	section := ""
	scan := bufio.NewScanner(io.LimitReader(r, 4<<20))
	scan.Buffer(make([]byte, 64<<10), 1<<20)
	for scan.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scan.Text(), "\ufeff"))
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(line[1 : len(line)-1])
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || section != "general" || strings.HasPrefix(line, "#") {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		values[strings.ToLower(strings.TrimSpace(key))] = value
	}
	count, err := strconv.Atoi(values["isopaths"])
	if err != nil || count < 0 {
		return nil
	}
	if count > 50 {
		count = 50
	}
	var out []string
	for i := 0; i < count; i++ {
		if path := values["isopath"+strconv.Itoa(i)]; path != "" {
			out = append(out, path)
		}
	}
	return out
}

// dolphinGameFolders reads Dolphin's own settings, never the folders themselves.
func dolphinGameFolders() []string {
	home, _ := os.UserHomeDir()
	var out []string
	seen := map[string]bool{}
	for _, file := range dolphinConfigFiles(home, os.Getenv) {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		if st, err := f.Stat(); err == nil && st.Mode().IsRegular() {
			for _, folder := range parseDolphinFolders(f) {
				if filepath.IsAbs(folder) && !seen[folder] {
					seen[folder] = true
					out = append(out, folder)
				}
			}
		}
		f.Close()
	}
	return out
}
