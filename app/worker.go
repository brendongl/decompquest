package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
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
	Blocked        bool      `json:"blocked,omitempty"` // the AI service declined it on policy grounds: never sent again
	Match          float64   `json:"match"`
	GainPct        float64   `json:"gainPct"` // % of the whole game this piece is worth
	Status         string    `json:"status"`  // working | ready | sent | accepted | tricky | declined
	Attempts       int       `json:"attempts"`
	Note           string    `json:"note"`
	PRURL          string    `json:"prUrl,omitempty"`
	Branch         string    `json:"branch,omitempty"` // branch it was sent on; see handin.go
	Blob           string    `json:"blob,omitempty"`   // git name of the file content that was sent
	Review         string    `json:"review,omitempty"` // "changes" when the team asked for changes
	SentAt         time.Time `json:"sentAt"`
	ClosedAt       time.Time `json:"closedAt"`
	Settled        bool      `json:"settled,omitempty"` // checked for another computer sending at the same moment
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
	Pace          paceBase           `json:"pace"` // starting point of wait mode
	SpendWeek     float64            `json:"spendWeek"`
	SpendSince    time.Time          `json:"spendSince"`
	ShiftStart    time.Time          `json:"shiftStart"`
	ShiftEnd      time.Time          `json:"shiftEnd"` // zero = no timer
	Tried         map[string]int     `json:"tried"`    // project|unit|fn -> attempts
	ProjectPct    map[string]float64 `json:"projectPct"`
	ProjectCode   map[string]float64 `json:"projectCode"`
}

type Live struct {
	BuildStage    string    `json:"buildStage,omitempty"`
	BuildStarted  time.Time `json:"buildStarted,omitempty"`
	BuildEstimate float64   `json:"buildEstimate,omitempty"`
	Mode          string    `json:"mode"` // off | waiting | setup | working | verifying
	Reason        string    `json:"reason"`
	Project       string    `json:"project"`
	PieceID       string    `json:"pieceId"`
	Since         time.Time `json:"since"`
	CPU           float64   `json:"cpu"`
	RAMBytes      int64     `json:"ramBytes"`
	DiskUsed      int64     `json:"diskUsed"`
	DiskFree      int       `json:"diskFree"`
	Log           []string  `json:"log"`
}

var (
	stMu      sync.Mutex
	st        State
	live      Live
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
		_ = renameRetry(tmp, filepath.Join(dataDir, "state.json"))
	}
}

func withState(f func()) {
	stMu.Lock()
	defer stMu.Unlock()
	f()
	saveStateLocked()
}

// setLive is for what concerns every game: paused, or out of usage.
func setLive(mode, reason string) {
	stMu.Lock()
	defer stMu.Unlock()
	if live.Mode != mode || live.Reason != reason {
		live.Since = time.Now()
	}
	lives = map[string]*Live{}
	live.Mode, live.Reason, live.PieceID, live.BuildStage = mode, reason, "", ""
}

// addLog keeps the last lines. It returns a new list, because the dashboard may still be reading the old one.
func addLog(log []string, s string) []string {
	out := append([]string(nil), log...)
	for _, ln := range strings.Split(strings.TrimSpace(s), "\n") {
		if ln = strings.TrimSpace(ln); ln != "" {
			out = append(out, ln)
		}
	}
	return out[max(0, len(out)-60):]
}

// ---------- shift control ----------

func startShift(hours float64) {
	if getConfig().ConsentAt == "" {
		logf("shift not started: the notice before the first shift has not been accepted")
		return
	}
	if !beginUpdateActivity() {
		return
	}
	defer endUpdateActivity()
	withConfig(func(c *Config) { c.ShiftActive = true; c.ShiftHours = hours })
	withState(func() {
		st.EmptySessions = 0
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
	stMu.Unlock()
	stopRunner("")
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

// usageLimitLocked covers confirmed limits that also interrupt work in progress.
// A pending refresh or a stale reading alone only holds up new work.
func usageLimitLocked(c Config, now time.Time) string {
	if (st.LimitProvider == "" || st.LimitProvider == c.Provider) && now.Before(st.LimitUntil) {
		return "Out of AI usage until " + st.LimitUntil.Format("Mon 15:04")
	}
	if c.Provider != "api" && (st.UsageProvider == "" || st.UsageProvider == c.Provider) &&
		st.WeeklyPct >= 0 && st.WeeklyPct >= float64(100-c.ReservePct) && (st.ResetAt.IsZero() || now.Before(st.ResetAt)) {
		return fmt.Sprintf("Keeping your last %d%% for you until the weekly reset", c.ReservePct)
	}
	return ""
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
	end, wk, reset, spend := st.ShiftEnd, st.WeeklyPct, st.ResetAt, st.SpendWeek
	now := time.Now()
	limit := usageLimitLocked(c, now)
	checking, current := quotaRefreshing, codexUsageCurrentLocked(now)
	if st.UsageProvider != "" && st.UsageProvider != c.Provider {
		wk = -1
	}
	stMu.Unlock()
	if !end.IsZero() && now.After(end) {
		go stopShift("Shift timer finished")
		return "Shift timer finished"
	}
	if limit != "" {
		return limit
	}
	if c.Provider == "codex" {
		if checking {
			return "Checking ChatGPT usage before starting more work"
		}
		if !current {
			return "Waiting for current weekly ChatGPT usage to protect your reserve. DecompQuest will retry automatically."
		}
	}
	if why := paceReason(c.PaceWeek && c.Provider != "api", wk, float64(100-c.ReservePct), reset, now); why != "" {
		return why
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

// stopReason re-checks, while an attempt is running, the limits that must interrupt it right away.
// Computer/AI activity is not a gate: the user controls Start and Pause.
func stopReason() string {
	if reason := projectStopReason(); reason != "" {
		return reason
	}
	c := getConfig()
	stMu.Lock()
	defer stMu.Unlock()
	return usageLimitLocked(c, time.Now())
}

func projectStopReason() string {
	c := getConfig()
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

func tick() {
	for _, p := range allProjects() {
		if !running(p.ID) { // a game that is being worked on sends its own work, between its pieces
			maybeHandIn(p)
		}
	}
	// spend window resets weekly
	withState(func() {
		if time.Since(st.SpendSince) > 7*24*time.Hour {
			st.SpendWeek, st.SpendSince = 0, time.Now()
		}
	})
	if getConfig().ShiftActive {
		freshenUsage() // before deciding, so an old number cannot start work
	}
	if reason := canWork(); reason != "" {
		if !getConfig().ShiftActive {
			setLive("off", reason)
		} else if !anyRunning() { // otherwise the last pieces are still being finished
			setLive("waiting", reason)
		}
		return
	}
	var games []Project
	on := map[string]bool{}
	for _, ch := range getConfig().Projects {
		if ch.Enabled && ch.GameOK {
			if p, ok := projectByID(ch.ID); ok && projectAvailable(p) {
				games, on[p.ID] = append(games, p), true
			}
		}
	}
	var checks []Project
	if checkMu.TryLock() { // busy means a check is running already
		checks = projectsToCheck(on)
		checkMu.Unlock()
	}
	if len(games)+len(checks) == 0 {
		if !anyRunning() {
			setLive("waiting", noGameReason())
		}
		return
	}
	stMu.Lock()
	for id := range lives { // a game that was stopped no longer has a line
		if !on[id] && runners[id] == nil {
			delete(lives, id)
		}
	}
	headline()
	stMu.Unlock()
	for _, p := range checks {
		p := p
		launch(p.ID, func(ctx context.Context) {
			checkMu.Lock()
			defer checkMu.Unlock()
			checkOthers(ctx, []Project{p})
		})
	}
	for _, p := range games {
		p := p
		launch(p.ID, func(ctx context.Context) { workOn(ctx, p) })
	}
}

// workOn does one round for a game: one piece, or for a decompdecomp game up to an hour of pieces.
func workOn(ctx context.Context, p Project) {
	maybeHandIn(p)
	checkMu.Lock()
	err := ctx.Err()
	if err == nil {
		err = checkWaitingWork(ctx, p)
	}
	checkMu.Unlock()
	if err == nil {
		if isDD(p) {
			err = ddWorkOnce(ctx, p)
		} else {
			err = workOnce(ctx, p)
		}
	}
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, errParked) {
		waitParked(ctx, p)
		return
	}
	if err != nil {
		liveLogFor(p.ID)("Problem: " + err.Error())
		logf("%s: work error: %v", p.ID, err)
		if why := blockedByWindows(err.Error(), smartAppControlOn()); why != "" {
			stopShift(why)
			return
		}
		setLiveFor(p.ID, "waiting", "DecompQuest could not finish this piece. Nothing was handed in. It will try again in one minute. You do not need to do anything unless this message keeps returning.")
		select {
		case <-ctx.Done():
		case <-time.After(60 * time.Second):
		}
	}
}

func finishPiece(pc *Piece, status string, match float64, note string) {
	if p, ok := projectByID(pc.Project); status == "ready" && ok && !isDD(p) {
		if err := recordVerified(p.ID, pc.ID); err != nil { // queued again before it is sent
			logf("hand-in queue %s: %v", p.ID, err)
		}
	}
	withState(func() {
		pc.Status, pc.Match, pc.Note, pc.Updated = status, match, note, time.Now()
		if l := lives[pc.Project]; l != nil && l.PieceID == pc.ID {
			l.PieceID = ""
			headline()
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
