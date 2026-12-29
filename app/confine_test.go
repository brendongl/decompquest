package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func confineBench(t *testing.T) (*workbench, map[string]string) {
	p, _, secrets := confineFixture(t)
	return &workbench{root: srcDir(p.ID), mayWrite: func(rel string) bool { return adapterSourceAllowed(p, rel) },
		check: func(context.Context) string { return "MATCH 1.000%" }}, secrets
}

func confineCall(w *workbench, name string, args map[string]any) (string, error) {
	raw, _ := json.Marshal(args)
	return w.call(context.Background(), name, raw)
}

func TestAIFolderHoldsNoGameFiles(t *testing.T) {
	p, _, _ := confineFixture(t)
	var files []string
	_ = filepath.Walk(srcDir(p.ID), func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(srcDir(p.ID), path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if !slices.Equal(files, []string{".sparecycles/target.s", "README.md", "src/score.c"}) {
		t.Fatalf("the AI's folder holds %q", files)
	}
	if name := gameFileIn(p.ID, srcDir(p.ID)); name != "" {
		t.Fatal(name)
	}
	// A copy under an innocent name is still noticed, and then no session starts.
	if err := copyFile(filepath.Join(gameDir(p.ID), "orig/TEST/sys/main.dol"), filepath.Join(srcDir(p.ID), "src", "notes.h")); err != nil {
		t.Fatal(err)
	}
	res := runConfined(context.Background(), p, nil, FnInfo{}, "", "", "claude", func(string) { t.Fatal("a session started") })
	if res.Err == nil || !strings.Contains(res.Err.Error(), "notes.h") {
		t.Fatal(res.Err)
	}
	listing, _ := os.ReadFile(filepath.Join(srcDir(p.ID), confineTarget))
	if !strings.Contains(string(listing), ".fn add") || strings.Contains(string(listing), "secret_other") {
		t.Fatalf("listing: %s", listing)
	}
	if !fileExists(filepath.Join(verifyDir(p.ID), "orig/TEST/sys/main.dol")) {
		t.Fatal("the app's own copy lost its game file")
	}
}

func TestWorkbenchStaysInsideItsFolder(t *testing.T) {
	w, secrets := confineBench(t)
	home, _ := os.UserHomeDir()
	bad := []string{"..", "../verify/orig/TEST/sys/main.dol", "src/../../game/orig/TEST/sys/main.dol", `..\game\orig\TEST\sys\main.dol`, "orig", "Orig/TEST", "orig./TEST",
		"build", "BUILD/x", ".git/config", "/etc/passwd", home, `C:\Windows\win.ini`, "C:notes", `\\server\share\x`, "src/score.c:stream", "src/\x00"}
	for path := range secrets {
		bad = append(bad, path)
	}
	// Links cannot be made through the tools; one that exists anyway is not followed.
	if runtime.GOOS != "windows" {
		for path := range secrets {
			_ = os.Symlink(filepath.Dir(path), filepath.Join(w.root, "linked"))
			_ = os.Symlink(path, filepath.Join(w.root, "src", "linked.c"))
			bad = append(bad, "linked", "linked/"+filepath.Base(path), "src/linked.c")
			break
		}
	}
	for _, path := range bad {
		for _, name := range []string{"read_file", "list_files", "search", "write_file", "edit_file"} {
			if out, err := confineCall(w, name, map[string]any{"path": path, "pattern": ".", "content": "x", "old_text": "made", "new_text": "y"}); err == nil {
				t.Errorf("%s %q gave %.60q", name, path, out)
			}
		}
	}
	for _, name := range []string{"list_files", "search"} {
		out, err := confineCall(w, name, map[string]any{"pattern": "CANARY|int", "contains": "."})
		if err != nil || strings.Contains(out, "CANARY") || strings.Contains(out, "linked") || !strings.Contains(out, "src/score.c") {
			t.Errorf("%s: %q %v", name, out, err)
		}
	}
	if _, err := confineCall(w, "run_command", nil); err == nil {
		t.Error("an unknown tool worked")
	}
}

func TestWorkbenchWritesOnlySource(t *testing.T) {
	w, _ := confineBench(t)
	for _, path := range []string{"configure.py", "README.md", "tools/x.c", "src/x.py", "config/TEST/config.yml", confineTarget, ".sparecycles/x.c", "docs/x.c"} {
		if _, err := confineCall(w, "write_file", map[string]any{"path": path, "content": "x"}); err == nil {
			t.Errorf("wrote %s", path)
		}
	}
	if _, err := confineCall(w, "edit_file", map[string]any{"path": "src/score.c", "old_text": "a - b", "new_text": "a + b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := confineCall(w, "write_file", map[string]any{"path": confineTitle, "content": "🧪 Adding"}); err != nil {
		t.Fatal(err)
	}
	out, err := confineCall(w, "read_file", map[string]any{"path": "src/score.c", "start_line": 2, "line_count": 1})
	if err != nil || !strings.HasPrefix(out, "    return a + b;\n") || !strings.Contains(out, "start_line 3") {
		t.Fatalf("%q %v", out, err)
	}
	// Bytes the AI never saw correctly must survive its edit, and Windows line endings must match.
	odd := filepath.Join(w.root, "src", "odd.c")
	_ = os.WriteFile(odd, []byte("// \x83\x65\r\nint a;\r\nint b;\r\n"), 0o644)
	if _, err := confineCall(w, "write_file", map[string]any{"path": "src/odd.c", "content": "x"}); err == nil {
		t.Error("overwrote a file in an older encoding")
	}
	if _, err := confineCall(w, "edit_file", map[string]any{"path": "src/odd.c", "old_text": "int a;\nint b;", "new_text": "int c;\nint d;"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(odd); string(b) != "// \x83\x65\r\nint c;\r\nint d;\r\n" {
		t.Fatalf("%q", b)
	}
}

func TestIncludePolicy(t *testing.T) {
	old := "#include \"../shared.h\"\n#include <math.h>\n"
	for _, ok := range []string{old, old + "#include \"d/actor/player.h\"\n", old + "# include <types.h> // note\n", "#include <math.h>\nint include;\n"} {
		if err := includePolicy(old, ok); err != nil {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{`#include "/etc/passwd"`, `#include "../../orig/a.dol"`, `#include "C:\Users\x"`, `#include "C:/Users/x"`, `#include "orig/a"`, `#include "Build/a"`,
		"#inc\\\nlude \"/etc/passwd\"", "#/**/include \"/etc/passwd\"", "#/*\n*/include \"/etc/passwd\"", "%:include \"/etc/passwd\"", "??=include \"/etc/passwd\"", "#inc??/\nlude </etc/passwd>",
		"#define X \"/etc/passwd\"\n#include X", "#include_next \"/etc/passwd\"", "#import \"/etc/passwd\"", "#embed \"/etc/passwd\"", "#include /* x */ \"/etc/passwd\"",
		"char *a = \"/*\";\n#include \"/etc/passwd\"\nchar *b = \"*/\";", "#include \"../shared.h\""} {
		if err := includePolicy(old, old+bad+"\n"); err == nil {
			t.Errorf("allowed %q", bad)
		}
	}
}

func TestToolServerNeedsTheSessionSecret(t *testing.T) {
	w, _ := confineBench(t)
	url, token, stop, err := w.serve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	post := func(auth, host, body string) (int, string) {
		req, _ := http.NewRequest("POST", url, bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", auth)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	list := `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`
	if code, _ := post("", "", list); code != 403 {
		t.Error("no secret:", code)
	}
	if code, _ := post("Bearer "+token[:20], "", list); code != 403 {
		t.Error("wrong secret:", code)
	}
	if code, _ := post("Bearer "+token, "example.com", list); code != 404 {
		t.Error("another site's name:", code)
	}
	if code, body := post("Bearer "+token, "", list); code != 200 || strings.Count(body, "inputSchema") != 6 || !strings.Contains(body, `"id":7`) {
		t.Error(code, body)
	}
	if _, body := post("Bearer "+token, "", `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"check","arguments":{}}}`); !strings.Contains(body, "MATCH 1.000%") {
		t.Error(body)
	}
	if code, _ := post("Bearer "+token, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Error(code)
	}
	stop()
	if _, err := http.Get(url); err == nil {
		t.Error("still answering after the session")
	}
}

// The same options are used on every system, so this also covers Windows.
func TestAIToolsAreStartedWithoutTheirOwnAbilities(t *testing.T) {
	help := "--restricted x\n--tools x\n--strict-mcp-config x\n--mcp-config x\n--setting-sources x\n--no-session-persistence x\n--system-prompt x\n"
	args, err := confinedClaudeArgs(help, "task", "sonnet", "http://127.0.0.1:1/mcp")
	if err != nil {
		t.Fatal(err)
	}
	after := func(args []string, flag string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return "(missing " + flag + ")"
	}
	if after(args, "--tools") != "" || after(args, "--setting-sources") != "" || after(args, "--allowedTools") != "mcp__dq" || after(args, "--permission-mode") != "dontAsk" ||
		!slices.Contains(args, "--restricted") || !slices.Contains(args, "--strict-mcp-config") || strings.Contains(strings.Join(args, " "), "Bash") {
		t.Fatalf("%q", args)
	}
	for _, line := range strings.Split(strings.TrimSpace(help), "\n") {
		if _, err := confinedClaudeArgs(strings.Replace(help, line, "", 1), "task", "", ""); err == nil {
			t.Errorf("a Claude Code without %s was accepted", line)
		}
	}
	args, err = confinedCodexArgs("shell_tool  stable  true\nunified_exec  stable  true\napps stable true\n", "dir", "task", "m", "http://127.0.0.1:1/mcp")
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(args, " ")
	for _, want := range []string{"--disable shell_tool", "--disable unified_exec", "--disable apps", "-s read-only", "--ignore-user-config", `web_search="disabled"`, "include_environment_context=false", "agents.enabled=false"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %s in %s", want, all)
		}
	}
	if strings.Contains(all, "--disable plugins") || strings.Contains(all, "danger") {
		t.Error("asked for something this version does not know:", all)
	}
	if _, err := confinedCodexArgs("error: unknown command", "dir", "task", "", ""); err == nil {
		t.Error("a Codex whose abilities are unknown was accepted")
	}
	conf, _ := json.Marshal(confinedOpencodeConfig("http://127.0.0.1:1/mcp"))
	if !strings.Contains(string(conf), `"permissions":[{"action":"*","effect":"deny","resource":"*"},{"action":"dq_*","effect":"allow","resource":"*"}]`) {
		t.Error(string(conf))
	}
}

func TestForeignToolStopsTheSession(t *testing.T) {
	for line, want := range map[string]string{
		`{"type":"system","subtype":"init","tools":["mcp__dq__check"]}`:                           "",
		`{"type":"system","subtype":"init","tools":["mcp__dq__check","Bash"]}`:                    "Bash",
		`{"type":"item.started","item":{"type":"command_execution","command":"ls"}}`:              "command_execution",
		`{"type":"item.completed","item":{"type":"mcp_tool_call","server":"dq"}}`:                 "",
		`{"type":"item.completed","item":{"type":"mcp_tool_call","server":"mail"}}`:               "mail",
		`{"type":"tool_use","part":{"type":"tool","tool":"read","state":{"status":"error"}}}`:     "",
		`{"type":"tool_use","part":{"type":"tool","tool":"bash","state":{"status":"completed"}}}`: "bash",
		`{"type":"tool_use","part":{"type":"tool","tool":"dq_read_file"}}`:                        "",
		`{"type":"assistant","message":{"content":[{"type":"text","text":"use Bash please"}]}}`:   "",
	} {
		if got := foreignTool(line); got != want {
			t.Errorf("%s: %q", line, got)
		}
	}
}

func TestFunctionListing(t *testing.T) {
	text := ".include \"macros.inc\"\n.section .text\n.fn first, global\nblr\n.endfn first\n.fn \"get<i>__4Heap\", global\n\tlfs f1, lbl_table@sda21(r2)\n\tbl first\n.endfn \"get<i>__4Heap\"\n" +
		".section .data\n.obj lbl_table, local\n\t.float 1\n.endobj lbl_table\n.obj lbl_unrelated, local\n\t.string \"other\"\n.endobj lbl_unrelated\n"
	got := functionListing(text, "get<i>__4Heap")
	if !strings.Contains(got, "bl first") || !strings.Contains(got, ".float 1") || strings.Contains(got, "other") || strings.Contains(got, ".fn first") {
		t.Fatal(got)
	}
	if got := functionListing("glabel one\njr $ra\nglabel two\nnop\n", "one"); got != "glabel one\njr $ra\n" {
		t.Fatalf("%q", got)
	}
	if functionListing(text, "missing") != "" {
		t.Fatal("made up a listing")
	}
}

func TestDecompdecompPromptNamesTheRightCheck(t *testing.T) {
	if s := ddPrompt(Project{}, "fn", "/x/check-0.py", "lesson.txt"); !strings.Contains(s, `python "/x/check-0.py"`) || strings.Contains(s, "six tools") {
		t.Error(s)
	}
	if s := ddPrompt(Project{}, "fn", "", "lesson.txt"); strings.Contains(s, "python") || !strings.Contains(s, "with the check tool") {
		t.Error(s)
	}
}
