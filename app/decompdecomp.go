package main

// Support for projects shared as a decompdecomp save (https://github.com/n-delic/decompdecomp):
// one C file per function under src/ and best/, plus decompdecomp.json. There is no whole-game
// build. Each function is compiled with the game's original compiler and compared with the player's
// own copy, by decompdecomp's judge running in a bubblewrap sandbox.

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/ghpr"
)

const (
	ddSourceLimit = 200 << 10
	ddNearMiss    = 90.0 // percent from which a second, harder session is worth its cost
	ddTemplate    = "decompdecomp"
	// The revision the save's own verifier pins. Changing it needs an application release.
	ddRevision = "4edd17e11987ba2ac03ebdd6b226cc8b799b081b"
	ddBatch    = 10 // matches per hand-in: these maintainers merge big batches, not a stream of small ones
)

//go:embed decompdecomp/dq_dd.py
var ddHelper []byte

// ddRepos are the reviewed saves. Both the repository and the game fingerprint must match.
var ddRepos = map[string]string{
	"ensapra/champions-of-norrath": "89fc400cf533d3eacca4264c8c315ad30d9fd735",
}

var ddName = regexp.MustCompile(`^[A-Za-z0-9_$.]{1,200}$`)
var ddCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func isDD(p Project) bool { return p.Template == ddTemplate }

func ddHostSupported() bool {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return false
	}
	_, err := exec.LookPath("bwrap")
	return err == nil
}

// ddApply turns a catalogue entry for a reviewed save into a selectable project.
func ddApply(p Project) (Project, bool) {
	sha, ok := ddRepos[strings.ToLower(p.Repo)]
	if !ok {
		return p, false
	}
	p.Template, p.SHA1, p.DolPath, p.OrigDir, p.Report = ddTemplate, sha, "game.path", "", ""
	p.Supported = (p.AIPolicy == "welcomes" || p.AIPolicy == "assisted") && ddHostSupported()
	p.SupportNote = "Linux x86-64 with bubblewrap. Your own disc image is read once; every function is checked byte for byte."
	if !ddHostSupported() {
		p.SupportNote = "This project needs Linux x86-64 with bubblewrap (bwrap) installed."
	}
	return p, true
}

func ddRoot() string   { return filepath.Join(toolsDir(), "adapters", ddTemplate) }
func ddPython() string { return filepath.Join(ddRoot(), "venv", "bin", "python") }
func ddEnv() []string {
	return []string{"XDG_DATA_HOME=" + filepath.Join(ddRoot(), "data"), "PYTHONDONTWRITEBYTECODE=1"}
}
func ddHelperPath(id string) string { return filepath.Join(scDir(id), "dq_dd.py") }
func ddHome(id string) string       { return filepath.Join(projDir(id), "home") }
func ddStatePath(id string) string  { return filepath.Join(projDir(id), "decompdecomp-state.json") }

type ddState struct {
	Slug   string `json:"slug"`
	Commit string `json:"commit"`
	// Older syncs recorded the commit without updating compilers or symbol names.
	InputsSynced bool `json:"inputsSynced"`
}

func ddLoadState(id string) ddState {
	var s ddState
	b, err := os.ReadFile(ddStatePath(id))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func ddTools(ctx context.Context, p Project) error {
	if !ddHostSupported() {
		return fmt.Errorf("%s needs Linux x86-64 with bubblewrap (bwrap) installed", p.Game)
	}
	if err := ensureBuildTools(); err != nil {
		return err
	}
	stamp := filepath.Join(ddRoot(), "revision")
	if got, err := os.ReadFile(stamp); err != nil || string(got) != ddRevision || !fileExists(ddPython()) {
		uv := filepath.Join(toolsDir(), "bin", exe("uv"))
		venv := filepath.Join(ddRoot(), "venv")
		for _, args := range [][]string{
			{uv, "venv", "--clear", "--python", venvBin("python"), venv},
			{uv, "pip", "install", "--python", ddPython(), "decompnet @ git+https://github.com/n-delic/decompdecomp.git@" + ddRevision},
		} {
			out, err := runCaptured(limitedCmd(ctx, "", ddEnv(), args[0], args[1:]...))
			if err != nil {
				return fmt.Errorf("could not install decompdecomp: %w\n%s", err, tail(out, 800))
			}
		}
		if err := os.WriteFile(stamp, []byte(ddRevision), 0600); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(scDir(p.ID), 0755); err != nil {
		return err
	}
	// Left alone when current: parallel workers may be starting it right now.
	if got, err := os.ReadFile(ddHelperPath(p.ID)); err == nil && bytes.Equal(got, ddHelper) {
		return nil
	}
	return writeFileAtomic(ddHelperPath(p.ID), ddHelper)
}

// ddRun runs one helper command and decodes its result line.
func ddRun(ctx context.Context, p Project, out any, args ...string) error {
	cmd := limitedCmd(ctx, scDir(p.ID), ddEnv(), ddPython(), append([]string{"-I", ddHelperPath(p.ID)}, args...)...)
	text, err := runCaptured(cmd)
	if err != nil {
		return fmt.Errorf("decompdecomp %s failed: %v\n%s", args[0], err, tail(text, 1200))
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if rest, ok := strings.CutPrefix(lines[i], "DQ-JSON "); ok {
			return json.Unmarshal([]byte(rest), out)
		}
	}
	return fmt.Errorf("decompdecomp %s returned no result\n%s", args[0], tail(text, 1200))
}

// ddCheckGame accepts the player's disc image or program file and remembers where it is.
func ddCheckGame(ctx context.Context, p Project, path string, gc GameCheck) GameCheck {
	if err := os.MkdirAll(gameDir(p.ID), 0755); err != nil {
		return importFailure(gc, err)
	}
	if err := ddTools(ctx, p); err != nil {
		gc.Title, gc.Message = "The disc-reading tools are not ready", tail(err.Error(), 300)
		return gc
	}
	var got struct {
		SHA1 string `json:"sha1"`
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return importFailure(gc, err)
	}
	if err := ddRun(ctx, p, &got, "identify", "--game", abs); err != nil {
		gc.Title, gc.Message = "This file could not be read as a PlayStation 2 game", "Choose a full .iso of your own copy and try again. "+tail(err.Error(), 200)
		return gc
	}
	if !strings.EqualFold(got.SHA1, p.SHA1) {
		gc.Title, gc.Message = wrongGameVersion(p, "", -1)
		return gc
	}
	// An uploaded or unpacked copy inside the work folder is removed by the importer: keep it until setup.
	if rel, err := filepath.Rel(projDir(p.ID), abs); err == nil && filepath.IsLocal(rel) && filepath.Dir(abs) != gameDir(p.ID) {
		kept := filepath.Join(gameDir(p.ID), "disc"+strings.ToLower(filepath.Ext(abs)))
		_ = os.Remove(kept)
		if err := os.Link(abs, kept); err != nil {
			return importFailure(gc, err)
		}
		abs = kept
	}
	if err := os.WriteFile(filepath.Join(gameDir(p.ID), p.DolPath), []byte(abs), 0600); err != nil {
		return importFailure(gc, err)
	}
	gc.OK, gc.Message = true, "Correct version"
	return gc
}

func ddDisc(p Project) string {
	b, _ := os.ReadFile(filepath.Join(gameDir(p.ID), p.DolPath))
	return strings.TrimSpace(string(b))
}

type ddTotals struct {
	Total        int   `json:"total"`
	Matched      int   `json:"matched"`
	Open         int   `json:"open"`
	TotalBytes   int64 `json:"total_bytes"`
	MatchedBytes int64 `json:"matched_bytes"`
}

func ddRecordTotals(p Project, t ddTotals) {
	if t.TotalBytes == 0 {
		return
	}
	withState(func() {
		st.ProjectPct[p.ID] = float64(t.MatchedBytes) * 100 / float64(t.TotalBytes)
		st.ProjectCode[p.ID] = float64(t.TotalBytes)
	})
}

// Count mappings as they are decoded, including repeated units and shared filenames.
type ddHeaderList []string

func (names *ddHeaderList) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return fmt.Errorf("the project's header list is invalid")
	}
	for d.More() {
		if len(*names) >= 128 {
			return fmt.Errorf("the project's header list cannot be checked safely")
		}
		if _, err := d.Token(); err != nil {
			return err
		}
		var name string
		if err := d.Decode(&name); err != nil || !ddName.MatchString(name) || strings.Contains(name, "..") || name == "." {
			return fmt.Errorf("the project's header list cannot be checked safely")
		}
		*names = append(*names, name)
	}
	_, err = d.Token()
	return err
}

func ddHeaders(b []byte) (ddHeaderList, error) {
	var m struct {
		Headers ddHeaderList `json:"headers"`
	}
	err := json.Unmarshal(b, &m)
	return m.Headers, err
}

// ddRestoreHeaders puts back a shared header that the project's latest commit lost. Without it nothing
// compiles the way the project compiles it. The last version in the project's own history is used, and
// it is included in the next hand-in, which says so.
func ddRestoreHeaders(p Project, commit string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(baseDir(p.ID), "decompdecomp.json"))
	if err != nil {
		return false, err
	}
	headers, err := ddHeaders(b)
	if err != nil {
		return false, err
	}
	restored := false
	for _, name := range headers {
		path := filepath.Join(baseDir(p.ID), "include", name)
		if fileExists(path) {
			continue
		}
		b, err := githubAPI("GET", "repos/"+p.Repo+"/commits?sha="+commit+"&per_page=1&path=include/"+name, nil, getConfig().GitHubToken)
		if err != nil {
			return false, err
		}
		var commits []struct {
			Parents []struct {
				SHA string `json:"sha"`
			} `json:"parents"`
		}
		if err := json.Unmarshal(b, &commits); err != nil || len(commits) == 0 || len(commits[0].Parents) == 0 {
			return false, fmt.Errorf("the project is missing include/%s and its history has no earlier copy", name)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return false, err
		}
		if err := download("https://raw.githubusercontent.com/"+p.Repo+"/"+commits[0].Parents[0].SHA+"/include/"+name, path); err != nil {
			return false, fmt.Errorf("could not recover include/%s: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(projDir(p.ID), "restored-"+name), []byte(commits[0].Parents[0].SHA), 0600); err != nil {
			return false, err
		}
		logf("%s: include/%s is missing from the latest code; using the copy from %s", p.ID, name, commits[0].Parents[0].SHA[:8])
		restored = true
	}
	return restored, nil
}

// Refresh the import between pools, never while a batch is using its symbol table.
func ddPrepare(ctx context.Context, p Project) (ddState, error) {
	handMu.Lock()
	defer handMu.Unlock()
	s := ddLoadState(p.ID)
	refetch := !fileExists(manifestPath(p.ID)) || !fileExists(filepath.Join(baseDir(p.ID), "decompdecomp.json"))
	if refetch {
		setLive("setup", "Downloading "+p.Game)
		if _, err := fetchProject(ctx, p); err != nil {
			return s, err
		}
	}
	commit := manifestCommit(p.ID)
	restored, err := ddRestoreHeaders(p, commit)
	if err != nil {
		return s, err
	}
	if s.Slug != "" && s.InputsSynced && s.Commit == commit && !restored && !refetch {
		return s, nil
	}
	// Restoring a header can change the judge's inputs even at the same commit.
	delete(ddVerifications, p.ID)
	var res struct {
		Slug string `json:"slug"`
		ddTotals
	}
	if s.Slug == "" {
		disc := ddDisc(p)
		if !fileExists(disc) {
			return s, fmt.Errorf("your game file for %s is missing, add it again", p.Game)
		}
		setLive("setup", "First run: reading your disc and loading the project's saved work")
		_ = os.RemoveAll(ddHome(p.ID))
		err = ddRun(ctx, p, &res, "setup", "--home", ddHome(p.ID), "--save", baseDir(p.ID), "--game", disc)
		s.Slug = res.Slug
		if err == nil && filepath.Dir(disc) == gameDir(p.ID) {
			_ = os.Remove(disc) // our own copy; the import keeps what it needs
		}
	} else {
		setLive("setup", "Catching up with the project's latest work")
		rejected := []string{}
		stMu.Lock()
		for _, pc := range st.Pieces {
			if pc.Project == p.ID && pc.Status == "tricky" {
				rejected = append(rejected, pc.Function)
			}
		}
		stMu.Unlock()
		reopen := filepath.Join(scDir(p.ID), "reopen.json")
		b, _ := json.Marshal(rejected)
		if err := writeFileAtomic(reopen, b); err != nil {
			return s, err
		}
		err = ddRun(ctx, p, &res, "sync", "--home", ddHome(p.ID), "--slug", s.Slug, "--save", baseDir(p.ID),
			"--sha1", p.SHA1, "--reopen", reopen)
	}
	if err != nil {
		return s, err
	}
	s.Commit, s.InputsSynced = commit, true
	ddRecordTotals(p, res.ddTotals)
	b, _ := json.Marshal(s)
	return s, writeFileAtomic(ddStatePath(p.ID), b)
}

// ddClaimed lists functions that already have an open pull request, so two people never send the same one.
func ddClaimed(p Project) (map[string]bool, error) {
	token, out := getConfig().GitHubToken, map[string]bool{}
	b, err := githubAPI("GET", "repos/"+p.Repo+"/pulls?state=open&per_page=30", nil, token)
	if err != nil {
		return nil, err
	}
	var prs []struct {
		Number int `json:"number"`
	}
	if err := json.Unmarshal(b, &prs); err != nil {
		return nil, err
	}
	for _, pr := range prs {
		for page := 1; page <= 10; page++ {
			b, err := githubAPI("GET", fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100&page=%d", p.Repo, pr.Number, page), nil, token)
			if err != nil {
				return nil, err
			}
			var files []struct {
				Filename string `json:"filename"`
			}
			if err := json.Unmarshal(b, &files); err != nil {
				return nil, err
			}
			for _, f := range files {
				if strings.HasPrefix(f.Filename, "src/") {
					out[strings.TrimSuffix(filepath.Base(f.Filename), ".c")] = true
				}
			}
			if len(files) < 100 {
				break
			}
		}
	}
	return out, nil
}

func ddWorkOnce(ctx context.Context, p Project) error {
	setLive("setup", "Getting build tools ready")
	if err := ddTools(ctx, p); err != nil {
		return err
	}
	s, err := ddPrepare(ctx, p)
	if err != nil {
		return err
	}
	skip, err := ddClaimed(p)
	if err != nil {
		logf("open pull requests could not be read: %v", err)
		skip = map[string]bool{}
	}
	return ddPool(ctx, p, s, skip)
}

// ddCheckScript is all the AI may run: it asks the app to compile attempt.c and prints the answer.
func ddCheckScript(p Project, slot int) (string, error) {
	script := `# DecompQuest check: compiles attempt.c and compares it with the game.
import os, sys, time
folder = os.path.join(os.getcwd(), ".check")
token = str(time.time_ns())
with open(os.path.join(folder, "new"), "w") as f:
    f.write(token)
os.replace(os.path.join(folder, "new"), os.path.join(folder, "request"))
for _ in range(1200):
    time.sleep(0.25)
    try:
        with open(os.path.join(folder, "response")) as f:
            text = f.read()
    except OSError:
        continue
    if text.startswith(token + "\n"):
        print(text.split("\n", 1)[1])
        sys.exit(0)
sys.exit("the check did not answer")
`
	path := filepath.Join(scDir(p.ID), fmt.Sprintf("check-%d.py", slot))
	return path, os.WriteFile(path, []byte(script), 0600)
}

func ddPrompt(p Project, name, check string) string {
	return fmt.Sprintf(`You are helping the %s decompilation project (%s, %s) through DecompQuest.
Goal: write C or C++ for ONE function, %s, that compiles to exactly the original bytes.

Everything you need is in this folder:
- brief.md: the target assembly, the closest earlier attempt or machine draft, and notes from earlier work.
- knowledge.md: compiler quirks that earlier workers proved on this game. Read it before writing code.
- context.h: the shared header the function is compiled with. Read what you need from it; you cannot change it.
- attempt.c: your file. Only this file counts. It is compiled after context.h.

Check your work any time with exactly this command:  python "%s"
It prints the instruction differences and MATCH nn%%.

Rules (the app compiles your file again itself and throws the work away if any is broken):
- Keep the function's exact name. Put any helper declarations in attempt.c.
- No inline assembly, no asm include macros, no #pragma, no fake matches. Write natural, readable code.
- Make one small change at a time. Stop when it matches, or when you are clearly stuck: handing back is fine.

Finally write ONE line to title.txt: an emoji, a space, then a short plain-English description of what
this function does in the game for a non-programmer (max 9 words).
`, p.Game, p.Console, p.Version, name, check)
}

// readSmall returns a short ordinary file the AI wrote.
func readSmall(path string) ([]byte, error) { return readOrdinary(path, 400) }

// ddSource reads the AI's file.
func ddSource(work string) ([]byte, error) {
	return readOrdinary(filepath.Join(work, "attempt.c"), ddSourceLimit)
}

func ddAttempt(ctx context.Context, p Project, s ddState, t ddTarget, slot int) (err error) {
	name, size, segment, work := t.Name, t.Size, t.Unit, ddWorkDir(p.ID, slot)
	key := p.ID + "|" + name + "|" + name
	piece := &Piece{ID: randCode(8), Project: p.ID, Unit: name, Source: "src/" + name + ".c", Function: name, Pretty: name,
		Title: friendlyName(name), Emoji: "🧩", Size: size, Status: "working", Started: time.Now(), Updated: time.Now()}
	withState(func() {
		if total := st.ProjectCode[p.ID]; total > 0 {
			piece.GainPct = float64(size) * 100 / total
		}
		st.Tried[key]++
		reused := false
		for _, old := range st.Pieces {
			if old.Project == p.ID && old.Function == name && old.Status == "tricky" {
				old.Status, old.Note, old.Updated = "working", "", time.Now()
				piece, reused = old, true
				break
			}
		}
		piece.Attempts, piece.Segment, piece.Size = st.Tried[key], segment, size
		piece.Improved, piece.RetryRequested = false, false
		if !reused {
			st.Pieces = append(st.Pieces, piece)
		}
		live.PieceID, live.Log = piece.ID, nil
	})
	defer func() { // however this ends, the function must not stay marked as being worked on
		stMu.Lock()
		stuck := piece.Status == "working"
		stMu.Unlock()
		if stuck {
			finishPiece(piece, "tricky", piece.Match, "The attempt could not be completed. Nothing was accepted.")
		}
	}()
	check, err := ddCheckScript(p, slot)
	if err != nil {
		return err
	}
	c := getConfig()
	stMu.Lock()
	used := st.WeeklyPct
	if st.UsageProvider != c.Provider {
		used = -1
	}
	stMu.Unlock()
	model, why := chooseModel(c, size, piece.Attempts, used)
	withState(func() { piece.Model, piece.ModelReason = model, why })
	setLive("working", "AI is working on: "+piece.Title)
	serve, stopServing := context.WithCancel(ctx)
	served := make(chan struct{})
	go func() { defer close(served); ddServeChecks(serve, p, s.Slug, name, slot) }()
	onLine := func(ln string) { liveLog(summarizeEvent(ln)) }
	session := func(effort, note string) RunResult {
		if c.Provider == "codex" {
			return runCodexConfined(ctx, work, ddPrompt(p, name, check)+note, model, effort, scDir(p.ID), onLine)
		}
		return runAI(ctx, work, ddPrompt(p, name, check)+note, check, model, c.Provider, onLine)
	}
	res := session("high", "")
	defer func() { stopServing(); <-served }()
	noteUsage(c, piece, res)
	if b, err := readSmall(filepath.Join(work, "title.txt")); err == nil {
		parts := strings.SplitN(strings.TrimSpace(strings.Split(string(b), "\n")[0]), " ", 2)
		if len(parts) == 2 && len(parts[0]) <= 8 && len(parts[1]) <= 90 {
			withState(func() { piece.Emoji, piece.Title = parts[0], parts[1] })
		}
	}
	if ctx.Err() != nil || res.LimitHit {
		note := "Paused before it finished"
		if res.LimitHit {
			note = "Ran out of AI usage mid-way; will retry"
		}
		withState(func() { st.Tried[key]-- })
		finishPiece(piece, "tricky", piece.Match, note)
		return nil
	}
	if res.Err != nil {
		withState(func() { st.Tried[key]--; piece.Attempts = st.Tried[key] })
		finishPiece(piece, "tricky", piece.Match, "The AI session failed before verification. No work from this attempt was accepted.")
		// One failed session among many is normal; the pool stops after several in a row.
		return fmt.Errorf("the AI session failed. Check sign-in and model access in Settings: %s", tail(res.Text, 200))
	}

	setLive("verifying", "Double-checking the AI's work")
	source, err := ddSource(work)
	if err != nil || len(strings.TrimSpace(string(source))) == 0 {
		finishPiece(piece, "tricky", 0, "The AI didn't change anything")
		if recordEmptySession(true) {
			stopShift("Many sessions in a row returned no code. Paused to protect your usage.")
		}
		return ddRun(ctx, p, &struct{}{}, "give-up", "--home", ddHome(p.ID), "--slug", s.Slug, "--name", name, "--agent", ddAgent(slot))
	}
	recordEmptySession(false)
	// Judge a private copy, so nothing can change it between the check and the hand-in.

	stage := filepath.Join(projDir(p.ID), "stage", name+".c")
	_ = os.Remove(stage)
	if err := os.MkdirAll(filepath.Dir(stage), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(stage, source, 0644); err != nil {
		return err
	}
	target := []string{"--home", ddHome(p.ID), "--slug", s.Slug, "--name", name, "--source", stage}
	agent := []string{"--agent", ddAgent(slot)}
	var v struct {
		Matched bool    `json:"matched"`
		Percent float64 `json:"percent"`
		Report  string  `json:"report"`
	}
	if err := ddRun(ctx, p, &v, append([]string{"verify"}, target...)...); err != nil {
		finishPiece(piece, "tricky", 0, "The check could not run. Nothing was accepted.")
		return err
	}
	// Close but not there: one more session with more thought, keeping whichever file scores higher.
	if c.Provider == "codex" && !v.Matched && v.Percent >= ddNearMiss && ctx.Err() == nil && canWork() == "" {
		setLive("working", "AI is taking a second, harder look at: "+piece.Title)
		second := session("xhigh", fmt.Sprintf("\nAn earlier worker got this to %s; attempt.c holds that file. Keep a copy, work out why the remaining instructions differ, and improve on it.\n", pctText(v.Percent)))
		noteUsage(c, piece, second)
		if better, err := ddSource(work); err == nil && second.Err == nil && !bytes.Equal(better, source) {
			first := v
			if err := os.WriteFile(stage, better, 0644); err != nil {
				return err
			}
			if err := ddRun(ctx, p, &v, append([]string{"verify"}, target...)...); err != nil || v.Percent <= first.Percent {
				v = first
				if err := os.WriteFile(stage, source, 0644); err != nil {
					return err
				}
			}
		}
	}
	var rec struct {
		Done bool `json:"done"`
		ddTotals
	}
	if v.Percent > 0 { // keeps the closest attempt for next time, and marks a match as done
		if err := ddRun(ctx, p, &rec, append(append([]string{"accept"}, target...), agent...)...); err != nil {
			finishPiece(piece, "tricky", v.Percent, "The result could not be saved. Nothing was accepted.")
			return err
		}
	}
	if !v.Matched {
		if v.Percent > piece.BestMatch {
			withState(func() { piece.Improved, piece.BestMatch = true, v.Percent })
		}
		finishPiece(piece, "tricky", v.Percent, fmt.Sprintf("Got to %s; the AI tried and handed it back", pctText(v.Percent)))
		return ddRun(ctx, p, &struct{}{}, "give-up", "--home", ddHome(p.ID), "--slug", s.Slug, "--name", name, "--agent", ddAgent(slot))
	}
	ddRecordTotals(p, rec.ddTotals)
	var dels []string
	if best := "best/" + name + ".c"; fileExists(filepath.Join(baseDir(p.ID), filepath.FromSlash(best))) {
		dels = append(dels, best)
	}
	saveAccepted(p.ID, map[string]string{"src/" + name + ".c": stage}, dels)
	finishPiece(piece, "ready", 100, "Perfect match, ready to hand in")
	go sendStats()
	return nil
}

// ddOverlayNote warns reviewers about functions in an overlay that loads over the main program.
func ddOverlayNote(pieces []*Piece) string {
	var names []string
	for _, pc := range pieces {
		if strings.HasPrefix(pc.Segment, "ovl_") {
			names = append(names, "`"+pc.Function+"`")
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "\n\n**Note on overlay functions:** " + strings.Join(names, ", ") + " are in the `ovl_ntgui2` overlay, which loads at the same addresses as the main program. `tools/verify_functions.py` compares names without an `ovl_` prefix against the main program's bytes, so it reports these as mismatches. They match the overlay's bytes, which is what decompdecomp compares."
}

// Only successful hand-in checks are kept, in memory under handMu. Keep one hash per
// function for the current upstream head and local import of each project.
type ddVerificationCache struct {
	head, home, repo string
	state            ddState
	hashes           map[string][sha256.Size]byte
}

var ddVerifications = map[string]ddVerificationCache{}

func ddSnapshot(id string, pieces []*Piece) (map[*Piece]string, map[string]bool, error) {
	acceptedMu.Lock()
	defer acceptedMu.Unlock()
	sources := make(map[*Piece]string, len(pieces))
	for _, pc := range pieces {
		data, err := readOrdinary(filepath.Join(acceptedDir(id), filepath.FromSlash(pc.Source)), ddSourceLimit)
		if err != nil {
			return nil, nil, err
		}
		sources[pc] = string(data)
	}
	return sources, readDeleted(id), nil
}

// Compile a private copy of the exact bytes hashed and included in the submission.
func ddVerifyCopy(dir, name, source string, verify func(name, path string) (bool, error)) (matched bool, err error) {
	f, err := os.CreateTemp(dir, ".hand-in-*.c")
	if err != nil {
		return false, err
	}
	defer func() {
		if removeErr := os.Remove(f.Name()); err == nil {
			err = removeErr
		}
	}()
	_, err = f.WriteString(source)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	return verify(name, f.Name())
}

func ddVerifyBatch(p Project, s ddState, head string, pieces []*Piece, budget int64, verify func(name, path string) (bool, error)) (map[*Piece]string, map[string]bool, error) {
	sources, deleted, err := ddSnapshot(p.ID, pieces)
	if err != nil {
		return nil, nil, err
	}
	cache := ddVerifications[p.ID]
	if cache.head != head || cache.home != ddHome(p.ID) || cache.repo != p.Repo || cache.state != s {
		cache = ddVerificationCache{
			head: head, home: ddHome(p.ID), repo: p.Repo, state: s,
			hashes: make(map[string][sha256.Size]byte),
		}
		ddVerifications[p.ID] = cache
	}
	for _, pc := range pieces {
		hash := sha256.Sum256([]byte(sources[pc]))
		if prior, ok := cache.hashes[pc.Function]; ok && prior == hash {
			continue
		}
		delete(cache.hashes, pc.Function)
		if int64(len(sources[pc])) > budget {
			return nil, nil, fmt.Errorf("the verification copy exceeds your disk limit. Nothing was sent. Free space and try again")
		}
		matched, err := ddVerifyCopy(projDir(p.ID), pc.Function, sources[pc], verify)
		if err != nil {
			return nil, nil, err
		}
		if !matched {
			if err := ddRequestRefresh(p.ID); err != nil {
				return nil, nil, err
			}
			withState(func() {
				pc.Status, pc.Note, pc.Updated = "tricky", "No longer matches the project's latest code. Not sent. Start a new shift to refresh and retry.", time.Now()
			})
			delete(sources, pc)
			continue
		}
		cache.hashes[pc.Function] = hash
	}
	return sources, deleted, nil
}

// Invalidate the download marker, leaving the active pool's files and database intact.
func ddRequestRefresh(id string) error {
	if err := os.Remove(manifestPath(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Stage only the pinned manifest and its headers. Workers keep using their own
// import. A restored header must be checked and sent from the same historical copy.
func ddStageSave(ctx context.Context, p Project, head, save string, files map[string]*string, budget int64) (string, error) {
	fetch := func(ref, path string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://raw.githubusercontent.com/"+p.Repo+"/"+ref+"/"+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "SpareCycles")
		resp, err := httpc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("could not check %s: %s", path, resp.Status)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, budget+1))
		if err != nil {
			return nil, err
		}
		budget -= int64(len(data))
		if budget < 0 {
			return nil, fmt.Errorf("the project save is too large to check safely. Nothing was sent. Check the work folder's disk limit and free space")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return data, os.WriteFile(filepath.Join(save, path), data, 0600)
	}
	b, err := fetch(head, "decompdecomp.json")
	if err != nil {
		return "", err
	}
	headers, err := ddHeaders(b)
	if err != nil {
		return "", err
	}
	if err := os.Mkdir(filepath.Join(save, "include"), 0700); err != nil {
		return "", err
	}
	seen := map[string]bool{}
	note := ""
	for _, name := range headers {
		if seen[name] {
			continue
		}
		seen[name] = true
		ref := head
		if from, err := readOrdinary(filepath.Join(projDir(p.ID), "restored-"+name), 40); err == nil && ddCommit.Match(from) {
			// Only when the newest code still lacks it.
			if _, err := githubAPI("GET", "repos/"+p.Repo+"/contents/include/"+name+"?ref="+head, nil, getConfig().GitHubToken); err != nil {
				if !strings.HasPrefix(err.Error(), "GitHub 404 ") {
					return "", err
				}
				ref = string(from)
			}
		}
		header, err := fetch(ref, "include/"+name)
		if err != nil {
			return "", err
		}
		if ref != head {
			text := string(header)
			files["include/"+name] = &text
			note += fmt.Sprintf("\n**Also restores `include/%s`**, copied unchanged from %s. The latest commit on `%s` removed it, and without it neither decompdecomp nor `tools/verify_functions.py` can compile any function. The new matches were checked with it. That commit also removed many `src/` files; this pull request does not touch those.\n", name, ref, p.Branch)
		}
	}
	return note, nil
}

// ddSubmission builds the pull request on the project's newest code: the matched files, the removed
// attempts and decompdecomp.json with those functions credited.
func ddSubmission(ctx context.Context, p Project, ready []*Piece) (ghpr.Submission, []*Piece, error) {
	if err := ddTools(ctx, p); err != nil {
		return ghpr.Submission{}, nil, err
	}
	return ddBuildSubmission(ctx, p, ready, importBudget, ddRun)
}

// Keep updating an open branch created by older versions with a commit suffix.
// Never use a branch supplied by another contributor or an unrelated PR.
func ddBranch(p Project, who, previous string) (string, error) {
	branch := "decompquest/" + branchSafe(who)
	if previous == "" {
		return branch, nil
	}
	number, ok := strings.CutPrefix(previous, "https://github.com/"+p.Repo+"/pull/")
	if !ok || !regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(number) {
		return "", fmt.Errorf("could not identify the previous pull request. Nothing was sent. Check its link on GitHub")
	}
	b, err := githubAPI("GET", "repos/"+p.Repo+"/pulls/"+number, nil, getConfig().GitHubToken)
	if err != nil {
		return "", err
	}
	var pr struct {
		State string
		Head  struct{ Label string }
	}
	if err := json.Unmarshal(b, &pr); err != nil {
		return "", err
	}
	owner, ref, ok := strings.Cut(pr.Head.Label, ":")
	if pr.State != "open" || !ok || !strings.EqualFold(owner, who) ||
		!regexp.MustCompile("^"+regexp.QuoteMeta(branch)+"(-[a-f0-9]{8})?$").MatchString(ref) {
		return "", fmt.Errorf("the previous pull request changed. Nothing was sent. Check its status and branch on GitHub")
	}
	return ref, nil
}

func ddBuildSubmission(ctx context.Context, p Project, ready []*Piece, available func(string) int64, run func(context.Context, Project, any, ...string) error) (ghpr.Submission, []*Piece, error) {
	var sub ghpr.Submission
	s := ddLoadState(p.ID)
	if s.Slug == "" {
		return sub, nil, fmt.Errorf("the project has not been imported")
	}
	token := getConfig().GitHubToken
	b, err := githubAPI("GET", "repos/"+p.Repo+"/commits/"+p.Branch, nil, token)
	if err != nil {
		return sub, nil, err
	}
	var head struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(b, &head); err != nil || !ddCommit.MatchString(head.SHA) {
		return sub, nil, fmt.Errorf("could not read the project's latest version")
	}
	if head.SHA != s.Commit {
		if err := ddRequestRefresh(p.ID); err != nil {
			return sub, nil, err
		}
	}
	save, err := os.MkdirTemp(projDir(p.ID), ".hand-in-")
	if err != nil {
		return sub, nil, err
	}
	defer os.RemoveAll(save)
	upstream := filepath.Join(save, "decompdecomp.json")
	files := map[string]*string{}
	budget := available(save)
	headerNote, err := ddStageSave(ctx, p, head.SHA, save, files, min(budget, 128<<20))
	if err != nil {
		return sub, nil, err
	}
	// One private source at a time, then names and the generated manifest coexist with the save.
	staged, err := importWorkSize(save)
	if err != nil {
		return sub, nil, err
	}
	budget = min(budget-staged, available(save))
	// Restorations are additions to the upstream commit, so pin their contents too.
	inputs := head.SHA
	if len(files) != 0 {
		restored, _ := json.Marshal(files)
		inputs += fmt.Sprintf("-%x", sha256.Sum256(restored))
	}
	// Pieces already in our open pull request stay in the file we rewrite.
	all := append([]*Piece(nil), ready...)
	var previous string
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Project == p.ID && pc.Status == "sent" {
			previous = pc.PRURL
			all = append(all, pc)
		}
	}
	stMu.Unlock()
	who := getConfig().GitHubUser
	if who == "" {
		who = branchSafe(getConfig().Nickname)
	}
	branch, err := ddBranch(p, who, previous)
	if err != nil {
		return sub, nil, err
	}
	sizes := make(map[string]int, len(all))
	for _, pc := range all {
		sizes[pc.Function] = pc.Size
	}
	sources, deleted, err := ddVerifyBatch(p, s, inputs, all, budget, func(name, path string) (bool, error) {
		var v struct {
			Matched bool `json:"matched"`
		}
		err := run(ctx, p, &v, "verify-save", "--home", ddHome(p.ID), "--slug", s.Slug, "--name", name,
			"--size", fmt.Sprint(sizes[name]), "--source", path, "--save", save, "--sha1", p.SHA1)
		return v.Matched, err
	})
	if err != nil {
		return sub, nil, err
	}
	names := map[string]int{}
	for pc := range sources {
		names[pc.Function] = pc.Size
	}
	nb, _ := json.Marshal(names)
	budget = min(budget, available(save)) - int64(len(nb))
	if budget <= 0 {
		return sub, nil, fmt.Errorf("the hand-in files exceed your disk limit. Nothing was sent. Free space and try again")
	}
	namesFile, out := filepath.Join(save, "names.json"), filepath.Join(save, "updated.json")
	if err := os.WriteFile(namesFile, nb, 0600); err != nil {
		return sub, nil, err
	}
	var res struct {
		Names []string `json:"names"`
	}
	if err := run(ctx, p, &res, "manifest", "--manifest", upstream, "--names", namesFile, "--out", out, "--who", who, "--budget", fmt.Sprint(budget)); err != nil {
		return sub, nil, err
	}
	wanted := map[string]bool{}
	for _, n := range res.Names {
		wanted[n] = true
	}
	var sending []*Piece
	for _, pc := range all {
		text, verified := sources[pc]
		if !verified {
			continue
		}
		if !wanted[pc.Function] {
			withState(func() {
				pc.Status, pc.Note, pc.Updated = "declined", "Somebody else matched it first", time.Now()
			})
			continue
		}
		files[pc.Source] = &text
		if deleted["best/"+pc.Function+".c"] {
			files["best/"+pc.Function+".c"] = nil
		}
		sending = append(sending, pc)
	}
	if len(sending) == 0 {
		return sub, nil, fmt.Errorf("nothing new to hand in")
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return sub, nil, err
	}
	text := string(data)
	files["decompdecomp.json"] = &text
	var lines []string
	for _, pc := range sending {
		lines = append(lines, fmt.Sprintf("- `%s` (%d bytes)", pc.Function, pc.Size))
	}
	c := getConfig()
	body := fmt.Sprintf(`Matched %d function(s), contributed via [DecompQuest](%s) (AI-assisted, %s).

%s

**Files:** for each one, `+"`src/<function>.c`"+` is added, its old `+"`best/<function>.c`"+` is removed if there was one, and
`+"`decompdecomp.json`"+` says `+"`matched_by: \"%s\"`"+`.
%s
**Checked before sending:** each file was compiled with the save's compiler settings and compared byte for byte
with my own copy of the game by decompdecomp's judge (%s). No inline assembly or pragmas. Game behaviour was not
tested. %s
Happy to have this closed if it doesn't fit the project.`, len(sending), projectHome, providerLabel(c), strings.Join(lines, "\n"), who, headerNote, ddRevision[:7], ddOverlayNote(sending))
	sub = ghpr.Submission{
		Upstream: p.Repo, BaseBranch: p.Branch, BaseCommit: head.SHA,
		Branch: branch, Files: files,
		Title:   fmt.Sprintf("Match %d function(s) via DecompQuest", len(sending)),
		Body:    body,
		Message: fmt.Sprintf("Match %d function(s)\n\nContributed via DecompQuest (AI-assisted).", len(sending)),
		Refresh: true,
	}
	return sub, sending, nil
}
