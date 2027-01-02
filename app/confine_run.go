package main

// Starts an AI tool with nothing but the app's own tools (see confine.go).

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	toolServer   = "dq"
	toolTokenEnv = "DECOMPQUEST_TOOL_TOKEN"
)

type toolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	ReadOnly    map[string]any `json:"annotations,omitempty"`
}

func confinedTools() []toolSpec {
	text := func(about string) map[string]any { return map[string]any{"type": "string", "description": about} }
	number := func(about string) map[string]any { return map[string]any{"type": "integer", "description": about} }
	object := func(props map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props, "required": append([]string{}, required...), "additionalProperties": false}
	}
	readOnly := map[string]any{"readOnlyHint": true, "openWorldHint": false}
	safe := map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false}
	return []toolSpec{
		{"list_files", "List a project folder, or find files below it whose path contains some text.",
			object(map[string]any{"path": text("Folder, relative to the project. Default: the top."), "contains": text("Only files whose path contains this.")}), readOnly},
		{"read_file", "Read a text file of the project.",
			object(map[string]any{"path": text("File, relative to the project."), "start_line": number("First line, from 1."), "line_count": number("How many lines. Default 2000.")}, "path"), readOnly},
		{"search", "Search the project's files with a regular expression. Returns path:line: text.",
			object(map[string]any{"pattern": text("Regular expression, matched against each line."), "path": text("Folder or file to search. Default: everything.")}, "pattern"), readOnly},
		{"edit_file", "Replace one exact piece of text in a source file.",
			object(map[string]any{"path": text("File, relative to the project."), "old_text": text("Exact text to replace."), "new_text": text("Replacement."), "replace_all": map[string]any{"type": "boolean"}}, "path", "old_text", "new_text"), safe},
		{"write_file", "Create a source file, or replace all of its text.",
			object(map[string]any{"path": text("File, relative to the project."), "content": text("The whole new text.")}, "path", "content"), safe},
		{"check", "Compile the current files and compare the function with the original. Prints MATCH nn% and the instructions that still differ, or the compiler's errors. Can take minutes.",
			object(map[string]any{}), safe},
	}
}

func (w *workbench) call(ctx context.Context, name string, raw json.RawMessage) (string, error) {
	var a struct {
		Path       string `json:"path"`
		Contains   string `json:"contains"`
		StartLine  int    `json:"start_line"`
		LineCount  int    `json:"line_count"`
		Pattern    string `json:"pattern"`
		OldText    string `json:"old_text"`
		NewText    string `json:"new_text"`
		ReplaceAll bool   `json:"replace_all"`
		Content    string `json:"content"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("the arguments could not be read")
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch name {
	case "list_files":
		return w.listFiles(a.Path, a.Contains)
	case "read_file":
		return w.readFile(a.Path, a.StartLine, a.LineCount)
	case "search":
		return w.search(ctx, a.Pattern, a.Path)
	case "edit_file":
		return w.editFile(a.Path, a.OldText, a.NewText, a.ReplaceAll)
	case "write_file":
		return w.writeFile(a.Path, a.Content)
	case "check":
		return w.check(ctx), nil
	}
	return "", fmt.Errorf("there is no tool called %s", name)
}

// ServeHTTP speaks the small part of the Model Context Protocol that the AI tools need.
func (w *workbench) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "not available", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string          `json:"protocolVersion"`
			Name            string          `json:"name"`
			Arguments       json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
		http.Error(rw, "bad request", http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 { // a notification needs no answer
		rw.WriteHeader(http.StatusAccepted)
		return
	}
	answer := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	switch req.Method {
	case "initialize":
		version := req.Params.ProtocolVersion
		if version == "" {
			version = "2025-06-18"
		}
		answer["result"] = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "decompquest", "version": "1"}}
	case "ping":
		answer["result"] = map[string]any{}
	case "tools/list":
		answer["result"] = map[string]any{"tools": confinedTools()}
	case "tools/call":
		out, err := w.call(r.Context(), req.Params.Name, req.Params.Arguments)
		if err != nil {
			out = err.Error()
		}
		answer["result"] = map[string]any{"isError": err != nil,
			"content": []map[string]any{{"type": "text", "text": strings.ToValidUTF8(out, "\uFFFD")}}}
	default:
		answer["error"] = map[string]any{"code": -32601, "message": "not available"}
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(answer)
}

// serve offers the workbench to this computer only, to a caller that knows the session's secret.
func (w *workbench) serve(ctx context.Context) (url, token string, stop func(), err error) {
	secret := make([]byte, 24)
	if _, err = rand.Read(secret); err != nil {
		return "", "", nil, err
	}
	token = hex.EncodeToString(secret)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, fmt.Errorf("could not start the AI's tools: %w", err)
	}
	host := ln.Addr().String()
	srv := &http.Server{BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			// The Host check keeps web pages in the user's browser out.
			if r.Host != host || r.URL.Path != "/mcp" {
				http.NotFound(rw, r)
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				http.Error(rw, "not allowed", http.StatusForbidden)
				return
			}
			w.ServeHTTP(rw, r)
		})}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + host + "/mcp", token, func() { _ = srv.Close() }, nil
}

// ---------- the AI tools' own options ----------

// claudeBrief replaces Claude Code's general instructions, which would also describe any Git repository around
// the work folder: its name, branch and recent changes.
const claudeBrief = "You rebuild one small piece of a program's source code at a time, so that it compiles to exactly the original bytes. " +
	"Work only through the tools you are given, make one small change at a time, check it, and stop when it matches or you are clearly stuck."

// confinedClaudeArgs leaves Claude Code no tool of its own. A version without these switches is refused.
func confinedClaudeArgs(help, prompt, model, url string) ([]string, error) {
	for _, need := range []string{"--restricted", "--tools", "--strict-mcp-config", "--mcp-config", "--setting-sources", "--no-session-persistence", "--system-prompt"} {
		if !strings.Contains(help, need+" ") && !strings.Contains(help, need+"\n") {
			return nil, fmt.Errorf("this copy of Claude Code is too old to be kept away from your files. Update it with the setup button, then press Start")
		}
	}
	server, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{toolServer: map[string]any{
		"type": "http", "url": url, "headers": map[string]string{"Authorization": "Bearer ${" + toolTokenEnv + "}"}}}})
	args := []string{"-p", prompt, "--output-format", "stream-json", "--verbose", "--restricted", "--tools", "",
		"--mcp-config", string(server), "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence",
		"--system-prompt", claudeBrief, "--permission-mode", "dontAsk", "--allowedTools", "mcp__" + toolServer}
	if strings.Contains(help, "--disable-slash-commands") {
		args = append(args, "--disable-slash-commands")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return args, nil
}

// codexOff are Codex abilities that could run commands, open files or reach other services. Its script runner
// (code_mode_host) stays: current models call every tool through it, and it has no files or network itself.
var codexOff = []string{"shell_tool", "unified_exec", "view_image", "apps", "plugins", "hooks", "browser_use", "browser_use_external",
	"computer_use", "in_app_browser", "image_generation", "goals", "skill_mcp_dependency_install", "tool_suggest"}

// confinedCodexArgs leaves Codex the app's tools only. features is the output of "codex features list": names
// a version does not know are left out, since Codex refuses to start on an unknown one.
func confinedCodexArgs(features, dir, prompt, model, url string) ([]string, error) {
	known := map[string]bool{}
	for _, line := range strings.Split(features, "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			known[f[0]] = true
		}
	}
	if !known["shell_tool"] {
		return nil, fmt.Errorf("this copy of Codex cannot be kept away from your files. Update it with the setup button, then press Start")
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	args := []string{"exec", "--json", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules", "-s", "read-only", "-C", dir,
		"-c", `web_search="disabled"`, "-c", "project_doc_max_bytes=0", "-c", `approval_policy="never"`,
		"-c", "mcp_servers." + toolServer + ".url=" + q(url),
		"-c", "mcp_servers." + toolServer + ".bearer_token_env_var=" + q(toolTokenEnv),
		"-c", "mcp_servers." + toolServer + ".tool_timeout_sec=3600",
		"-c", "mcp_servers." + toolServer + ".required=true",
		// Offered up front, as ordinary tools rather than something to search for.
		"-c", "mcp_servers." + toolServer + `.omit_tools_from=["deferred"]`,
		"-c", `features.code_mode.direct_only_tool_namespaces=["mcp__` + toolServer + `"]`,
		// No helpers, no skills, and no folder names, which often hold the user's own name.
		"-c", "agents.enabled=false", "-c", "skills.include_instructions=false", "-c", "skills.bundled.enabled=false",
		"-c", "include_environment_context=false",
		"-c", "mcp_servers." + toolServer + `.default_tools_approval_mode="approve"`}
	for _, name := range codexOff {
		if known[name] {
			args = append(args, "--disable", name)
		}
	}
	args = append(args, codexSandboxArgs()...)
	if model != "" {
		args = append(args, "--model", model)
	}
	return append(args, prompt), nil
}

// confinedOpencodeConfig denies every built-in tool of opencode 2 and offers the app's. The last matching rule wins.
func confinedOpencodeConfig(url string) map[string]any {
	rule := func(action, effect string) map[string]string {
		return map[string]string{"action": action, "resource": "*", "effect": effect}
	}
	return map[string]any{
		"$schema":     "https://opencode.ai/config.json",
		"permissions": []map[string]string{rule("*", "deny"), rule(toolServer+"_*", "allow")},
		"mcp": map[string]any{"servers": map[string]any{toolServer: map[string]any{"type": "remote", "url": url, "oauth": false,
			"headers": map[string]string{"Authorization": "Bearer {env:" + toolTokenEnv + "}"}}}},
	}
}

// confinedOpencodeEnv keeps opencode from picking up settings or instructions from anywhere else.
func confinedOpencodeEnv(home string) []string {
	return []string{"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state"), "OPENCODE_DISABLE_PROJECT_CONFIG=1", "OPENCODE_DISABLE_CLAUDE_CODE=1"}
}

// foreignTool returns the name of an ability in this output line that the app did not give the AI. The
// options above should make that impossible; an update to an AI tool could still add a new one.
func foreignTool(line string) string {
	var m struct {
		Type    string   `json:"type"`
		Subtype string   `json:"subtype"`
		Tools   []string `json:"tools"`
		Item    struct {
			Type   string `json:"type"`
			Server string `json:"server"`
		} `json:"item"`
		Part struct {
			Type  string `json:"type"`
			Tool  string `json:"tool"`
			State struct {
				Status string `json:"status"`
			} `json:"state"`
		} `json:"part"`
	}
	if json.Unmarshal([]byte(line), &m) != nil {
		return ""
	}
	if m.Type == "system" && m.Subtype == "init" {
		for _, name := range m.Tools {
			if !strings.HasPrefix(name, "mcp__"+toolServer+"__") {
				return name
			}
		}
	}
	switch m.Item.Type { // Codex
	case "command_execution", "web_search": // its own file edits are refused by the read-only setting
		return m.Item.Type
	case "mcp_tool_call":
		if m.Item.Server != toolServer {
			return m.Item.Server
		}
	}
	// opencode reports a refused guess the same way, as an error: that one is harmless.
	if m.Part.Type == "tool" && m.Part.State.Status != "error" && !strings.HasPrefix(m.Part.Tool, toolServer+"_") {
		return m.Part.Tool
	}
	return ""
}

// runConfined runs one AI session on a GameCube, Wii or adapter project.
func runConfined(ctx context.Context, p Project, base *Report, t FnInfo, prompt, model, provider string, onLine func(string)) RunResult {
	src := srcDir(p.ID)
	if name := gameFileIn(p.ID, src); name != "" {
		return RunResult{WeeklyPct: -1, Err: fmt.Errorf("a game file (%s) was found in the AI's folder, so the AI was not started", name)}
	}
	return runWorkbench(ctx, p, &workbench{root: src, mayWrite: func(rel string) bool { return adapterSourceAllowed(p, rel) },
		check: func(ctx context.Context) string {
			answer := confinedCheck(ctx, p, base, t)
			noteCheck(p.ID, t.Name, answer)
			return answer
		}}, prompt, model, provider, onLine)
}

// runWorkbench starts the chosen AI tool in an empty folder, with the workbench as its only way to do anything.
func runWorkbench(ctx context.Context, p Project, bench *workbench, prompt, model, provider string, onLine func(string)) RunResult {
	failed := func(err error) RunResult { return RunResult{WeeklyPct: -1, Err: err} }
	if err := os.MkdirAll(scDir(p.ID), 0o755); err != nil {
		return failed(err)
	}
	dir, err := os.MkdirTemp(scDir(p.ID), "session-")
	if err != nil {
		return failed(err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	url, token, stop, err := bench.serve(ctx)
	if err != nil {
		return failed(err)
	}
	defer func() { // a check still running must end before the app uses its own copy again
		cancel()
		stop()
		bench.mu.Lock()
		defer bench.mu.Unlock()
	}()
	foreign := ""
	watch := func(line string) {
		if name := foreignTool(line); name != "" && foreign == "" {
			foreign = name
			cancel()
		}
		onLine(line)
	}
	noProxy := "127.0.0.1,localhost"
	if old := os.Getenv("NO_PROXY"); old != "" {
		noProxy += "," + old
	}
	env := []string{toolTokenEnv + "=" + token, "NO_PROXY=" + noProxy, "no_proxy=" + noProxy}
	ask := func(bin string, args ...string) string {
		ctx, cancel := context.WithTimeout(ctx, time.Minute) // only prints a list; no answer counts as "too old"
		defer cancel()
		cmd := newCmdContext(ctx, bin, args...)
		cmd.WaitDelay = time.Second
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	var res RunResult
	switch provider {
	case "codex":
		args, err := confinedCodexArgs(ask(codexBin(), "features", "list"), dir, prompt, model, url)
		if err != nil {
			return failed(err)
		}
		res = streamCodex(ctx, dir, env, args, watch)
	case "api":
		if !strings.Contains(ask(opencodeBin(), "run", "--help"), "--standalone") {
			return failed(fmt.Errorf("this copy of the API-key helper is too old to be kept away from your files. Update it with the setup button, then press Start"))
		}
		env = append(env, confinedOpencodeEnv(filepath.Join(toolsDir(), "opencode-home"))...)
		res = runOpencode(ctx, dir, prompt, confinedOpencodeConfig(url), env, watch)
	default:
		args, err := confinedClaudeArgs(ask(claudeBin(), "--help"), prompt, model, url)
		if err != nil {
			return failed(err)
		}
		// The app's tools are offered directly, without a search step, and a build may take a while.
		res = streamClaude(ctx, dir, append(env, "ENABLE_TOOL_SEARCH=false", "MCP_TOOL_TIMEOUT=3600000"), args, watch)
	}
	if foreign != "" {
		res.Err = fmt.Errorf("the AI tool offered something the app does not allow (%s), so it was stopped", foreign)
	}
	return res
}
