package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// RunResult is what one AI session produced.
type RunResult struct {
	Text      string
	WeeklyPct float64 // 0-100, -1 if unknown
	ResetAt   time.Time
	LimitHit  bool
	CostUSD   float64
	Err       error
}

type ProviderStatus struct {
	Installed bool   `json:"installed"`
	LoggedIn  bool   `json:"loggedIn"`
	Account   string `json:"account"`
	Note      string `json:"note,omitempty"`
}

var (
	aiSessionTimeout = 40 * time.Minute
	probeTimeout     = 15 * time.Second
)

const statusTimeoutNote = "The sign-in check timed out. Your login hasn't changed. Press Check again to retry."

const providerSupervisor = "decompquest-provider-supervisor"

func startProvider(cmd *exec.Cmd) error {
	if runtime.GOOS == "linux" && cmd.Err == nil {
		// Keep the already resolved executable, arguments, limits and environment.
		cmd.Args = append([]string{providerSupervisor, cmd.Path}, cmd.Args...)
		cmd.Path = "/proc/self/exe"
	}
	return cmd.Start()
}

// CommandContext can stop watching once the launcher exits, while Wait is
// still copying output from its helpers. Keep the deadline through that copy.
func waitProvider(ctx context.Context, cmd *exec.Cmd) error {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		killTree(cmd)
	})
	err := cmd.Wait()
	if !stop() {
		<-done
	}
	afterWait(cmd)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == exec.ErrWaitDelay {
		return context.DeadlineExceeded
	}
	return err
}

// Status and help commands run outside a shift. Like work sessions they get
// EOF on stdin (exec.Cmd's nil default), and cancellation stops the whole tree.
func providerProbe(ctx context.Context, combined bool, bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := treeCmd(ctx, bin, args...)
	var out strings.Builder
	cmd.Stdout = &out
	if combined {
		cmd.Stderr = &out
	}
	if err := startProvider(cmd); err != nil {
		return "", err
	}
	afterStart(cmd)
	err := waitProvider(ctx, cmd)
	if err == context.DeadlineExceeded || err == context.Canceled {
		return "", err
	}
	return out.String(), err
}

// ---------------- Claude Code ----------------

func claudeBin() string { return findTool("claude") }

func claudeStatus() ProviderStatus {
	b := claudeBin()
	if b == "" {
		return ProviderStatus{}
	}
	out, err := providerProbe(context.Background(), false, b, "auth", "status", "--json")
	st := ProviderStatus{Installed: true}
	if err == context.DeadlineExceeded {
		st.Note = statusTimeoutNote
		return st
	}
	if err != nil && len(out) == 0 {
		return st
	}
	var s struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
	}
	_ = json.Unmarshal([]byte(out), &s)
	st.LoggedIn = s.LoggedIn
	st.Account = s.Email
	return st
}

func installClaude() error {
	key := "claude"
	setInstall(key, "Running Anthropic's official installer", nil, false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var c *exec.Cmd
	if runtime.GOOS == "windows" {
		c = treeCmd(ctx, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "irm https://claude.ai/install.ps1 | iex")
	} else {
		c = treeCmd(ctx, "bash", "-c", "curl -fsSL https://claude.ai/install.sh | bash")
	}
	out, err := runCaptured(c)
	if err != nil {
		setInstall(key, "Installer failed", fmt.Errorf("%v: %s", err, tail(out, 300)), false)
		return err
	}
	setInstall(key, "Installed", nil, true)
	return nil
}

var (
	claudeIsolationMu    sync.Mutex
	claudeIsolationFlags []string
)

// claudeIsolation keeps the contributor's own instructions, hooks, plugins, settings and connected
// services out of work sessions, and stops a downloaded project from granting itself permissions.
func claudeIsolation(ctx context.Context) ([]string, error) {
	claudeIsolationMu.Lock()
	defer claudeIsolationMu.Unlock()
	if claudeIsolationFlags == nil {
		out, err := providerProbe(ctx, false, claudeBin(), "--help")
		if err != nil {
			return nil, err // Never start with reduced isolation after a failed probe.
		}
		claudeIsolationFlags = isolationFlags(out)
	}
	return claudeIsolationFlags, nil
}

func isolationFlags(help string) []string {
	var flags []string
	for _, f := range [][]string{{"--safe-mode"}, {"--setting-sources", ""}, {"--strict-mcp-config"},
		{"--no-session-persistence"}, {"--tools", "Read,Edit,Write,Glob,Grep,Bash"}} {
		if strings.Contains(help, f[0]+" ") || strings.Contains(help, f[0]+"\n") {
			flags = append(flags, f...)
		}
	}
	return flags
}

// Claude's stream-json output includes rate_limit_event lines with the weekly utilization.
func runClaude(ctx context.Context, dir, prompt, check, model string, onLine func(string)) RunResult {
	ctx, cancel := context.WithTimeout(ctx, aiSessionTimeout)
	defer cancel()
	r := RunResult{WeeklyPct: -1}
	// The agent may read and edit, and run exactly one command: the app's check script (outside the
	// project folder, so it can't be changed). No general shell, no python -c, no network tools.
	// Reading and (with acceptEdits) editing are allowed inside the working folder without being listed.
	// Listing Read or Edit here would open every file on the computer to the session.
	allowed := fmt.Sprintf(`Bash(python "%[1]s"),Bash(python "%[1]s":*),Bash(python %[1]s),Bash(python %[1]s:*)`, check)
	if runtime.GOOS == "windows" {
		// Without Git Bash, Claude Code on Windows runs commands through its PowerShell tool.
		allowed += fmt.Sprintf(`,PowerShell(python "%[1]s"),PowerShell(python "%[1]s" *),PowerShell(python %[1]s)`, check)
	}
	args := []string{"-p", prompt, "--output-format", "stream-json", "--verbose",
		"--permission-mode", "acceptEdits", "--allowedTools", allowed,
		"--disallowedTools", "WebFetch,WebSearch,Task"}
	flags, err := claudeIsolation(ctx)
	if err != nil {
		r.Err = err
		return r
	}
	args = append(args, flags...)
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := limitedCmd(ctx, dir, nil, claudeBin(), args...)
	streamJSON(ctx, cmd, &r, onLine, func(m map[string]any) {
		switch m["type"] {
		case "rate_limit_event":
			info, _ := m["rate_limit_info"].(map[string]any)
			if info == nil {
				return
			}
			if info["status"] == "rejected" {
				r.LimitHit = true
			}
			if w, ok := info["unifiedWindows"].(map[string]any); ok {
				if sd, ok := w["seven_day"].(map[string]any); ok {
					if u, ok := sd["utilization"].(float64); ok && u >= 0 && u <= 1 {
						r.WeeklyPct = u * 100
					}
					if t, ok := sd["resetsAt"].(float64); ok {
						r.ResetAt = time.Unix(int64(t), 0)
					}
				}
			}
		case "result":
			if s, ok := m["result"].(string); ok {
				r.Text = s
			}
			if c, ok := m["total_cost_usd"].(float64); ok {
				r.CostUSD = c
			}
			if e, _ := m["is_error"].(bool); e && limitText.MatchString(r.Text) {
				r.LimitHit = true
			}
			if e, _ := m["is_error"].(bool); e {
				r.Err = fmt.Errorf("Claude reported a session error")
			}
		}
	})
	return r
}

var limitText = regexp.MustCompile(`(?i)(usage limit|rate limit|limit reached|hit your limit|out of (extra )?usage)`)

// ---------------- Codex (ChatGPT) ----------------

func codexBin() string { return findTool("codex") }

func codexStatus() ProviderStatus {
	b := codexBin()
	if b == "" {
		return ProviderStatus{}
	}
	out, err := providerProbe(context.Background(), true, b, "login", "status")
	if err == context.DeadlineExceeded {
		return ProviderStatus{Installed: true, Note: statusTimeoutNote}
	}
	s := strings.ToLower(strings.TrimSpace(out))
	positive := s == "logged in" || strings.HasPrefix(s, "logged in using ") || strings.HasPrefix(s, "logged in with ")
	return ProviderStatus{Installed: true, LoggedIn: err == nil && positive}
}

func installCodex() error {
	arch, _ := archTriple()
	target := map[string]string{"linux": "unknown-linux-musl", "windows": "pc-windows-msvc", "darwin": "apple-darwin"}[runtime.GOOS]
	prefix := "codex-" + arch + "-" + target
	err := installBinary("codex", "openai/codex", func(n string) bool {
		return strings.HasPrefix(n, prefix) && (strings.HasSuffix(n, ".tar.gz") || strings.HasSuffix(n, ".zip"))
	}, regexp.MustCompile(`^codex-`+regexp.QuoteMeta(arch)+`.*`), "codex")
	if err != nil {
		setInstall("codex", "Could not install", err, false)
		return err
	}
	setInstall("codex", "Installed", nil, true)
	return nil
}

func runCodex(ctx context.Context, dir, prompt, check, model string, onLine func(string)) RunResult {
	args := []string{"exec", "--json", "--skip-git-repo-check", "-s", "workspace-write", "-C", dir}
	if model != "" {
		args = append(args, "--model", model)
	}
	return streamCodex(ctx, dir, append(args, prompt), onLine)
}

// runCodexConfined runs Codex so that its commands can read only the working folder, the app's tools
// and the check script, write only the working folder, and reach no network. The contributor's Codex
// settings and rules are not loaded.
func runCodexConfined(ctx context.Context, dir, prompt, model, effort, checks string, onLine func(string)) RunResult {
	reads := []string{toolsDir(), checks}
	if real, err := filepath.EvalSymlinks(codexBin()); err == nil {
		reads = append(reads, cliPackage(real))
	}
	filesystem := `{":minimal"="read",":workspace_roots"={"."="write"}`
	for _, path := range reads {
		q, _ := json.Marshal(path)
		filesystem += "," + string(q) + `="read"`
	}
	args := []string{"exec", "--json", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules", "-C", dir,
		"-c", `default_permissions="dq"`, "-c", "permissions.dq.filesystem=" + filesystem + "}",
		"-c", `model_reasoning_effort="` + effort + `"`, "-c", "project_doc_max_bytes=0",
		// Commands the AI runs get only the basics, never tokens from the app's own environment.
		"-c", `shell_environment_policy.inherit="core"`}
	if model != "" {
		args = append(args, "--model", model)
	}
	return streamCodex(ctx, dir, append(args, prompt), onLine)
}

// cliPackage is what the sandbox may read so the CLI can start itself: its npm scope folder, or just the
// program. Never a parent of an unrelated install, which for /usr/bin/codex would be the whole disk.
func cliPackage(real string) string {
	for dir := filepath.Dir(real); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "@openai" {
			return dir
		}
	}
	return real
}

func streamCodex(ctx context.Context, dir string, args []string, onLine func(string)) RunResult {
	ctx, cancel := context.WithTimeout(ctx, aiSessionTimeout)
	defer cancel()
	r := RunResult{WeeklyPct: -1}
	started := time.Now()
	cmd := limitedCmd(ctx, dir, nil, codexBin(), args...)
	streamJSON(ctx, cmd, &r, onLine, func(m map[string]any) {
		findRateLimits(m, &r)
		if t, _ := m["type"].(string); t == "item.completed" {
			if it, ok := m["item"].(map[string]any); ok && it["type"] == "agent_message" {
				if s, ok := it["text"].(string); ok {
					r.Text = s
				}
			}
		}
		if t, _ := m["type"].(string); t == "error" || t == "turn.failed" {
			r.Err = fmt.Errorf("Codex reported a session error")
			b, _ := json.Marshal(m)
			if limitText.Match(b) {
				r.LimitHit = true
			}
		}
	})
	if r.WeeklyPct < 0 {
		readCodexRollout(dir, &r, started)
	}
	return r
}

// findRateLimits walks any JSON event for a rate_limits object with a weekly (10080 min) window.
func findRateLimits(v any, r *RunResult) {
	switch x := v.(type) {
	case map[string]any:
		// App-server uses camelCase; exec rollout events use snake_case.
		if rl, ok := x["rateLimits"].(map[string]any); ok {
			converted := map[string]any{}
			for _, k := range []string{"primary", "secondary"} {
				if w, ok := rl[k].(map[string]any); ok {
					converted[k] = map[string]any{"window_minutes": w["windowDurationMins"], "used_percent": w["usedPercent"], "resets_at": w["resetsAt"]}
				}
			}
			findRateLimits(map[string]any{"rate_limits": converted}, r)
		}
		if rl, ok := x["rate_limits"].(map[string]any); ok {
			for _, k := range []string{"primary", "secondary"} {
				if w, ok := rl[k].(map[string]any); ok {
					if wm, _ := w["window_minutes"].(float64); wm == 10080 {
						if u, ok := w["used_percent"].(float64); ok && u >= 0 && u <= 100 {
							r.WeeklyPct = u
						}
						if t, ok := w["resets_at"].(float64); ok {
							r.ResetAt = time.Unix(int64(t), 0)
						}
					}
				}
			}
			if rt, _ := rl["rate_limit_reached_type"].(string); rt != "" {
				r.LimitHit = true
			}
		}
		for _, vv := range x {
			findRateLimits(vv, r)
		}
	case []any:
		for _, vv := range x {
			findRateLimits(vv, r)
		}
	}
}

func readCodexRollout(dir string, r *RunResult, since time.Time) {
	home, _ := os.UserHomeDir()
	for _, f := range recentFiles(filepath.Join(home, ".codex", "sessions"), since, 5) {
		b, err := os.ReadFile(f)
		head := string(b[:min(len(b), 8192)])
		if err != nil || !(strings.Contains(head, filepath.ToSlash(dir)) || strings.Contains(head, strings.ReplaceAll(dir, `\`, `\\`))) {
			continue
		}
		lines := strings.Split(string(b), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.Contains(lines[i], "rate_limits") {
				var m map[string]any
				if json.Unmarshal([]byte(lines[i]), &m) == nil {
					findRateLimits(m, r)
					if r.WeeklyPct >= 0 {
						return
					}
				}
			}
		}
	}
}

// ---------------- opencode (API keys: OpenRouter, Anthropic, OpenAI, Google, DeepSeek, custom) ----------------

func opencodeBin() string { return findTool("opencode") }

func installOpencode() error {
	osn := map[string]string{"linux": "linux", "windows": "windows", "darwin": "darwin"}[runtime.GOOS]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	want := "opencode-" + osn + "-" + arch
	err := installBinary("opencode", "sst/opencode", func(n string) bool {
		return n == want+".tar.gz" || n == want+".zip"
	}, regexp.MustCompile(`^opencode(\.exe)?$`), "opencode")
	if err != nil {
		setInstall("opencode", "Could not install", err, false)
		return err
	}
	setInstall("opencode", "Installed", nil, true)
	return nil
}

var vendorEnv = map[string]string{
	"openrouter": "OPENROUTER_API_KEY",
	"anthropic":  "ANTHROPIC_API_KEY",
	"openai":     "OPENAI_API_KEY",
	"google":     "GOOGLE_GENERATIVE_AI_API_KEY",
	"deepseek":   "DEEPSEEK_API_KEY",
}

func runOpencode(ctx context.Context, dir, prompt, check string, onLine func(string)) RunResult {
	c := getConfig()
	r := RunResult{WeeklyPct: -1}
	model := c.APIVendor + "/" + c.APIModel
	env := []string{}
	if k, ok := vendorEnv[c.APIVendor]; ok {
		env = append(env, k+"="+c.APIKey)
	}
	// No --auto: edits allowed, the check script allowed, every other command and web access denied.
	conf := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"permission": map[string]any{
			"edit":               "allow",
			"bash":               map[string]any{"*": "deny", "python \"" + check + "\"*": "allow", "python " + check + "*": "allow"},
			"webfetch":           "deny",
			"external_directory": "deny",
		},
	}
	if c.APIVendor == "custom" {
		model = "custom/" + c.APIModel
		conf["provider"] = map[string]any{"custom": map[string]any{
			"npm": "@ai-sdk/openai-compatible", "name": "Custom",
			"options": map[string]any{"baseURL": c.APIBase, "apiKey": c.APIKey},
			"models":  map[string]any{c.APIModel: map[string]any{"name": c.APIModel}},
		}}
	}
	b, _ := json.Marshal(conf)
	env = append(env, "OPENCODE_CONFIG_CONTENT="+string(b))
	cmd := limitedCmd(ctx, dir, env, opencodeBin(), "run", "--format", "json", "--model", model, "--dir", dir, prompt)
	streamJSON(ctx, cmd, &r, onLine, func(m map[string]any) {
		addCost(m, &r)
		if t, _ := m["type"].(string); t == "text" {
			if p, ok := m["part"].(map[string]any); ok {
				if s, ok := p["text"].(string); ok {
					r.Text = s
				}
			}
		}
	})
	if r.Err != nil && strings.Contains(strings.ToLower(r.Err.Error()), "insufficient") {
		r.LimitHit = true
	}
	return r
}

func addCost(v any, r *RunResult) {
	if m, ok := v.(map[string]any); ok {
		if p, ok := m["part"].(map[string]any); ok {
			if c, ok := p["cost"].(float64); ok && p["type"] == "step-finish" {
				r.CostUSD += c
			}
		}
	}
}

// ---------------- shared ----------------

// streamJSON runs cmd, feeds each stdout JSON line to handle, and records errors.
func streamJSON(ctx context.Context, cmd *exec.Cmd, r *RunResult, onLine func(string), handle func(map[string]any)) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		r.Err = err
		return
	}
	var errBuf strings.Builder
	cmd.Stderr = &limitedWriter{w: &errBuf, n: 4000}
	if err := startProvider(cmd); err != nil {
		r.Err = err
		return
	}
	afterStart(cmd)
	trackPID(cmd.Process.Pid, true)
	defer trackPID(cmd.Process.Pid, false)
	// A helper may retain stdout after the launcher exits. Interrupt Scan
	// directly on cancellation, independently of process cleanup in Wait.
	stop := context.AfterFunc(ctx, func() { stdout.Close() })
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		ln := sc.Text()
		var m map[string]any
		if json.Unmarshal([]byte(ln), &m) == nil {
			handle(m)
			if onLine != nil {
				onLine(ln)
			}
		}
	}
	stop()
	err = waitProvider(ctx, cmd)
	if err != nil {
		r.Err = fmt.Errorf("%v: %s", err, tail(errBuf.String(), 500))
		if err == context.DeadlineExceeded || err == context.Canceled {
			r.Err = err
		}
		if limitText.MatchString(errBuf.String()) {
			r.LimitHit = true
		}
	}
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

var (
	pidMu sync.Mutex
	pids  = map[int]bool{}
)

func trackPID(pid int, on bool) {
	pidMu.Lock()
	defer pidMu.Unlock()
	if on {
		pids[pid] = true
	} else {
		delete(pids, pid)
	}
}

func activePIDs() []int {
	pidMu.Lock()
	defer pidMu.Unlock()
	var out []int
	for p := range pids {
		out = append(out, p)
	}
	return out
}

// runAI dispatches to the user's chosen provider.
func runAI(ctx context.Context, dir, prompt, check, model, provider string, onLine func(string)) RunResult {
	switch provider {
	case "codex":
		return runCodex(ctx, dir, prompt, check, model, onLine)
	case "api":
		return runOpencode(ctx, dir, prompt, check, onLine)
	default:
		return runClaude(ctx, dir, prompt, check, model, onLine)
	}
}

// ---------------- sign-in (runs the official CLI's own login) ----------------

type LoginSession struct {
	Provider string   `json:"provider"`
	Lines    []string `json:"lines"`
	URL      string   `json:"url"`
	Running  bool     `json:"running"`
	Done     bool     `json:"done"`
	Error    string   `json:"error,omitempty"`
	stdin    io.WriteCloser
	cmd      *exec.Cmd
}

var (
	loginMu sync.Mutex
	login   *LoginSession
	urlRe   = regexp.MustCompile(`https://[^\s"'<>]+`)
)

func startLogin(provider string) error {
	return startLoginWithTimeout(provider, 10*time.Minute)
}

func startLoginWithTimeout(provider string, timeout time.Duration) error {
	if !beginUpdateActivity() {
		return fmt.Errorf("wait for the app update to finish before signing in")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	started := false
	defer func() {
		if !started {
			cancel()
			endUpdateActivity()
		}
	}()
	loginMu.Lock()
	defer loginMu.Unlock()
	if login != nil && login.Running && login.cmd != nil {
		killTree(login.cmd)
	}
	var cmd *exec.Cmd
	var in io.WriteCloser
	switch provider {
	case "claude":
		cmd = treeCmd(ctx, claudeBin(), "auth", "login", "--claudeai")
		// Only Claude may need a one-time code pasted from the browser.
		var err error
		in, err = cmd.StdinPipe()
		if err != nil {
			return err
		}
	case "codex":
		cmd = treeCmd(ctx, codexBin(), "login")
	default:
		return fmt.Errorf("unknown provider")
	}
	cmd.Env = append(os.Environ(), toolEnv()...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	s := &LoginSession{Provider: provider, Running: true, stdin: in, cmd: cmd}
	if err := startProvider(cmd); err != nil {
		if in != nil {
			in.Close()
		}
		pr.Close()
		pw.Close()
		return err
	}
	afterStart(cmd)
	started = true
	login = s
	go func() {
		defer pr.Close()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 4096), 256<<10)
		for sc.Scan() {
			ln := stripANSI(sc.Text())
			loginMu.Lock()
			s.Lines = append(s.Lines, ln)
			if len(s.Lines) > 128 {
				s.Lines = s.Lines[len(s.Lines)-128:]
			}
			if u := urlRe.FindString(ln); u != "" && s.URL == "" {
				s.URL = u
				go openBrowser(u)
			}
			loginMu.Unlock()
		}
		if sc.Err() != nil {
			// A broken/oversized output stream must not leave a sign-in child
			// holding the update gate forever while waiting for more input.
			killTree(cmd)
		}
	}()
	go func() {
		defer endUpdateActivity()
		defer cancel()
		err := waitProvider(ctx, cmd)
		pw.Close()
		loginMu.Lock()
		s.stdin = nil // Wait closes any unused code pipe.
		s.Running = false
		s.Done = err == nil
		if err == context.DeadlineExceeded {
			s.Done = false
			s.Error = "Sign-in took too long and was stopped. No shift was started. Press Sign in and complete the steps in your browser."
		} else if err != nil {
			s.Error = "Sign-in stopped before it finished. Check the internet connection, then press Sign in and complete every step in the browser. More detail: " + tail(err.Error(), 180)
		}
		loginMu.Unlock()
	}()
	return nil
}

func loginSendCode(code string) {
	loginMu.Lock()
	if login == nil || login.stdin == nil {
		loginMu.Unlock()
		return
	}
	in := login.stdin
	login.stdin = nil
	loginMu.Unlock()
	defer in.Close()
	io.WriteString(in, strings.TrimSpace(code)+"\n")
}

func loginState() *LoginSession {
	loginMu.Lock()
	defer loginMu.Unlock()
	if login == nil {
		return &LoginSession{}
	}
	c := *login
	c.Lines = append([]string(nil), login.Lines...)
	return &c
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07]*\x07`)

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, "") }
