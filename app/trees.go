package main

// Folder layout per project (all under the user's work folder, projects/<id>/):
//
//   base/      the project's code exactly as downloaded (pristine, never touched by the AI)
//   accepted/  files from pieces that passed verification (overlay on base) + .deleted.json
//   game/      the user's game files, extracted (copied into src/ and verify/)
//   src/       the AI's working copy. Reset to base+accepted before every attempt.
//   verify/    OUR copy. Only the app writes here; every piece is judged by a build in this folder.
//   sc/        the check script the AI runs (outside src/, so the AI can't change it)
//
// The AI can only influence verify/ through allowed source files that we copy over ourselves.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

func baseDir(id string) string     { return filepath.Join(projDir(id), "base") }
func acceptedDir(id string) string { return filepath.Join(projDir(id), "accepted") }
func gameDir(id string) string     { return filepath.Join(projDir(id), "game") }
func verifyDir(id string) string   { return filepath.Join(projDir(id), "verify") }
func scDir(id string) string       { return filepath.Join(projDir(id), "sc") }
func deletedPath(id string) string { return filepath.Join(acceptedDir(id), ".deleted.json") }

// ---------- download (no git needed) ----------

// fetchProject downloads the branch as a tarball into base/ and records a manifest of file hashes.
func fetchProject(ctx context.Context, p Project) (string, error) {
	if r, ok := recipes.Lookup(p.Repo); ok && r.ID == "n64-gex" {
		return fetchRecipeSource(ctx, p, r)
	}
	key := "proj:" + p.ID
	setInstall(key, "Looking up the latest code", nil, false)
	ref := p.Branch
	if r, ok := recipes.Lookup(p.Repo); ok {
		ref = r.Commit
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if fullCommit.MatchString(ref) {
		c.SHA = ref // already exact
	} else {
		b, err := githubAPI("GET", "repos/"+p.Repo+"/commits/"+ref, nil, "")
		if err != nil {
			return "", err
		}
		_ = json.Unmarshal(b, &c)
	}
	if c.SHA == "" {
		return "", fmt.Errorf("could not find branch %s", p.Branch)
	}
	if r, ok := recipes.Lookup(p.Repo); ok && c.SHA != r.Commit {
		return "", fmt.Errorf("the project source does not match its reviewed build recipe")
	}
	tgz := filepath.Join(projDir(p.ID), "code.tar.gz")
	setInstall(key, "Downloading the project", nil, false)
	if err := downloadReporting(ctx, "https://codeload.github.com/"+p.Repo+"/tar.gz/"+c.SHA, tgz, downloadProgress(key, "Downloading the project")); err != nil {
		return "", err
	}
	tmp := filepath.Join(projDir(p.ID), "unpack")
	_ = os.RemoveAll(tmp)
	if err := extract(tgz, tmp); err != nil {
		return "", err
	}
	ents, _ := os.ReadDir(tmp)
	if len(ents) != 1 {
		return "", fmt.Errorf("unexpected download layout")
	}
	if err := removeTree(baseDir(p.ID)); err != nil {
		return "", err
	}
	if err := renameRetry(filepath.Join(tmp, ents[0].Name()), baseDir(p.ID)); err != nil {
		return "", err
	}
	_ = os.RemoveAll(tmp)
	_ = os.Remove(tgz)
	m := map[string]string{"__commit": c.SHA}
	walkTracked(baseDir(p.ID), func(rel, abs string) { m[rel] = fileSHA1(abs) })
	mb, _ := json.Marshal(m)
	_ = os.WriteFile(manifestPath(p.ID), mb, 0o644)
	setInstall(key, "Downloaded", nil, true)
	return c.SHA, nil
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func manifestCommit(id string) string {
	b, _ := os.ReadFile(manifestPath(id))
	var m map[string]string
	_ = json.Unmarshal(b, &m)
	return m["__commit"]
}

// ---------- desired tree = base + accepted - deleted ----------

func readDeleted(id string) map[string]bool {
	out := map[string]bool{}
	b, err := os.ReadFile(deletedPath(id))
	if err == nil {
		var l []string
		_ = json.Unmarshal(b, &l)
		for _, x := range l {
			out[x] = true
		}
	}
	return out
}

func writeDeleted(id string, d map[string]bool) {
	var l []string
	for k := range d {
		l = append(l, k)
	}
	sort.Strings(l)
	b, _ := json.Marshal(l)
	_ = os.MkdirAll(acceptedDir(id), 0o755)
	_ = writeFileAtomic(deletedPath(id), b)
}

// desired maps every tracked file to the file it should be copied from.
func desired(id string) map[string]string {
	m := map[string]string{}
	walkTracked(baseDir(id), func(rel, abs string) { m[rel] = abs })
	walkTracked(acceptedDir(id), func(rel, abs string) {
		if rel != ".deleted.json" {
			m[rel] = abs
		}
	})
	for rel := range readDeleted(id) {
		delete(m, rel)
	}
	return m
}

// syncTree makes dst's tracked files exactly match want (copy changed, delete extra), then places the
// game files. build/ and other ignored folders are left alone.
func syncTree(id, dst string, want map[string]string) error {
	_ = os.MkdirAll(dst, 0o755)
	have := map[string]string{}
	p, _ := projectByID(id)
	walkProjectTracked(p, dst, func(rel, abs string) { have[rel] = abs })
	for rel, abs := range have {
		if _, ok := want[rel]; !ok {
			_ = os.Remove(abs)
		}
	}
	for rel, from := range want {
		to := filepath.Join(dst, filepath.FromSlash(rel))
		if have[rel] != "" && sameFile(from, to) {
			continue
		}
		_ = os.MkdirAll(filepath.Dir(to), 0o755)
		if err := copyFile(from, to); err != nil {
			return err
		}
	}
	// game files (orig/...) are local only; copy if missing or different size
	return filepath.Walk(gameDir(id), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(gameDir(id), p)
		to := filepath.Join(dst, rel)
		if st, e := os.Stat(to); e == nil && st.Size() == info.Size() {
			return nil
		}
		_ = os.MkdirAll(filepath.Dir(to), 0o755)
		return copyFile(p, to)
	})
}

// seedSrc gives the AI's copy our finished first build, file times included, so its first check is a quick
// rebuild. Without it the check downloads every build tool again, which cannot work at all when the AI's
// commands have no internet access.
func seedSrc(id string) error {
	src, from := srcDir(id), verifyDir(id)
	if fileExists(filepath.Join(src, "build")) {
		return nil
	}
	tmp := src + ".new"
	if err := removeTree(tmp); err != nil {
		return err
	}
	err := filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		to := filepath.Join(tmp, rel)
		if info.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if err := copyFile(p, to); err != nil {
			return err
		}
		return os.Chtimes(to, info.ModTime(), info.ModTime())
	})
	if err == nil {
		// Folder times too, after every copy is done: the compilers are tracked by folder.
		err = filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
			if err != nil || !info.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(from, p)
			return os.Chtimes(filepath.Join(tmp, rel), info.ModTime(), info.ModTime())
		})
	}
	if err == nil {
		err = removeTree(src)
	}
	if err == nil {
		err = renameRetry(tmp, src)
	}
	return err
}

func sameFile(a, b string) bool {
	sa, e1 := os.Stat(a)
	sb, e2 := os.Stat(b)
	if e1 != nil || e2 != nil || sa.Size() != sb.Size() {
		return false
	}
	return fileSHA1(a) == fileSHA1(b)
}

// resetSrc puts the AI's copy back to base+accepted and removes anything that could change how the
// project's own Python build scripts behave (stray .py files, __pycache__, our old helper files).
func resetSrc(id string) error {
	src := srcDir(id)
	want := desired(id)
	if err := syncTree(id, src, want); err != nil {
		return err
	}
	_ = filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			if info.Name() == "__pycache__" || rel == ".sparecycles" {
				_ = os.RemoveAll(p)
				return filepath.SkipDir
			}
			if rel == "build" || rel == "orig" || rel == ".git" {
				return filepath.SkipDir
			}
		}
		return nil
	})
	return nil
}

// ---------- the user's game file ----------

type GameCheck struct {
	OK      bool   `json:"ok"`
	Title   string `json:"title,omitempty"`
	Message string `json:"message"`
	Name    string `json:"name"`
	SizeMB  int    `json:"sizeMB"`
}

// checkGameFile accepts a disc image or main.dol, extracts what the project needs into game/ (local
// only) and compares the SHA-1 with the project's expected one.
func checkGameFile(p Project, path string) GameCheck {
	return checkGameFileContext(context.Background(), p, path)
}

func checkGameFileContext(ctx context.Context, p Project, path string) GameCheck {
	if archiveExtension(path) {
		return checkGameArchive(ctx, p, path)
	}
	select {
	case importSlot <- struct{}{}:
		defer func() { <-importSlot }()
	case <-ctx.Done():
		return importFailure(GameCheck{}, ctx.Err())
	}
	st, err := os.Stat(path)
	if err != nil {
		return GameCheck{Title: "File could not be opened", Message: "DecompQuest could not open that file. It may have moved, or the browser may have lost access to it. Choose the file again and retry."}
	}
	gc := GameCheck{Name: filepath.Base(path), SizeMB: int(st.Size() >> 20)}
	if isDD(p) {
		return ddCheckGame(ctx, p, path, gc)
	}
	if _, adapted := recipes.Lookup(p.Repo); adapted {
		return checkAdapterGameFile(ctx, p, path, gc)
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".dol" {
		hash, err := hashImport(ctx, path)
		if err != nil {
			return importFailure(gc, err)
		}
		if !strings.EqualFold(hash, p.SHA1) {
			gc.Title, gc.Message = wrongGameVersion(p, "", -1)
			return gc
		}
		dest := filepath.Join(gameDir(p.ID), filepath.FromSlash(p.DolPath))
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return importFailure(gc, err)
		}
		f, err := os.CreateTemp(filepath.Dir(dest), ".import-*.dol")
		if err != nil {
			return importFailure(gc, err)
		}
		tmp := f.Name()
		defer os.Remove(tmp)
		input, err := os.Open(path)
		if err != nil {
			f.Close()
			return importFailure(gc, err)
		}
		err = copyImport(ctx, f, input, importBudget(filepath.Dir(dest)))
		input.Close()
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			var copied string
			copied, err = hashImport(ctx, tmp)
			if err == nil && !strings.EqualFold(copied, p.SHA1) {
				err = fmt.Errorf("file changed while copying")
			}
		}
		if err == nil {
			err = replaceImported(tmp, dest)
		}
		if err != nil {
			gc.Title = "The game file could not be saved"
			gc.Message = "This is the correct game, but DecompQuest could not copy it into the work folder. Check that the folder has free space and allows writing, then try again. More detail: " + tail(err.Error(), 180)
			return gc
		}
		gc.OK, gc.Message = true, "Correct version"
		return gc
	}
	dtk, err := ensureDTK(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return importFailure(gc, ctx.Err())
		}
		gc.Title = "The disc-reading tool is not ready"
		gc.Message = "DecompQuest needs a small helper tool to open GameCube and Wii discs, but it could not set that tool up. Check the internet connection and free disk space, then try again. More detail: " + tail(err.Error(), 180)
		return gc
	}
	if err := os.MkdirAll(projDir(p.ID), 0755); err != nil {
		return importFailure(gc, err)
	}
	tmp, err := os.MkdirTemp(projDir(p.ID), ".disc-import-")
	if err != nil {
		return importFailure(gc, err)
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "disc")
	budget := importBudget(tmp)
	if budget <= 0 {
		return importFailure(gc, fmt.Errorf("no storage budget"))
	}
	extractCtx, cancelExtraction := context.WithCancel(ctx)
	defer cancelExtraction()
	done := make(chan struct{})
	guardResult := make(chan string, 1)
	go guardDiscSpace(extractCtx, tmp, budget, cancelExtraction, done, guardResult)
	c := limitedCmd(extractCtx, tmp, nil, dtk, "disc", "extract", "-q", path, out)
	b, extractErr := runCaptured(c)
	close(done)
	if why := <-guardResult; why != "" {
		gc.Title = "Storage limit reached"
		gc.Message = why
		return gc
	}
	if err := extractErr; err != nil {
		if ctx.Err() != nil {
			return importFailure(gc, ctx.Err())
		}
		gc.Title = "This file could not be read as a game disc"
		gc.Message = "DecompQuest could not open this as a GameCube or Wii disc. The file may be damaged, may be for another console, or may be an unsupported compressed format. Choose an extracted .iso, .rvz, .ciso, .gcm or .dol file and try again. More detail: " + tail(strings.TrimSpace(string(b)), 180)
		return gc
	}
	dol := filepath.Join(out, "sys", "main.dol")
	hash, hashErr := hashImport(ctx, dol)
	if ctx.Err() != nil {
		return importFailure(gc, ctx.Err())
	}
	if hashErr != nil || !strings.EqualFold(hash, p.SHA1) {
		code, revision := extractedDiscIdentity(out)
		hasDOL := fileExists(dol)
		_ = os.RemoveAll(out)
		if !hasDOL {
			gc.Title = "The main game program is missing"
			gc.Message = "The disc opened, but it does not contain the main game program this project needs. It may be an update disc, a bonus disc, or an incomplete copy. Choose a full copy of the game and try again."
		} else {
			gc.Title, gc.Message = wrongGameVersion(p, code, revision)
		}
		return gc
	}
	dest := filepath.Join(gameDir(p.ID), filepath.FromSlash(p.OrigDir))
	if ctx.Err() != nil {
		return importFailure(gc, ctx.Err())
	}
	if err := replaceImported(out, dest); err != nil {
		gc.Title = "The game files could not be saved"
		gc.Message = "The disc is correct, but DecompQuest could not move its files into the work folder. Check that the folder has free space and allows writing, then try again. More detail: " + tail(err.Error(), 180)
		return gc
	}
	gc.OK, gc.Message = true, "Correct version"
	return gc
}

func extractedDiscIdentity(out string) (string, int) {
	b, err := os.ReadFile(filepath.Join(out, "sys", "boot.bin"))
	if err != nil || len(b) < 8 {
		return "", -1
	}
	return string(b[:6]), int(b[7])
}

func wrongGameVersion(p Project, actualCode string, actualRevision int) (string, string) {
	want := p.Region
	if p.Revision != "" {
		want += " Rev " + p.Revision + " copy"
	} else if actualCode != "" && strings.EqualFold(actualCode, p.Version) {
		want += " copy in the exact revision used by this project"
	} else {
		want += " copy"
	}
	want += " (" + p.Version + ")"
	title := "Wrong game version"
	message := "This is not the exact game version this project uses. This project needs the " + want + "."
	if actualCode != "" {
		if !strings.EqualFold(actualCode, p.Version) {
			title = "Wrong game"
		}
		message += " The file you chose is " + actualCode
		if actualRevision >= 0 {
			message += fmt.Sprintf(" Rev %d", actualRevision)
		}
		message += "."
	} else {
		message += " The file you chose belongs to a different version."
	}
	message += " Choose the " + want + " and try again."
	return title, message
}

func gameReady(p Project) bool {
	return fileExists(filepath.Join(gameDir(p.ID), filepath.FromSlash(p.DolPath)))
}

// ---------- build + report (in a given folder) ----------

func buildIn(ctx context.Context, p Project, dir string, full bool, log func(string)) error {
	defer withState(func() { live.BuildStage = ""; live.BuildEstimate = 0; live.BuildStarted = time.Time{} })
	steps, err := adapterSteps(p, full)
	if err != nil {
		return err
	}
	if r, ok := recipes.Lookup(p.Repo); ok {
		got, err := hashImport(ctx, filepath.Join(dir, filepath.FromSlash(r.Input)))
		if err != nil || got != r.InputSHA1 {
			return fmt.Errorf("the saved game copy is missing or changed; add the correct game file again before building")
		}
		if full {
			if err := clearAdapterOutput(dir, r); err != nil {
				return err
			}
		}
	}
	for _, s := range steps {
		key := p.ID + "|" + manifestCommit(p.ID) + "|" + fmt.Sprint(full) + "|" + filepath.Base(s[0]) + "|" + strings.Join(s[1:], "\x1f")
		started := time.Now()
		withState(func() {
			live.BuildStage = filepath.Base(s[0])
			live.BuildStarted = started
			live.BuildEstimate = st.BuildSeconds[key]
		})
		cmd := limitedCmd(ctx, dir, append(adapterEnv(p), certEnv()...), s[0], s[1:]...)
		out, err := runCaptured(cmd)
		if log != nil {
			log(tail(out, 1500))
		}
		if err != nil {
			return fmt.Errorf("%s failed: %v\n%s", filepath.Base(s[0]), err, tail(out, 1500))
		}
		withState(func() {
			if st.BuildSeconds == nil {
				st.BuildSeconds = map[string]float64{}
			}
			if len(st.BuildSeconds) > 512 {
				st.BuildSeconds = map[string]float64{}
			}
			st.BuildSeconds[key] = time.Since(started).Seconds()
		})
	}
	if full {
		return verifyAdapterOutput(ctx, p, dir)
	}
	return nil
}

type FnInfo struct {
	Unit   string  `json:"unit"`
	Source string  `json:"source"`
	Name   string  `json:"name"`
	Pretty string  `json:"pretty"`
	Size   int     `json:"size"`
	Match  float64 `json:"match"`
}

type Report struct {
	MatchedCodePct float64
	MatchedCode    int64
	TotalCode      int64
	Fns            map[string]FnInfo // key unit|name
	UnitFns        map[string][]string
}

func readReportIn(p Project, dir string) (*Report, error) {
	path := filepath.Join(dir, filepath.FromSlash(p.Report))
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Measures struct {
			MatchedCodePercent float64 `json:"matched_code_percent"`
			TotalCode          string  `json:"total_code"`
			MatchedCode        string  `json:"matched_code"`
		} `json:"measures"`
		Units []struct {
			Name     string `json:"name"`
			Metadata struct {
				SourcePath string `json:"source_path"`
			} `json:"metadata"`
			Functions []struct {
				Name     string  `json:"name"`
				Size     string  `json:"size"`
				Fuzzy    float64 `json:"fuzzy_match_percent"`
				Metadata struct {
					Demangled string `json:"demangled_name"`
				} `json:"metadata"`
			} `json:"functions"`
		} `json:"units"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	r := &Report{MatchedCodePct: raw.Measures.MatchedCodePercent, Fns: map[string]FnInfo{}, UnitFns: map[string][]string{}}
	fmt.Sscan(raw.Measures.TotalCode, &r.TotalCode)
	fmt.Sscan(raw.Measures.MatchedCode, &r.MatchedCode)
	for _, u := range raw.Units {
		for _, f := range u.Functions {
			var sz int
			fmt.Sscan(f.Size, &sz)
			pretty := f.Metadata.Demangled
			if pretty == "" {
				pretty = f.Name
			}
			r.Fns[u.Name+"|"+f.Name] = FnInfo{Unit: u.Name, Source: u.Metadata.SourcePath, Name: f.Name, Pretty: pretty, Size: sz, Match: f.Fuzzy}
			r.UnitFns[u.Name] = append(r.UnitFns[u.Name], u.Name+"|"+f.Name)
		}
	}
	if recipe, ok := recipes.Lookup(p.Repo); ok {
		if recipe.ID == "n64-gex" {
			if err := normalizeGex64Report(dir, r); err != nil {
				return nil, err
			}
		} else {
			if err := normalizeAdapterReport(dir, r, nil); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

// ---------- one round of work ----------

func workOnce(ctx context.Context, p Project) error {
	setLive("setup", "Getting build tools ready")
	if err := ensureBuildTools(); err != nil {
		return err
	}
	if err := ensureAdapterTools(ctx, p); err != nil {
		return err
	}
	recipe, adapted := recipes.Lookup(p.Repo)
	needsFetch := !fileExists(manifestPath(p.ID)) || !fileExists(filepath.Join(baseDir(p.ID), "configure.py"))
	if adapted {
		needsFetch = manifestCommit(p.ID) != recipe.Commit
	}
	if needsFetch {
		setLive("setup", "Downloading "+p.Game)
		if _, err := fetchProject(ctx, p); err != nil {
			return err
		}
	}
	// older versions kept the game inside src/
	if !gameReady(p) {
		if old := filepath.Join(srcDir(p.ID), filepath.FromSlash(p.DolPath)); fileExists(old) && strings.EqualFold(fileSHA1(old), p.SHA1) {
			dest := filepath.Join(gameDir(p.ID), filepath.FromSlash(p.DolPath))
			_ = os.MkdirAll(filepath.Dir(dest), 0o755)
			_ = copyFile(old, dest)
		}
	}
	if !gameReady(p) {
		withConfig(func(c *Config) {
			for i := range c.Projects {
				if c.Projects[i].ID == p.ID {
					c.Projects[i].GameOK = false
				}
			}
		})
		return fmt.Errorf("your game file for %s is missing, add it again", p.Game)
	}
	if adapted {
		if err := os.RemoveAll(verifyDir(p.ID)); err != nil {
			return err
		}
	}
	if err := syncTree(p.ID, verifyDir(p.ID), desired(p.ID)); err != nil {
		return err
	}
	setLive("setup", "Preparing a clean build of "+p.Game+" for the next attempt")
	stopWatching := watchFirstBuild("proj:"+p.ID, verifyDir(p.ID))
	err := buildIn(ctx, p, verifyDir(p.ID), adapted, liveLog)
	stopWatching()
	if err != nil {
		return err
	}
	base, err := readReportIn(p, verifyDir(p.ID))
	if err != nil {
		return fmt.Errorf("no progress report after build: %v", err)
	}
	withState(func() { st.ProjectPct[p.ID] = base.MatchedCodePct; st.ProjectCode[p.ID] = float64(base.TotalCode) })
	snapshotTools(p)
	if !adapted {
		if err := seedSrc(p.ID); err != nil {
			return err
		}
	}

	stMu.Lock()
	skip := map[string]bool{}
	for _, pc := range st.Pieces {
		if pc.Project == p.ID && retryCoolingDown(pc, time.Now()) {
			skip[pc.Unit+"|"+pc.Function] = true
		}
	}
	stMu.Unlock()
	claimed := claimedSources(p)
	var target *FnInfo
	for _, t := range pickTargets(base, verifyDir(p.ID), skip, 40) {
		if claimed[filepath.Base(t.Source)] {
			continue
		}
		t := t
		target = &t
		break
	}
	if target == nil {
		setLive("waiting", "No open pieces right now for "+p.Game)
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Minute):
		}
		return nil
	}
	return attempt(ctx, p, base, *target)
}

func attempt(ctx context.Context, p Project, base *Report, t FnInfo) error {
	src := srcDir(p.ID)
	key := p.ID + "|" + t.Unit + "|" + t.Name
	piece := &Piece{ID: randCode(8), Project: p.ID, Unit: t.Unit, Source: t.Source, Function: t.Name, Pretty: t.Pretty,
		Title: friendlyName(t.Pretty), Emoji: "🧩", Size: t.Size, StartMatch: t.Match, Match: t.Match,
		Status: "working", Started: time.Now(), Updated: time.Now()}
	if base.TotalCode > 0 {
		piece.GainPct = float64(t.Size) * 100 / float64(base.TotalCode)
	}
	withState(func() {
		st.Tried[key]++
		reused := false
		for _, old := range st.Pieces {
			if old.Project == p.ID && old.Unit == t.Unit && old.Function == t.Name && old.Status == "tricky" {
				old.Status, old.Note, old.Match, old.Updated = "working", "", t.Match, time.Now()
				old.StartMatch = t.Match
				piece, reused = old, true
				break
			}
		}
		piece.Attempts = st.Tried[key]
		piece.Improved = false
		piece.RetryRequested = false
		if !reused {
			st.Pieces = append(st.Pieces, piece)
		}
		live.PieceID = piece.ID
		live.Log = nil
	})
	if err := resetSrc(p.ID); err != nil {
		return err
	}
	fingerprint, err := treeFingerprint(desired(p.ID))
	if err != nil {
		return err
	}
	resume := ""
	withState(func() { piece.BestMatch = 0 })
	if d := loadDraft(p.ID, t, fingerprint); d != nil {
		if err := restoreDraft(p.ID, d); err != nil {
			return err
		}
		resume = fmt.Sprintf("\nThe working copy includes a saved draft independently checked at %.4f%%, versus the original %.4f%%. Improve this draft. It is NOT an accepted match; all normal checks still apply.\n", d.Match, t.Match)
		withState(func() { piece.BestMatch = d.Match })
	}
	check := writeCheckScript(p, t)
	c := getConfig()
	stMu.Lock()
	used := st.WeeklyPct
	if st.UsageProvider != c.Provider {
		used = -1
	}
	stMu.Unlock()
	model, why := chooseModel(c, t.Size, piece.Attempts, used)
	withState(func() { piece.Model, piece.ModelReason = model, why })
	setLive("working", "AI is working on: "+piece.Title)
	res := runAI(ctx, src, buildPrompt(p, t, check)+resume, check, model, c.Provider, func(ln string) { liveLog(summarizeEvent(ln)) })
	noteUsage(c, piece, res)
	if title, emoji := readTitle(src); title != "" {
		withState(func() { piece.Title, piece.Emoji = title, emoji })
	}
	if ctx.Err() != nil || res.LimitHit {
		note := "Paused before it finished"
		if res.LimitHit {
			note = "Ran out of AI usage mid-way; will retry"
		}
		withState(func() { st.Tried[key]-- }) // pauses don't count as a failed try
		finishPiece(piece, "tricky", t.Match, note)
		return nil
	}
	setLive("verifying", "Double-checking the AI's work with a clean rebuild")
	if res.Blocked {
		skipBlocked(piece, key)
		return nil
	}
	if res.Err != nil {
		logf("AI session failed: %v", res.Err)
		withState(func() { st.Tried[key]--; piece.Attempts = st.Tried[key] })
		finishPiece(piece, "tricky", t.Match, "The AI session failed before verification. Check your sign-in and selected model. No work from this attempt was accepted.")
		stopShift("The AI session failed. Paused to protect your usage. Check sign-in and model access in Settings, then press Start.")
		return nil
	}
	ok, match, note, files, dels := verifyCandidate(ctx, p, base, t)
	if !ok {
		if files == nil {
			// A changed size or regression elsewhere invalidates the candidate's
			// apparent score. Do not advertise it as checked progress.
			match = t.Match
		}
		if files != nil && match > t.Match {
			if err := saveDraft(p.ID, t, fingerprint, match, files, dels); err != nil {
				note += ". Could not save this draft for a later attempt."
			} else {
				improved, best := false, match
				withState(func() {
					if match > piece.BestMatch {
						piece.Improved = true
						piece.BestMatch = match
						improved = true
					}
					best = piece.BestMatch
				})
				if improved {
					note += ". Checked partial code saved locally for the next attempt; not counted as completed work."
				} else {
					note += fmt.Sprintf(". Kept your previously checked %.4f%% draft for the next attempt; this attempt did not improve it.", best)
				}
			}
		}
		empty := note == "The AI didn't change anything"
		pause := recordEmptySession(empty)
		if pause {
			note += ". Three sessions in a row returned no code changes. The shift is paused to protect your usage; check the AI sign-in/model and try Start again. This does not prove the functions are unsolvable."
		}
		finishPiece(piece, "tricky", match, note)
		_ = syncTree(p.ID, verifyDir(p.ID), desired(p.ID)) // put our copy back
		if pause {
			stopShift(note)
		}
		return nil
	}
	recordEmptySession(false)
	saveAccepted(p.ID, files, dels)
	finishPiece(piece, "ready", 100, "Perfect match, ready to hand in")
	go sendStats()
	return nil
}

// noteUsage records the provider's quota and spend after one AI session.
func noteUsage(c Config, piece *Piece, res RunResult) {
	withState(func() {
		if res.WeeklyPct >= 0 {
			st.WeeklyPct = res.WeeklyPct
			st.UsageAt, st.UsageProvider = time.Now(), c.Provider
			st.ResetAt = res.ResetAt
		}
		if !res.ResetAt.IsZero() {
			st.ResetAt = res.ResetAt
		}
		if res.LimitHit {
			until := res.ResetAt
			if until.IsZero() || until.Before(time.Now()) {
				until = time.Now().Add(time.Hour)
			}
			st.LimitUntil = until
			st.LimitProvider = c.Provider
		}
		st.SpendWeek += res.CostUSD
		piece.CostUSD += res.CostUSD
	})
}

// ---------- verification: the app's own check, never the AI's word ----------

var asmRe = regexp.MustCompile(`(?i)\basm\b|__asm|#\s*pragma|_Pragma|\.incbin|\bopword\b|\bnofralloc\b`)

// verifyCandidate copies ONLY allowed source changes from the AI's folder into our verify/ copy,
// rebuilds there and checks the result. Returns the accepted files (path -> content source) and deletions.
func verifyCandidate(ctx context.Context, p Project, base *Report, t FnInfo) (bool, float64, string, map[string]string, []string) {
	src := srcDir(p.ID)
	want := desired(p.ID)
	files := map[string]string{}
	var dels []string
	seen := map[string]bool{}
	var bad string
	walkProjectTracked(p, src, func(rel, abs string) {
		seen[rel] = true
		if info, err := os.Lstat(abs); err != nil || !info.Mode().IsRegular() {
			if bad == "" {
				bad = rel
			}
			return
		}
		from, ok := want[rel]
		if ok && sameFile(from, abs) {
			return
		}
		if !adapterSourceAllowed(p, rel) {
			if bad == "" {
				bad = rel
			}
			return
		}
		files[rel] = abs
	})
	for rel := range want {
		if !seen[rel] {
			if adapterSourceAllowed(p, rel) {
				dels = append(dels, rel)
			} else if bad == "" {
				bad = rel
			}
		}
	}
	if bad != "" {
		return false, t.Match, "Touched a file it isn't allowed to (" + bad + ")", nil, nil
	}
	if len(files) == 0 && len(dels) == 0 {
		return false, t.Match, "The AI didn't change anything", nil, nil
	}
	for rel, abs := range files {
		if isCSource(rel) && addedLinesMatch(want[rel], abs, asmRe) {
			return false, t.Match, "Used a trick (inline assembly/pragma) instead of real code", nil, nil
		}
		if _, adapted := recipes.Lookup(p.Repo); adapted && addedLinesMatch(want[rel], abs, adapterAsmRe) {
			return false, t.Match, "Added original assembly instead of rebuilding the function as C or C++", nil, nil
		}
		if _, adapted := recipes.Lookup(p.Repo); adapted {
			if err := adapterSourcePolicy(want[rel], abs); err != nil {
				return false, t.Match, "The source did not pass the safe-edit check: " + err.Error(), nil, nil
			}
		}
	}
	// our copy = desired + candidate (snapshot the candidate files so later AI writes can't race us)
	cand := map[string]string{}
	for k, v := range want {
		cand[k] = v
	}
	stage := filepath.Join(projDir(p.ID), "stage")
	_ = os.RemoveAll(stage)
	for rel, abs := range files {
		dst := filepath.Join(stage, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		if err := copyFile(abs, dst); err != nil {
			return false, t.Match, err.Error(), nil, nil
		}
		if err := keepLineEndings(want[rel], dst); err != nil {
			return false, t.Match, err.Error(), nil, nil
		}
		cand[rel] = dst
		files[rel] = dst
	}
	for _, rel := range dels {
		delete(cand, rel)
	}
	vd := verifyDir(p.ID)
	if _, adapted := recipes.Lookup(p.Repo); adapted {
		if err := os.RemoveAll(vd); err != nil {
			return false, t.Match, err.Error(), nil, nil
		}
	}
	if err := syncTree(p.ID, vd, cand); err != nil {
		return false, t.Match, err.Error(), nil, nil
	}
	if err := buildIn(ctx, p, vd, false, liveLog); err != nil {
		return false, t.Match, "The project no longer builds", nil, nil
	}
	after, err := readReportIn(p, vd)
	if err != nil {
		return false, t.Match, "No progress report after rebuild", nil, nil
	}
	f, ok := after.Fns[t.Unit+"|"+t.Name]
	if !ok {
		return false, t.Match, "Couldn't find the piece after rebuild", nil, nil
	}
	if f.Size != t.Size {
		return false, f.Match, "Changed the size of the piece instead of matching it", nil, nil
	}
	for k, b := range base.Fns {
		a, ok := after.Fns[k]
		if !ok {
			return false, f.Match, "Removed another piece (" + friendlyName(b.Pretty) + ")", nil, nil
		}
		if a.Match+0.0001 < b.Match {
			return false, f.Match, "Made another piece worse (" + friendlyName(b.Pretty) + ")", nil, nil
		}
	}
	if after.MatchedCode < base.MatchedCode || after.TotalCode != base.TotalCode {
		return false, f.Match, "The overall match went down", nil, nil
	}
	if f.Match < 100 {
		return false, f.Match, fmt.Sprintf("Got to %s; the AI tried and handed it back", pctText(f.Match)), files, dels
	}
	if recipe, adapted := recipes.Lookup(p.Repo); adapted {
		if recipe.ID == "ps2-stretch-panic" {
			var changed []string
			for rel := range files {
				changed = append(changed, rel)
			}
			for _, step := range stretchPanicLintSteps(adapterPython(p), changed) {
				out, err := runCaptured(limitedCmd(ctx, vd, adapterEnv(p), step[0], step[1:]...))
				if err != nil {
					return false, f.Match, "The project's source-quality check did not pass: " + tail(out, 600), nil, nil
				}
			}
		}
		if err := buildIn(ctx, p, vd, true, liveLog); err != nil {
			return false, f.Match, "The whole game did not pass its exact-byte check: " + tail(err.Error(), 600), nil, nil
		}
		withState(func() { st.ProjectPct[p.ID] = after.MatchedCodePct })
		return true, 100, "", files, dels
	}
	// Whole file now matches? Mark it Matching in configure.py ourselves, but only if the full build
	// (which links and checks the game's checksum) still passes.
	if unitComplete(after, t.Unit) {
		if cfgFile, ok := tryFlipMatching(p, vd, t.Source); ok {
			if err := buildIn(ctx, p, vd, true, liveLog); err == nil {
				files["configure.py"] = cfgFile
			} else {
				_ = copyFile(cand["configure.py"], filepath.Join(vd, "configure.py"))
				_ = buildIn(ctx, p, vd, false, nil)
			}
		}
	}
	withState(func() { st.ProjectPct[p.ID] = after.MatchedCodePct })
	return true, 100, "", files, dels
}

func unitComplete(r *Report, unit string) bool {
	for _, k := range r.UnitFns[unit] {
		if r.Fns[k].Match < 100 {
			return false
		}
	}
	return len(r.UnitFns[unit]) > 0
}

// tryFlipMatching changes this one source file's NonMatching to Matching in verify/configure.py.
// Returns a stable copy of the new configure.py.
func tryFlipMatching(p Project, vd, source string) (string, bool) {
	cfgPath := filepath.Join(vd, "configure.py")
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return "", false
	}
	rel := source
	for _, pre := range []string{"src/", "libs/"} {
		rel = strings.TrimPrefix(rel, pre)
	}
	lines := strings.Split(string(b), "\n")
	changed := false
	for i, ln := range lines {
		if strings.Contains(ln, `"`+rel+`"`) && strings.Contains(ln, "NonMatching") {
			lines[i] = strings.Replace(ln, "NonMatching", "Matching", 1)
			changed = true
			break
		}
	}
	if !changed {
		return "", false
	}
	nb := []byte(strings.Join(lines, "\n"))
	if err := os.WriteFile(cfgPath, nb, 0o644); err != nil {
		return "", false
	}
	stable := filepath.Join(projDir(p.ID), "stage", "configure.py")
	_ = os.MkdirAll(filepath.Dir(stable), 0o755)
	_ = os.WriteFile(stable, nb, 0o644)
	return stable, true
}

// allowedSource: what the AI may change. configure.py is NOT allowed (the app flips Matching itself).
func allowedSource(rel string) bool {
	if strings.HasPrefix(rel, "config/") {
		return strings.HasSuffix(rel, "/symbols.txt") || strings.HasSuffix(rel, "/splits.txt")
	}
	for _, bad := range []string{"tools/", "orig/", "build/", ".github/", ".sparecycles/", "docs/"} {
		if strings.HasPrefix(rel, bad) {
			return false
		}
	}
	return isCSource(rel)
}

// addedLinesMatch reports whether lines present in newPath but not in oldPath match re.
func addedLinesMatch(oldPath, newPath string, re *regexp.Regexp) bool {
	ob, _ := os.ReadFile(oldPath)
	nb, _ := os.ReadFile(newPath)
	count := map[string]int{}
	for _, l := range strings.Split(string(ob), "\n") {
		count[strings.TrimSpace(l)]++
	}
	for _, l := range strings.Split(string(nb), "\n") {
		k := strings.TrimSpace(l)
		if count[k] > 0 {
			count[k]--
			continue
		}
		if re.MatchString(k) {
			return true
		}
	}
	return false
}

// saveAccepted adds verified files to the accepted overlay (atomic writes, under the hand-in lock).
func saveAccepted(id string, files map[string]string, dels []string) {
	handMu.Lock()
	defer handMu.Unlock()
	d := readDeleted(id)
	for rel, from := range files {
		dst := filepath.Join(acceptedDir(id), filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		b, err := os.ReadFile(from)
		if err == nil {
			_ = writeFileAtomic(dst, b)
		}
		delete(d, rel)
	}
	for _, rel := range dels {
		d[rel] = true
		_ = os.Remove(filepath.Join(acceptedDir(id), filepath.FromSlash(rel)))
	}
	writeDeleted(id, d)
}

func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return renameOver(tmp, path)
}

// renameOver replaces dst. Windows refuses while anything has dst open, and when dst is read-only.
func renameOver(tmp, dst string) error {
	if runtime.GOOS == "windows" {
		if info, err := os.Stat(dst); err == nil && info.Mode().Perm()&0o200 == 0 {
			_ = os.Chmod(dst, 0o666)
		}
	}
	return renameRetry(tmp, dst)
}

// keepLineEndings turns Windows line endings an editor added back into the project's own, so a small fix
// does not show up as a change to every line.
func keepLineEndings(original, edited string) error {
	b, err := os.ReadFile(edited)
	if err != nil || !bytes.Contains(b, []byte("\r\n")) {
		return err
	}
	if old, err := os.ReadFile(original); err == nil && bytes.Contains(old, []byte("\r\n")) {
		return nil
	}
	return os.WriteFile(edited, bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), 0o644)
}

// ---------- the check script the AI runs ----------

// snapshotTools records hashes of the build tools in OUR verify/ build, so the check script can throw
// away any tool the AI tampered with in its own copy.
func snapshotTools(p Project) {
	tools := map[string]string{}
	td := filepath.Join(verifyDir(p.ID), "build", "tools")
	ents, _ := os.ReadDir(td)
	for _, e := range ents {
		if !e.IsDir() {
			tools[e.Name()] = fileSHA1(filepath.Join(td, e.Name()))
		}
	}
	b, _ := json.Marshal(tools)
	_ = os.MkdirAll(scDir(p.ID), 0o755)
	_ = os.WriteFile(filepath.Join(scDir(p.ID), "tools.json"), b, 0o644)
}

func writeCheckScript(p Project, t FnInfo) string {
	_ = os.MkdirAll(scDir(p.ID), 0o755)
	protected := map[string]string{}
	for rel, from := range desired(p.ID) {
		if !adapterSourceAllowed(p, rel) {
			protected[rel] = from
		}
	}
	pb, _ := json.Marshal(protected)
	_ = os.WriteFile(filepath.Join(scDir(p.ID), "protected.json"), pb, 0o644)
	steps, stepErr := adapterSteps(p, false)
	if stepErr != nil {
		steps = [][]string{{venvBin("python"), "-c", "raise SystemExit('No reviewed build adapter')"}}
	}
	stepsJSON, _ := json.Marshal(steps)
	_, adapted := recipes.Lookup(p.Repo)
	adaptedNumber := 0
	if adapted {
		adaptedNumber = 1
	}
	script := fmt.Sprintf(`# DecompQuest check: puts protected files back, rebuilds, prints how well one function matches.
import hashlib, json, os, re, shutil, subprocess, sys
SC = %q
UNIT, FN, REPORT, JOBS = %q, %q, %q, %q
BUILD_STEPS = json.loads(%q)
ADAPTED, SOURCE, PYTHON_BIN = %d, %q, %q
def sha(p):
    h = hashlib.sha1()
    with open(p, "rb") as f:
        for b in iter(lambda: f.read(1 << 20), b""): h.update(b)
    return h.hexdigest()
prot = json.load(open(os.path.join(SC, "protected.json"), encoding="utf-8"))
fixed = 0
for rel, src in prot.items():
    if not os.path.exists(rel) or sha(rel) != sha(src):
        os.makedirs(os.path.dirname(rel) or ".", exist_ok=True); shutil.copyfile(src, rel); fixed += 1
    if ADAPTED: shutil.copymode(src, rel)
for root, dirs, files in os.walk("."):
    rr = os.path.relpath(root, ".").replace(os.sep, "/")
    if rr.split("/")[0] in ("build", "orig", ".git") or (ADAPTED and rr == "tools/mwccgap"): dirs[:] = []; continue
    for d in list(dirs):
        if d == "__pycache__": shutil.rmtree(os.path.join(root, d), True); dirs.remove(d)
    for f in files:
        rel = os.path.normpath(os.path.join(rr, f)).replace(os.sep, "/")
        if f.endswith((".py", ".pyc")) and rel not in prot: os.remove(os.path.join(root, f))
tools = json.load(open(os.path.join(SC, "tools.json"), encoding="utf-8"))
for name, h in tools.items():
    p = os.path.join("build", "tools", name)
    if os.path.exists(p) and sha(p) != h: os.remove(p)
if fixed: print("note: put back %%d file(s) you are not allowed to change" %% fixed)
env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1", RAYON_NUM_THREADS=JOBS)
env["PATH"] = PYTHON_BIN + os.pathsep + env.get("PATH", "")
for args in BUILD_STEPS:
    if subprocess.call(args, env=env) != 0: sys.exit("build failed")
d = json.load(open(REPORT, encoding="utf-8"))
for u in d["units"]:
    if u["name"] == UNIT:
        for f in u.get("functions", []):
            if f["name"] == FN:
                score = f.get("fuzzy_match_percent", 0)
                if ADAPTED:
                    text = open(SOURCE, encoding="utf-8", errors="replace").read().replace("\\\n", "").replace("\\\r\n", "")
                    text = re.sub(r"/\*.*?\*/|//[^\n]*", " ", text, flags=re.S)
                    if re.search(r'\bINCLUDE_(?:ASM|RODATA)\s*\(\s*"[^"]*"\s*,\s*' + re.escape(FN) + r'\s*\)', text): score = 0
                print("MATCH %%.3f%%%% for %%s" %% (score, FN)); sys.exit(0)
print("function not found in report")
`, scDir(p.ID), t.Unit, t.Name, p.Report, fmt.Sprint(currentLimits().Cores), string(stepsJSON), adaptedNumber, t.Source, filepath.Dir(adapterPython(p)))
	path := filepath.Join(scDir(p.ID), "check.py")
	_ = os.WriteFile(path, []byte(script), 0o644)
	_ = os.MkdirAll(filepath.Join(srcDir(p.ID), ".sparecycles"), 0o755)
	_ = os.Remove(filepath.Join(srcDir(p.ID), ".sparecycles", "title.txt"))
	return path
}

func buildPrompt(p Project, t FnInfo, check string) string {
	editRules := "Only edit C/C++ source/header files (and config/*/symbols.txt or splits.txt if truly needed).\n  Do not edit configure.py; the app marks a file as Matching by itself when every function matches."
	assemblyLocation := "under build/ (look for the unit's .s file)"
	if _, adapted := recipes.Lookup(p.Repo); adapted {
		editRules = "Only edit the C/C++ source files under src/. Do not edit headers, preprocessor rules, assembly, configuration or tools.\n  Replace this function's INCLUDE_ASM placeholder with real C/C++ if present; do not add assembly placeholders or change matching flags.\n  A 100% function report is provisional: the app must independently rebuild and byte-check the whole game before accepting it."
		assemblyLocation = "under asm/ (look for the function name); original assembly is reference-only"
	}
	return fmt.Sprintf(`You are helping the %s decompilation project (%s, %s) through DecompQuest.
Goal: make ONE function compile to exactly the original bytes.

Function: %s  (%s)
Source file: %s
Report unit: %s
Current match: %.2f%%%%

First read the project's own rules: %s, and CLAUDE.md / AGENTS.md if present. Follow them.
Check your work any time with exactly this command:  python "%s"   (prints MATCH nn%%%%)
The original assembly for this file is %s if you need it.

Rules (the app re-checks all of these in its own clean copy and throws the work away if any is broken):
- %s
- No inline assembly, #pragma tricks, goto hacks, fake matches, or edits to tools/, orig/, build/, config hashes.
- Do not make any other function worse or change its size. Write natural, readable code with real names and types.
- Stop when it is 100%%%%, or when you are clearly stuck (better to hand back than to cheat).

Finally write ONE line to .sparecycles/title.txt: an emoji, a space, then a short plain-English
description of what this function does in the game for a non-programmer (max 9 words),
e.g. "🛒 Rebuilding the shop menu: prices & buying".
`, p.Game, p.Console, p.Version, t.Pretty, t.Name, t.Source, t.Unit, t.Match, p.Rules, check, assemblyLocation, editRules)
}

// ---------- small helpers ----------

func copyFile(a, b string) error {
	info, err := os.Lstat(a)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("only regular files can be copied")
	}
	in, err := os.Open(a)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(b), ".decompquest-copy-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer os.Remove(tmp)
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	// Checked-in original compiler tools must remain executable in our clean
	// build copy. Never propagate setuid/setgid or other special mode bits.
	if err = out.Chmod(info.Mode().Perm()); err != nil {
		out.Close()
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	return renameOver(tmp, b)
}
