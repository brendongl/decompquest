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
	Blocked   bool // the AI service declined the request under its safety or usage policy
	CostUSD   float64
	Err       error
}

type ProviderStatus struct {
	Installed bool   `json:"installed"`
	LoggedIn  bool   `json:"loggedIn"`
	Account   string `json:"account"`
	Note      string `json:"note,omitempty"`
}

// ---------------- Claude Code ----------------

func claudeBin() string { return findTool("claude") }

func claudeStatus() ProviderStatus {
	b := claudeBin()
	if b == "" {
		return ProviderStatus{}
	}
	out, err := newCmd(b, "auth", "status", "--json").Output()
	st := ProviderStatus{Installed: true}
	if err != nil && len(out) == 0 {
		return st
	}
	var s struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
	}
	_ = json.Unmarshal(out, &s)
	st.LoggedIn = s.LoggedIn
	st.Account = s.Email
	return st
}

func installClaude() error {
	key := "claude"
	setInstall(key, "Running Anthropic's official installer", nil, false)
	var c *exec.Cmd
	if runtime.GOOS == "windows" {
		c = newCmd("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", "irm https://claude.ai/install.ps1 | iex")
	} else {
		c = newCmd("bash", "-c", "curl -fsSL https://claude.ai/install.sh | bash")
	}
	prepareCmdOS(c)
	out, err := c.CombinedOutput()
	if err != nil {
		setInstall(key, "Installer failed", fmt.Errorf("%v: %s", err, tail(string(out), 300)), false)
		return err
	}
	if claudeBin() == "" { // the installer can end quietly without installing anything
		err := fmt.Errorf("the installer finished but Claude Code is not there: %s", tail(string(out), 300))
		setInstall(key, "Installer failed", err, false)
		return err
	}
	setInstall(key, "Installed", nil, true)
	return nil
}

// Claude's stream-json output includes rate_limit_event lines with the weekly utilization.
func streamClaude(ctx context.Context, dir string, env, args []string, onLine func(string)) RunResult {
	r := RunResult{WeeklyPct: -1}
	cmd := limitedCmd(ctx, dir, env, claudeBin(), args...)
	streamJSON(cmd, &r, onLine, func(m map[string]any) {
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
			if m["stop_reason"] == "refusal" {
				r.Blocked = true
			}
			if e, _ := m["is_error"].(bool); e {
				r.Blocked = r.Blocked || policyText.MatchString(r.Text)
				r.Err = fmt.Errorf("Claude reported a session error")
			}
		}
	})
	return r
}

var limitText = regexp.MustCompile(`(?i)(usage limit|rate limit|limit reached|hit your limit|out of (extra )?usage)`)

// policyText is only ever tested against error events, never against ordinary AI replies.
var policyText = regexp.MustCompile(`(?i)(usage polic|content[ _]polic|safety polic|(cyber|bio|misalignment)[ _]polic|policy[ _]violation|violat\w* (our|the|openai|anthropic)\S* [\w ]*polic|can't help with this\. start a new session|flagged (for|as) )`)

// ---------------- Codex (ChatGPT) ----------------

func codexBin() string { return findTool("codex") }

// codexLoggedIn reads "Logged in using ChatGPT"; "Not logged in" contains the same words.
func codexLoggedIn(out string) bool {
	out = strings.ToLower(out)
	return strings.Contains(out, "logged in") && !strings.Contains(out, "not logged in")
}

func codexStatus() ProviderStatus {
	b := codexBin()
	if b == "" {
		return ProviderStatus{}
	}
	out, _ := newCmd(b, "login", "status").CombinedOutput()
	s := strings.TrimSpace(string(out))
	return ProviderStatus{Installed: true, LoggedIn: codexLoggedIn(s)}
}

// installCodexWindows takes the full package: codex.exe alone lacks the helpers that let it run commands
// inside its Windows sandbox.
func installCodexWindows(arch string) error {
	name, url, _ := latestAsset("openai/codex", "codex-package-"+arch+"-pc-windows-msvc.tar.gz")
	out, err := fetchArchive("codex", name, url)
	defer os.RemoveAll(out)
	if err == nil && !fileExists(filepath.Join(out, "bin", "codex.exe")) {
		err = fmt.Errorf("the download did not contain Codex")
	}
	dst := filepath.Join(toolsDir(), "codex")
	if err == nil {
		err = removeTree(dst)
	}
	if err == nil {
		err = renameRetry(out, dst)
	}
	if err != nil {
		setInstall("codex", "Could not install", err, false)
		return err
	}
	_ = os.Remove(filepath.Join(toolsDir(), "bin", "codex.exe")) // from versions that installed only this
	setInstall("codex", "Installed", nil, true)
	return nil
}

func installCodex() error {
	arch, _ := archTriple()
	if runtime.GOOS == "windows" {
		return installCodexWindows(arch)
	}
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

// codexSandboxArgs picks the Windows sandbox that needs no administrator. Without a choice, Codex on Windows
// asks for one interactively, which an unattended session cannot answer.
func codexSandboxArgs() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	return []string{"-c", `windows.sandbox="unelevated"`}
}

func runCodex(ctx context.Context, dir, prompt, check, model string, onLine func(string)) RunResult {
	args := []string{"exec", "--json", "--skip-git-repo-check", "-s", "workspace-write", "-C", dir}
	args = append(args, codexSandboxArgs()...)
	if model != "" {
		args = append(args, "--model", model)
	}
	return streamCodex(ctx, dir, nil, append(args, prompt), onLine)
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
		"-c", `model_reasoning_effort="` + effort + `"`, "-c", "project_doc_max_bytes=0", "-c", `web_search="disabled"`,
		// Commands the AI runs get only the basics, never tokens from the app's own environment.
		"-c", `shell_environment_policy.inherit="core"`}
	if model != "" {
		args = append(args, "--model", model)
	}
	return streamCodex(ctx, dir, nil, append(args, prompt), onLine)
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

func streamCodex(ctx context.Context, dir string, env, args []string, onLine func(string)) RunResult {
	r := RunResult{WeeklyPct: -1}
	started := time.Now()
	cmd := limitedCmd(ctx, dir, env, codexBin(), args...)
	streamJSON(cmd, &r, onLine, func(m map[string]any) {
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
			r.Blocked = r.Blocked || policyText.Match(b)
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

// runOpencode runs one API-key session with the given opencode settings.
func runOpencode(ctx context.Context, dir, prompt string, conf map[string]any, env []string, onLine func(string)) RunResult {
	c := getConfig()
	r := RunResult{WeeklyPct: -1}
	model := c.APIVendor + "/" + c.APIModel
	if k, ok := vendorEnv[c.APIVendor]; ok {
		env = append(env, k+"="+c.APIKey)
	}
	if c.APIVendor == "custom" {
		model = "custom/" + c.APIModel
		env = append(env, "DECOMPQUEST_API_KEY="+c.APIKey)
		conf["providers"] = map[string]any{"custom": map[string]any{
			"name": "Custom", "package": "@opencode/ai/providers/openai-compatible",
			"settings": map[string]any{"baseURL": c.APIBase, "apiKey": "{env:DECOMPQUEST_API_KEY}"},
			"models":   map[string]any{c.APIModel: map[string]any{"name": c.APIModel}},
		}}
	}
	b, _ := json.Marshal(conf)
	env = append(env, "OPENCODE_CONFIG_CONTENT="+string(b))
	cmd := limitedCmd(ctx, dir, env, opencodeBin(), "run", "--standalone", "--format", "json", "--model", model, prompt)
	streamJSON(cmd, &r, onLine, func(m map[string]any) {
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

// maxSession stops an AI session that hangs, for example on a dead connection. Otherwise its worker would wait for ever.
// It is generous, because a session may wait for several full builds.
var maxSession = 2 * time.Hour

// streamJSON runs cmd, feeds each stdout JSON line to handle, and records errors.
func streamJSON(cmd *exec.Cmd, r *RunResult, onLine func(string), handle func(map[string]any)) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		r.Err = err
		return
	}
	var errBuf strings.Builder
	cmd.Stderr = &limitedWriter{w: &errBuf, n: 4000}
	if err := cmd.Start(); err != nil {
		r.Err = err
		return
	}
	afterStart(cmd)
	trackPID(cmd.Process.Pid, true)
	defer trackPID(cmd.Process.Pid, false)
	hung := time.AfterFunc(maxSession, func() {
		killTree(cmd)
		stdout.Close() // a helper that left the process group may still hold the other end
	})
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
	inTime := hung.Stop()
	err = cmd.Wait()
	afterWait(cmd)
	if !inTime {
		r.Err = fmt.Errorf("the AI session was still running after %v and was stopped", maxSession)
	} else if err != nil {
		r.Err = fmt.Errorf("%v: %s", err, tail(errBuf.String(), 500))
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
	if !beginUpdateActivity() {
		return fmt.Errorf("wait for the app update to finish before signing in")
	}
	started := false
	defer func() {
		if !started {
			endUpdateActivity()
		}
	}()
	loginMu.Lock()
	defer loginMu.Unlock()
	if login != nil && login.Running && login.cmd != nil {
		killTree(login.cmd)
	}
	var cmd *exec.Cmd
	switch provider {
	case "claude":
		cmd = newCmd(claudeBin(), "auth", "login", "--claudeai")
	case "codex":
		cmd = newCmd(codexBin(), "login")
	default:
		return fmt.Errorf("unknown provider")
	}
	cmd.Env = append(os.Environ(), toolEnv()...)
	prepareCmdOS(cmd)
	in, _ := cmd.StdinPipe()
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	s := &LoginSession{Provider: provider, Running: true, stdin: in, cmd: cmd}
	if err := cmd.Start(); err != nil {
		if in != nil {
			in.Close()
		}
		pr.Close()
		pw.Close()
		return err
	}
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
		err := cmd.Wait()
		pw.Close()
		loginMu.Lock()
		s.Running = false
		s.Done = err == nil
		if s.Done && s == login && provider == "codex" {
			codexConnected()
		}
		if err != nil {
			s.Error = "Sign-in stopped before it finished. Check the internet connection, then press Sign in and complete every step in the browser. More detail: " + tail(err.Error(), 180)
		}
		loginMu.Unlock()
	}()
	return nil
}

func loginSendCode(code string) {
	loginMu.Lock()
	defer loginMu.Unlock()
	if login != nil && login.stdin != nil {
		io.WriteString(login.stdin, strings.TrimSpace(code)+"\n")
	}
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
