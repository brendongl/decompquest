package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Piece = one function the AI worked on, shown on the dashboard in plain words.
type Piece struct {
	Segment        string    `json:"segment,omitempty"` // overlay the function is in, for hand-in notes
	ID             string    `json:"id"`
	Project        string    `json:"project"`
	Unit           string    `json:"unit"`
	Source         string    `json:"source"`
	Function       string    `json:"function"`
	Pretty         string    `json:"pretty"`
	Title          string    `json:"title"` // ELI5
	Emoji          string    `json:"emoji"`
	Size           int       `json:"size"`
	StartMatch     float64   `json:"startMatch"`
	BestMatch      float64   `json:"bestMatch,omitempty"`
	Improved       bool      `json:"improved,omitempty"`
	RetryRequested bool      `json:"retryRequested,omitempty"`
	Match          float64   `json:"match"`
	GainPct        float64   `json:"gainPct"` // % of the whole game this piece is worth
	Status         string    `json:"status"`  // working | ready | sent | accepted | tricky | declined
	Attempts       int       `json:"attempts"`
	Note           string    `json:"note"`
	PRURL          string    `json:"prUrl,omitempty"`
	Started        time.Time `json:"started"`
	Updated        time.Time `json:"updated"`
	CostUSD        float64   `json:"costUsd"`
	Model          string    `json:"model,omitempty"`
	ModelReason    string    `json:"modelReason,omitempty"`
}

type State struct {
	BuildSeconds  map[string]float64 `json:"buildSeconds,omitempty"`
	EmptySessions int                `json:"emptySessions"`
	Pieces        []*Piece           `json:"pieces"`
	WeeklyPct     float64            `json:"weeklyPct"` // last seen, -1 unknown
	UsageAt       time.Time          `json:"usageAt"`
	UsageProvider string             `json:"usageProvider"`
	ResetAt       time.Time          `json:"resetAt"`
	LimitUntil    time.Time          `json:"limitUntil"`
	LimitProvider string             `json:"limitProvider"`
	SpendWeek     float64            `json:"spendWeek"`
	SpendSince    time.Time          `json:"spendSince"`
	ShiftStart    time.Time          `json:"shiftStart"`
	ShiftEnd      time.Time          `json:"shiftEnd"` // zero = no timer
	Tried         map[string]int     `json:"tried"`    // project|unit|fn -> attempts
	ProjectPct    map[string]float64 `json:"projectPct"`
	ProjectCode   map[string]float64 `json:"projectCode"`
}

type LiveWorker struct {
	PieceID string    `json:"pieceId"`
	Mode    string    `json:"mode"`
	Reason  string    `json:"reason"`
	Since   time.Time `json:"since"`
	Log     []string  `json:"log,omitempty"`
}

type Live struct {
	BuildStage    string        `json:"buildStage,omitempty"`
	BuildStarted  time.Time     `json:"buildStarted,omitempty"`
	BuildEstimate float64       `json:"buildEstimate,omitempty"`
	Mode          string        `json:"mode"` // off | waiting | setup | working | verifying
	Reason        string        `json:"reason"`
	Project       string        `json:"project"`
	PieceID       string        `json:"pieceId"`
	Since         time.Time     `json:"since"`
	CPU           float64       `json:"cpu"`
	RAMBytes      int64         `json:"ramBytes"`
	DiskUsed      int64         `json:"diskUsed"`
	DiskFree      int           `json:"diskFree"`
	Log           []string      `json:"log"`
	PoolLog       []string      `json:"poolLog,omitempty"`
	PoolSize      int           `json:"poolSize,omitempty"`
	Workers       []*LiveWorker `json:"workers,omitempty"`
}

var (
	stMu      sync.Mutex
	st        State
	live      Live
	shCtx     context.Context
	shCancel  context.CancelFunc
	aiCancel  context.CancelFunc
	shiftWake = make(chan struct{}, 1)
)

func loadState() {
	stMu.Lock()
	defer stMu.Unlock()
	st = State{WeeklyPct: -1, Tried: map[string]int{}, ProjectPct: map[string]float64{}, ProjectCode: map[string]float64{}}
	if b, err := os.ReadFile(filepath.Join(dataDir, "state.json")); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Tried == nil {
		st.Tried = map[string]int{}
	}
	if st.ProjectPct == nil {
		st.ProjectPct = map[string]float64{}
	}
	if st.ProjectCode == nil {
		st.ProjectCode = map[string]float64{}
	}
	for _, p := range st.Pieces {
		if p.Status == "working" {
			p.Status, p.Note = "tricky", "Interrupted; will retry later"
		}
	}
	live = Live{Mode: "off"}
}

func saveStateLocked() {
	b, _ := json.MarshalIndent(st, "", " ")
	tmp := filepath.Join(dataDir, "state.json.tmp")
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(dataDir, "state.json"))
	}
}

func withState(f func()) {
	stMu.Lock()
	defer stMu.Unlock()
	f()
	saveStateLocked()
}

func setLive(mode, reason string) {
	stMu.Lock()
	if live.Mode != mode || live.Reason != reason {
		live.Since = time.Now()
	}
	live.Mode, live.Reason = mode, reason
	stMu.Unlock()
}

func liveLog(s string) {
	stMu.Lock()
	defer stMu.Unlock()
	liveLogLocked(s)
}

func liveLogLocked(s string) {
	if live.PoolSize > 1 || len(live.Workers) > 1 {
		live.PoolLog = appendLog(live.PoolLog, s)
		return
	}
	if len(live.Workers) == 1 {
		w := live.Workers[0]
		w.Log = appendLog(w.Log, s)
		return
	}
	live.Log = appendLog(live.Log, s)
}

func appendLog(lines []string, s string) []string {
	for _, ln := range strings.Split(strings.TrimSpace(s), "\n") {
		if ln = strings.TrimSpace(ln); ln != "" {
			lines = append(lines, ln)
		}
	}
	if len(lines) > 60 {
		lines = lines[len(lines)-60:]
	}
	return lines
}

func startWorkerLocked(pc *Piece) *LiveWorker {
	w := &LiveWorker{PieceID: pc.ID, Mode: "working", Reason: "AI is working on: " + pc.Title, Since: time.Now()}
	live.Workers = append(live.Workers, w)
	return w
}

func (w *LiveWorker) setStatus(mode, reason string) {
	stMu.Lock()
	defer stMu.Unlock()
	w.Mode, w.Reason, w.Since = mode, reason, time.Now()
}

func (w *LiveWorker) log(s string) {
	stMu.Lock()
	defer stMu.Unlock()
	w.Log = appendLog(w.Log, s)
}

// Keep the pool's waiting state separate from the attempts still running.
// The oldest active attempt supplies the legacy single-piece fields.
func liveSnapshotLocked(includeLogs bool) Live {
	lv := live
	copyLog := func(lines []string) []string {
		if !includeLogs {
			return nil
		}
		return slices.Clone(lines)
	}
	lv.PoolLog = copyLog(live.PoolLog)
	if len(live.Workers) == 0 {
		lv.Log = copyLog(live.Log)
		return lv
	}
	lv.Workers = make([]*LiveWorker, len(live.Workers))
	for i, worker := range live.Workers {
		w := *worker
		w.Log = copyLog(worker.Log)
		lv.Workers[i] = &w
	}
	first := lv.Workers[0]
	lv.PieceID, lv.Log = first.PieceID, first.Log
	if lv.Mode != "off" {
		lv.Mode, lv.Reason, lv.Since = first.Mode, first.Reason, first.Since
		if n := len(lv.Workers); n > 1 {
			lv.Mode, lv.Reason = "working", fmt.Sprintf("Working on %d functions", n)
		}
	}
	return lv
}

// ---------- shift control ----------

func startShift(hours float64) {
	if !beginUpdateActivity() {
		return
	}
	defer endUpdateActivity()
	withConfig(func(c *Config) { c.ShiftActive = true; c.ShiftHours = hours })
	withState(func() {
		st.EmptySessions = 0
		live.PoolLog = nil
		st.ShiftStart = time.Now()
		st.ShiftEnd = time.Time{}
		if hours > 0 {
			st.ShiftEnd = time.Now().Add(time.Duration(hours * float64(time.Hour)))
		}
	})
	logf("shift started (%v h)", hours)
	select {
	case shiftWake <- struct{}{}:
	default:
	}
}

func stopShift(reason string) {
	withConfig(func(c *Config) { c.ShiftActive = false })
	stMu.Lock()
	st.ShiftEnd = time.Time{}
	if shCancel != nil {
		shCancel()
	}
	stMu.Unlock()
	setLive("off", reason)
	logf("shift stopped: %s", reason)
}

// ---------- the main loop ----------

func scheduler() {
	for {
		tick()
		select {
		case <-shiftWake:
		case <-time.After(15 * time.Second):
		}
	}
}

// Scheduling and running sessions must honor the same provider and reset window.
func usageReasonLocked(c Config) string {
	if (st.LimitProvider == "" || st.LimitProvider == c.Provider) && time.Now().Before(st.LimitUntil) {
		return "Out of AI usage until " + st.LimitUntil.Format("Mon 15:04")
	}
	if c.Provider != "api" && (st.UsageProvider == "" || st.UsageProvider == c.Provider) &&
		st.WeeklyPct >= 0 && st.WeeklyPct >= float64(100-c.ReservePct) && (st.ResetAt.IsZero() || time.Now().Before(st.ResetAt)) {
		return fmt.Sprintf("Keeping your last %d%% for you until the weekly reset", c.ReservePct)
	}
	return ""
}

// Stop dispatch and outstanding AI sessions immediately, without discarding
// the completed session's candidate before local verification.
func checkPoolUsageLocked() {
	if aiCancel == nil {
		return
	}
	if reason := usageReasonLocked(getConfig()); reason != "" {
		liveLogLocked("Stopping: " + reason)
		aiCancel()
		aiCancel = nil
	}
}

// canWork decides whether the AI may run right now. Returns "" when OK, else a plain reason.
func canWork() string {
	c := getConfig()
	if !c.SetupDone {
		return "Finish setup first"
	}
	if !c.ShiftActive {
		return "Shift is off"
	}
	if c.Provider == "api" && !validSpendingCap(c.MoneyCap) {
		return "Set a positive weekly spending cap in Settings before starting API work"
	}
	stMu.Lock()
	end, spend, usage := st.ShiftEnd, st.SpendWeek, usageReasonLocked(c)
	stMu.Unlock()
	if !end.IsZero() && time.Now().After(end) {
		go stopShift("Shift timer finished")
		return "Shift timer finished"
	}
	if usage != "" {
		return usage
	}
	if c.Provider == "api" && c.MoneyCap > 0 && spend >= c.MoneyCap {
		return fmt.Sprintf("Spent this week's $%.2f cap", c.MoneyCap)
	}
	if free := freeGBAt(c.WorkDir); free >= 0 && free < 5 {
		return "Drive almost full, paused"
	}
	if used := workDirSize() >> 30; c.DiskGB > 0 && int(used) >= c.DiskGB {
		return fmt.Sprintf("Reached your %d GB disk limit", c.DiskGB)
	}
	return ""
}

// Recheck AI eligibility after a long build, before starting the session.
func stopReason() string {
	c := getConfig()
	if reason := shiftStopReason(c); reason != "" {
		return reason
	}
	stMu.Lock()
	defer stMu.Unlock()
	return usageReasonLocked(c)
}

// These limits also interrupt local verification and saving.
func shiftStopReason(c Config) string {
	if !c.ShiftActive {
		return "Shift is off"
	}
	if c.Provider == "api" && !validSpendingCap(c.MoneyCap) {
		return "Set a positive weekly spending cap in Settings before continuing API work"
	}
	stMu.Lock()
	end, spend := st.ShiftEnd, st.SpendWeek
	stMu.Unlock()
	if !end.IsZero() && time.Now().After(end) {
		go stopShift("Shift timer finished")
		return "Shift timer finished"
	}
	if c.Provider == "api" && c.MoneyCap > 0 && spend >= c.MoneyCap {
		return "Money cap reached"
	}
	if free := freeGBAt(c.WorkDir); free >= 0 && free < 3 {
		return "Drive almost full, paused"
	}
	return ""
}

func watchdogCheck(cancel context.CancelFunc) bool {
	if reason := shiftStopReason(getConfig()); reason != "" {
		liveLog("Stopping: " + reason)
		cancel()
		return true
	}
	stMu.Lock()
	checkPoolUsageLocked()
	stMu.Unlock()
	return false
}

func tick() {
	for _, p := range allProjects() {
		maybeHandIn(p)
	}
	// spend window resets weekly
	withState(func() {
		if time.Since(st.SpendSince) > 7*24*time.Hour {
			st.SpendWeek, st.SpendSince = 0, time.Now()
		}
	})
	if reason := canWork(); reason != "" {
		if getConfig().ShiftActive {
			setLive("waiting", reason)
		} else {
			setLive("off", reason)
		}
		return
	}
	c := getConfig()
	var p Project
	found := false
	for _, ch := range c.Projects {
		if ch.Enabled && ch.GameOK {
			if pp, ok := projectByID(ch.ID); ok && projectAvailable(pp) {
				p, found = pp, true
				break
			}
		}
	}
	if !found {
		setLive("waiting", "Pick a game and add your copy of it")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	stMu.Lock()
	shCtx, shCancel = ctx, cancel
	live.Project = p.ID
	stMu.Unlock()
	defer cancel()
	if !getConfig().ShiftActive { // paused between the check above and now
		return
	}
	go func() { // watchdog: stop mid-attempt when a limit is hit
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
				if watchdogCheck(cancel) {
					return
				}
			}
		}
	}()
	if !beginUpdateActivity() {
		return
	}
	defer endUpdateActivity()
	work := workOnce
	if isDD(p) {
		work = ddWorkOnce
	}
	if err := work(ctx, p); err != nil {
		liveLog("Problem: " + err.Error())
		logf("work error: %v", err)
		setLive("waiting", "DecompQuest could not finish this piece. Nothing was handed in. It will try again in one minute. You do not need to do anything unless this message keeps returning.")
		time.Sleep(60 * time.Second)
	}
}

func finishPiece(pc *Piece, status string, match float64, note string) {
	withState(func() {
		pc.Status, pc.Match, pc.Note, pc.Updated = status, match, note, time.Now()
		if live.PieceID == pc.ID {
			live.PieceID = ""
		}
		for i, w := range live.Workers {
			if w.PieceID == pc.ID {
				live.Workers = slices.Delete(live.Workers, i, i+1)
				if len(live.Workers) == 0 {
					live.Log = w.Log
				}
				break
			}
		}
	})
}

// ---------- verification: the app's own check, never the AI's word ----------

func isCSource(rel string) bool {
	for _, e := range []string{".c", ".cp", ".cpp", ".cc", ".h", ".hpp", ".inc"} {
		if strings.HasSuffix(rel, e) {
			return true
		}
	}
	return false
}

func countIn(path string, re *regexp.Regexp) int {
	b, _ := os.ReadFile(path)
	return len(re.FindAllIndex(b, -1))
}

// ---------- copies used to undo a failed attempt ----------

// ---------- prompt + helpers for the AI ----------

func readTitle(src string) (string, string) {
	b, err := os.ReadFile(filepath.Join(src, ".sparecycles", "title.txt"))
	if err != nil {
		return "", ""
	}
	s := strings.TrimSpace(strings.Split(string(b), "\n")[0])
	if s == "" {
		return "", ""
	}
	if len(s) > 90 {
		s = s[:90]
	}
	parts := strings.SplitN(s, " ", 2)
	if len(parts) == 2 && len(parts[0]) <= 8 && !isWordy(parts[0]) {
		return parts[1], parts[0]
	}
	return s, "🧩"
}

func isWordy(s string) bool {
	for _, r := range s {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// friendlyName turns "play__10JASChannelFv" / "JASChannel::play()" into "JASChannel play".
func friendlyName(pretty string) string {
	s := pretty
	if i := strings.Index(s, "("); i > 0 {
		s = s[:i]
	}
	s = strings.ReplaceAll(s, "::", " ")
	s = strings.ReplaceAll(s, "_", " ")
	if len(s) > 60 {
		s = s[:60]
	}
	return "Working out " + strings.TrimSpace(s)
}

// summarizeEvent turns one JSON event line from any provider into a short readable log line.
func summarizeEvent(ln string) string {
	var m map[string]any
	if json.Unmarshal([]byte(ln), &m) != nil {
		return ""
	}
	if msg, ok := m["message"].(map[string]any); ok {
		if cs, ok := msg["content"].([]any); ok {
			for _, c := range cs {
				if cm, ok := c.(map[string]any); ok {
					if cm["type"] == "tool_use" {
						in, _ := json.Marshal(cm["input"])
						return fmt.Sprintf("→ %v %s", cm["name"], tail(string(in), 100))
					}
					if cm["type"] == "text" {
						return tail(fmt.Sprint(cm["text"]), 160)
					}
				}
			}
		}
	}
	if it, ok := m["item"].(map[string]any); ok {
		if s, ok := it["command"].(string); ok {
			return "→ " + tail(s, 120)
		}
		if s, ok := it["text"].(string); ok {
			return tail(s, 160)
		}
	}
	return ""
}

// claimedSources: files someone else has an open issue/PR about (we never take over claimed work).
func claimedSources(p Project) map[string]bool {
	out := map[string]bool{}
	b, err := githubAPI("GET", "repos/"+p.Repo+"/issues?state=open&per_page=100", nil, getConfig().GitHubToken)
	if err != nil {
		return out
	}
	var is []struct {
		Title string `json:"title"`
		User  struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	_ = json.Unmarshal(b, &is)
	me := getConfig().GitHubUser
	for _, i := range is {
		if me != "" && i.User.Login == me {
			continue
		}
		for _, w := range strings.FieldsFunc(i.Title, func(r rune) bool { return r == ' ' || r == ':' || r == ',' || r == '`' }) {
			if strings.Contains(w, ".c") || strings.Contains(w, "/") {
				out[filepath.Base(w)] = true
				out[strings.TrimSuffix(filepath.Base(w), filepath.Ext(w))+".cpp"] = true
				out[strings.TrimSuffix(filepath.Base(w), filepath.Ext(w))+".c"] = true
			}
		}
	}
	return out
}

// pctText never rounds an unfinished match up to 100%.
func pctText(m float64) string {
	if m >= 100 {
		return "100%"
	}
	if m >= 99 {
		return fmt.Sprintf("%.2f%%", math.Floor(m*100)/100)
	}
	return fmt.Sprintf("%.0f%%", math.Floor(m))
}
