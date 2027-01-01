package main

// What an AI session may touch.
//
// Whatever an AI tool opens is sent to the company behind it, and game files must never leave this
// computer. So a session on a GameCube, Wii or adapter project gets none of the AI tool's own abilities:
// no commands, no file access, no web. The app serves six small tools instead, on this computer only,
// that can see the AI's own copy of the project's source and nothing else. This does not depend on a
// sandbox, so it is the same on Windows, Linux and in Docker.
//
//   src/     what the AI sees: public source, plus the one piece's assembly in .sparecycles/target.s
//   verify/  the only copy with game files. The app builds here itself and hands back just the result.

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

const (
	confineTitle   = ".sparecycles/title.txt"
	confineTarget  = ".sparecycles/target.s"
	confineMaxRead = 60 << 10 // one answer from a tool
	confineMaxFile = 4 << 20
)

// workbench is the AI's view of one project folder. Every path it accepts is relative to root.
type workbench struct {
	root     string
	mayWrite func(rel string) bool
	check    func(ctx context.Context) string
	mu       sync.Mutex // one tool at a time: a build must not see a half-finished edit
}

// locate turns a path from the AI into a real one. It refuses anything outside the folder, links of every
// kind, and the places where a project keeps game files.
func (w *workbench) locate(rel string) (clean, abs string, err error) {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	if rel == "" {
		rel = "."
	}
	if strings.ContainsAny(rel, ":\x00") || strings.HasPrefix(rel, "/") || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", "", fmt.Errorf("only paths inside the project folder can be used, for example src/main.c")
	}
	clean = path.Clean(rel)
	switch strings.ToLower(strings.TrimRight(strings.SplitN(clean, "/", 2)[0], ". ")) {
	case "orig", "build", ".git":
		if clean != "." {
			return "", "", fmt.Errorf("%s is not available here: game files and build output stay with the app", clean)
		}
	}
	abs = w.root
	for _, part := range strings.Split(clean, "/") {
		info, err := os.Lstat(abs)
		if err == nil && !info.IsDir() {
			return "", "", fmt.Errorf("%s is not a folder of this project", path.Dir(clean))
		}
		abs = filepath.Join(abs, part)
	}
	if info, err := os.Lstat(abs); err == nil && !info.IsDir() && !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("%s is not an ordinary file", clean)
	}
	return clean, abs, nil
}

func (w *workbench) read(rel string) (string, string, error) {
	clean, abs, err := w.locate(rel)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", "", fmt.Errorf("%s does not exist", clean)
	}
	if info.IsDir() {
		return "", "", fmt.Errorf("%s is a folder; use list_files", clean)
	}
	if info.Size() > confineMaxFile {
		return "", "", fmt.Errorf("%s is too large to open here", clean)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", "", fmt.Errorf("%s could not be read", clean)
	}
	return clean, string(b), nil
}

func (w *workbench) readFile(rel string, start, count int) (string, error) {
	clean, text, err := w.read(rel)
	if err != nil {
		return "", err
	}
	if strings.ContainsRune(text, 0) {
		return "", fmt.Errorf("%s is not a text file", clean)
	}
	lines := strings.SplitAfter(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	start = max(start, 1)
	if count < 1 {
		count = 2000
	}
	var out strings.Builder
	i := start - 1
	for ; i < len(lines) && i < start-1+count && out.Len() < confineMaxRead; i++ {
		out.WriteString(lines[i])
	}
	if i < len(lines) {
		fmt.Fprintf(&out, "\n[lines %d to %d of %d; read on with start_line %d]", start, i, len(lines), i+1)
	}
	return out.String(), nil
}

// each visits the ordinary files below rel, skipping the same places locate refuses.
func (w *workbench) each(rel string, visit func(rel, abs string, info os.FileInfo) bool) error {
	clean, abs, err := w.locate(rel)
	if err != nil {
		return err
	}
	if !fileExists(abs) {
		return fmt.Errorf("%s does not exist", clean)
	}
	return filepath.Walk(abs, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		r, _ := filepath.Rel(w.root, p)
		r = filepath.ToSlash(r)
		if _, _, err := w.locate(r); err != nil {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Mode().IsRegular() && !visit(r, p, info) {
			return filepath.SkipAll
		}
		return nil
	})
}

func (w *workbench) listFiles(rel, contains string) (string, error) {
	clean, abs, err := w.locate(rel)
	if err != nil {
		return "", err
	}
	var names []string
	if contains != "" {
		err = w.each(rel, func(r, _ string, _ os.FileInfo) bool {
			if strings.Contains(strings.ToLower(r), strings.ToLower(contains)) {
				names = append(names, r)
			}
			return len(names) < 500
		})
	} else {
		ents, readErr := os.ReadDir(abs)
		if readErr != nil {
			return "", fmt.Errorf("%s is not a folder of this project", clean)
		}
		for _, e := range ents {
			r := path.Join(clean, e.Name())
			if _, _, err := w.locate(r); err != nil {
				continue
			}
			if e.IsDir() {
				r += "/"
			}
			names = append(names, r)
			if len(names) == 2000 {
				names = append(names, "[more files not shown]")
				break
			}
		}
	}
	if len(names) == 0 && err == nil {
		return "no files", nil
	}
	return strings.Join(names, "\n"), err
}

func (w *workbench) search(ctx context.Context, pattern, rel string) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("that pattern is not a valid regular expression: %v", err)
	}
	var out strings.Builder
	found := 0
	err = w.each(rel, func(r, abs string, info os.FileInfo) bool {
		if ctx.Err() != nil {
			return false
		}
		if info.Size() > confineMaxFile {
			return true
		}
		b, err := os.ReadFile(abs)
		if err != nil || strings.ContainsRune(string(b[:min(len(b), 4096)]), 0) || !re.Match(b) {
			return true
		}
		for i, line := range strings.Split(string(b), "\n") {
			if re.MatchString(line) {
				line = strings.TrimRight(line, "\r")
				if len(line) > 300 {
					line = line[:300] + "…"
				}
				fmt.Fprintf(&out, "%s:%d: %s\n", r, i+1, line)
				if found++; found >= 200 || out.Len() > confineMaxRead {
					out.WriteString("[more matches not shown; narrow the search]")
					return false
				}
			}
		}
		return true
	})
	if err == nil && found == 0 {
		return "no matches", nil
	}
	return out.String(), err
}

func (w *workbench) save(clean, abs, old, text string) (string, error) {
	if clean != confineTitle {
		if !w.mayWrite(clean) {
			return "", fmt.Errorf("%s may not be changed; only the project's source files can", clean)
		}
		if err := includePolicy(old, text); err != nil {
			return "", err
		}
	}
	if len(text) > confineMaxFile {
		return "", fmt.Errorf("that is too large for a source file")
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", fmt.Errorf("%s could not be saved", clean)
	}
	if err := writeFileAtomic(abs, []byte(text)); err != nil {
		return "", fmt.Errorf("%s could not be saved", clean)
	}
	return "saved " + clean, nil
}

func (w *workbench) writeFile(rel, text string) (string, error) {
	clean, abs, err := w.locate(rel)
	if err != nil {
		return "", err
	}
	old := ""
	if fileExists(abs) {
		if _, old, err = w.read(rel); err != nil {
			return "", err
		}
		if !utf8.ValidString(old) { // Japanese comments in an older encoding would be destroyed
			return "", fmt.Errorf("%s uses an older text encoding; change it with edit_file", clean)
		}
	}
	return w.save(clean, abs, old, text)
}

func (w *workbench) editFile(rel, from, to string, all bool) (string, error) {
	clean, old, err := w.read(rel)
	if err != nil {
		return "", err
	}
	_, abs, _ := w.locate(rel)
	if from == "" || from == to {
		return "", fmt.Errorf("old_text must be the exact text to replace, and different from new_text")
	}
	if strings.Contains(old, "\r\n") {
		crlf := func(s string) string {
			return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
		}
		from, to = crlf(from), crlf(to)
	}
	n := strings.Count(old, from)
	if n == 0 {
		return "", fmt.Errorf("old_text was not found in %s; read the file again", clean)
	}
	if n > 1 && !all {
		return "", fmt.Errorf("old_text appears %d times in %s; include more lines around it", n, clean)
	}
	return w.save(clean, abs, old, strings.ReplaceAll(old, from, to))
}

var (
	lineSplice  = regexp.MustCompile(`(?:\\|\?\?/)[ \t]*\r?\n`)
	includeRe   = regexp.MustCompile(`(?s)(?:#|%:|\?\?=)(?:[ \t\v\f\r]|/\*.*?\*/)*(?:include_next|include|import|embed)\b([^\n]*)`)
	includeName = regexp.MustCompile(`^(?:[ \t]|/\*[^\n]*?\*/)*(?:"([^"]+)"|<([^>]+)>)`)
	includeSafe = regexp.MustCompile(`^[A-Za-z0-9_+.\-/ ]+$`)
)

// includePolicy stops new code from pulling in a file from elsewhere on this computer. The compiler runs
// outside the AI's reach, but its error messages go back to the AI and quote the lines they complain about.
func includePolicy(before, after string) error {
	known := map[string]int{}
	list := func(text string) [][]string {
		return includeRe.FindAllStringSubmatch(lineSplice.ReplaceAllString(text, ""), -1)
	}
	for _, m := range list(before) {
		known[strings.TrimSpace(m[1])]++
	}
	for _, m := range list(after) {
		key := strings.TrimSpace(m[1])
		if known[key] > 0 {
			known[key]--
			continue
		}
		name := ""
		if n := includeName.FindStringSubmatch(m[1]); n != nil {
			name = n[1] + n[2]
		}
		local := includeSafe.MatchString(name) && !strings.HasPrefix(name, "/")
		for _, part := range strings.Split(strings.ToLower(name), "/") {
			if part = strings.TrimSpace(part); part == ".." || part == "orig" || part == "build" {
				local = false
			}
		}
		if !local {
			return fmt.Errorf("new #include lines must name one of the project's own headers, without .. or a full path")
		}
	}
	return nil
}

// ---------- the AI's folder ----------

// clearAIFolder removes everything that is not public project source from the AI's folder. Versions up to
// 0.1 kept the unpacked game and a whole build in there.
func clearAIFolder(src string, want map[string]string) error {
	top := map[string]bool{}
	for rel := range want {
		top[strings.SplitN(rel, "/", 2)[0]] = true
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !top[e.Name()] {
			if err := removeTree(filepath.Join(src, e.Name())); err != nil {
				return fmt.Errorf("could not clear the AI's folder: %w", err)
			}
		}
	}
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if _, ok := want[filepath.ToSlash(rel)]; ok && info.Mode().IsRegular() {
			return nil
		}
		return os.Remove(p)
	})
}

// gameFileIn returns the name of a game file found below dir. It is the last look before a session starts.
func gameFileIn(id, dir string) string {
	sizes := map[int64][]string{}
	_ = filepath.Walk(gameDir(id), func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() && info.Size() >= 1024 {
			sizes[info.Size()] = append(sizes[info.Size()], p)
		}
		return nil
	})
	found := ""
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		for _, game := range sizes[info.Size()] {
			if sameFile(game, p) {
				found, _ = filepath.Rel(dir, p)
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

// ---------- the one piece's assembly ----------

// writeTargetListing puts the original assembly of one function, and the data it refers to, in the AI's
// folder. It reports whether a listing was found.
func writeTargetListing(p Project, t FnInfo) bool {
	text := targetListing(verifyDir(p.ID), t)
	dst := filepath.Join(srcDir(p.ID), filepath.FromSlash(confineTarget))
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	if text == "" {
		_ = os.Remove(dst)
		return false
	}
	return os.WriteFile(dst, []byte(text), 0o644) == nil
}

func targetListing(verify string, t FnInfo) string {
	unit := strings.TrimSuffix(t.Source, path.Ext(t.Source))
	unit = strings.TrimPrefix(strings.TrimPrefix(unit, "src/"), "libs/")
	base := path.Base(unit)
	best, bestRank := "", 0
	for _, root := range []string{filepath.Join(verify, "build"), filepath.Join(verify, "asm")} {
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || filepath.Ext(p) != ".s" || info.Size() > 64<<20 {
				return nil
			}
			name := strings.TrimSuffix(info.Name(), ".s")
			if name != base && name != t.Name {
				return nil
			}
			slash := filepath.ToSlash(p)
			rank := 1
			if name == t.Name || strings.HasSuffix(slash, "/asm/"+unit+".s") {
				rank = 2
			}
			if rank <= bestRank {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			if part := functionListing(string(b), t.Name); part != "" {
				best, bestRank = part, rank
			}
			return nil
		})
	}
	return best
}

var (
	listingStart = regexp.MustCompile(`^\s*\.(fn|obj)\s+("[^"]+"|[^\s,]+)`)
	listingName  = regexp.MustCompile(`"[^"]+"|[A-Za-z_@$.?][\w@$.?<>]*`)
	gnuLabel     = regexp.MustCompile(`^\s*(?:glabel|dlabel|jlabel|nonmatching|\.globl|\.global)\s+([^\s,]+)`)
)

// functionListing cuts one function out of a file's listing, plus the data blocks it names directly.
func functionListing(text, fn string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	blocks := map[string][2]int{}
	var order []string
	for i := 0; i < len(lines); i++ {
		m := listingStart.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		end := i
		for end < len(lines)-1 && !strings.HasPrefix(strings.TrimSpace(lines[end]), ".end"+m[1]) {
			end++
		}
		name := strings.Trim(m[2], `"`)
		blocks[name] = [2]int{i, end + 1}
		order = append(order, name)
		i = end
	}
	block, ok := blocks[fn]
	if !ok {
		return gnuListing(lines, fn)
	}
	body := strings.Join(lines[block[0]:block[1]], "\n")
	uses := map[string]bool{}
	for _, name := range listingName.FindAllString(body, -1) {
		name = strings.Trim(name, `"`)
		uses[name] = true
		if at := strings.LastIndex(name, "@"); at > 0 { // lbl_80001234@ha
			uses[name[:at]] = true
		}
	}
	out := body + "\n"
	for _, name := range order {
		at := blocks[name]
		if name != fn && uses[name] && strings.Contains(lines[at[0]], ".obj") && at[1]-at[0] <= 400 {
			out += "\n" + strings.Join(lines[at[0]:at[1]], "\n") + "\n"
		}
	}
	return out
}

// gnuListing handles the one-function-per-file style of the N64 and PS2 tools.
func gnuListing(lines []string, fn string) string {
	start, end := -1, len(lines)
	for i, line := range lines {
		m := gnuLabel.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if m[1] == fn && start < 0 {
			start = i
		} else if m[1] != fn && start >= 0 {
			end = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	return strings.Join(lines[start:end], "\n") + "\n"
}

// ---------- the check ----------

// confinedCheck builds the AI's current files in the app's own copy and returns only the result.
func confinedCheck(ctx context.Context, p Project, base *Report, t FnInfo) string {
	setLiveFor(p.ID, "working", "Checking the AI's latest try")
	defer setLiveFor(p.ID, "working", "AI is working on: "+friendlyName(t.Pretty))
	ok, match, note, _, _ := verifyCandidate(ctx, p, base, t)
	if ctx.Err() != nil {
		return "the check was stopped"
	}
	if ok {
		return "MATCH 100.000% for " + t.Name + ". Done: write the title line and stop."
	}
	built := false // whether our copy now holds the compiled result of the files being checked
	switch note {
	case noteNoBuild:
		// Ninja repeats just the failed step, so this gets the compiler's message quickly.
		if err := buildIn(ctx, p, verifyDir(p.ID), false, nil); err != nil {
			return "build failed\n" + withoutPaths(p, tail(err.Error(), 6000))
		}
	case noteUnchanged:
		// Nothing to judge yet, but the AI may want to see where the function stands before its first edit.
		if _, adapted := recipes.Lookup(p.Repo); !adapted && t.Match > 0 {
			built = syncTree(p.ID, verifyDir(p.ID), desired(p.ID)) == nil && buildIn(ctx, p, verifyDir(p.ID), false, nil) == nil
		}
	default:
		built = noteAfterBuild(note)
	}
	answer := fmt.Sprintf("MATCH %.3f%% for %s. %s", match, t.Name, withoutPaths(p, note))
	if built {
		if diff := compiledDifference(ctx, p, t); diff != "" {
			answer += "\n" + withoutPaths(p, diff)
		}
	}
	return answer
}

// withoutPaths takes the names of folders on this computer, which often hold the user's name, out of text.
func withoutPaths(p Project, text string) string {
	home, _ := os.UserHomeDir()
	for _, r := range [][2]string{{verifyDir(p.ID), "."}, {srcDir(p.ID), "."}, {projDir(p.ID), "."}, {toolsDir(), "<tools>"}, {dataDir, "<app>"}, {home, "~"}} {
		if len(r[0]) < 4 {
			continue
		}
		text = strings.ReplaceAll(text, r[0], r[1])
		text = strings.ReplaceAll(text, filepath.ToSlash(r[0]), r[1])
	}
	return text
}
