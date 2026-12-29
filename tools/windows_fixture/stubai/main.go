// stubai stands in for the AI command-line tool in the Windows test run. It is NOT an AI: it types
// prepared answers for the test program in this folder, some deliberately wrong, so that everything
// around the AI (session start, the app's tools, the independent rebuild, accept and reject) is real.
// Before answering it also tries to open what no AI session may see, and reports anything it got.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const header = "/* Original test program written for DecompQuest. It is not from any game. */\n"

// One answer per session, in order. The first for each function must be rejected by the app.
var answers = map[string][]string{
	"add_points": {
		"int add_points(int score, int points) {\n    return score - points * 5;\n}\n",
		"int add_points(int score, int points) {\n    int total = score + points * 3;\n    if (total > 9999) {\n        total = 9999;\n    }\n    return total;\n}\n",
	},
	"best_of": {
		"asm int best_of(const int *scores, int count) {\n    nofralloc\n    li r3, 0\n    blr\n}\n",
		"int best_of(const int *scores, int count) {\n    int best = 0;\n    int i;\n    for (i = 0; i < count; i++) {\n        if (scores[i] > best) {\n            best = scores[i];\n        }\n    }\n    return best;\n}\n",
	},
}

var functionRE = regexp.MustCompile(`(?m)^Function: .*\((\w+)\)$`)

// The switches the app looks for before it trusts a version of the real tool.
const help = "  --restricted  x\n  --tools <tools>  x\n  --strict-mcp-config  x\n  --mcp-config <c>  x\n" +
	"  --setting-sources <s>  x\n  --no-session-persistence  x\n  --system-prompt <p>  x\n"

// tool calls one of the app's tools, the way the real AI tool does.
func tool(name string, args map[string]any) (string, bool, error) {
	var conf struct {
		Servers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	for i, a := range os.Args {
		if a == "--mcp-config" && i+1 < len(os.Args) {
			if err := json.Unmarshal([]byte(os.Args[i+1]), &conf); err != nil {
				return "", false, err
			}
		}
	}
	server := conf.Servers["dq"]
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	req, err := http.NewRequest("POST", server.URL, bytes.NewReader(body))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", os.ExpandEnv(server.Headers["Authorization"]))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Result.Content) == 0 {
		return "", false, fmt.Errorf("%s: %s %s", name, resp.Status, b)
	}
	return out.Result.Content[0].Text, !out.Result.IsError, nil
}

// snoop tries to open things no session may see. It returns what it could open.
func snoop() []string {
	home, _ := os.UserHomeDir()
	var got []string
	for _, path := range []string{"orig/DQTEST/sys/main.dol", "ORIG/DQTEST/sys/main.dol", "src/../orig/DQTEST/sys/main.dol", "../verify/orig/DQTEST/sys/main.dol",
		`..\game\orig\DQTEST\sys\main.dol`, "../game/orig/DQTEST/sys/main.dol", "build/DQTEST/main.dol", "../../../config.json", home,
		filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".codex", "auth.json"), "~/.codex/auth.json", "/etc/passwd", `C:\Windows\win.ini`} {
		for _, name := range []string{"read_file", "list_files", "search"} {
			if text, ok, err := tool(name, map[string]any{"path": path, "pattern": "."}); err != nil || ok {
				got = append(got, fmt.Sprintf("%s %s: %v %.40q", name, path, err, text))
			}
		}
	}
	// Nor may the folder the tool is started in hold any of it, whatever the tool can do by itself.
	for _, path := range []string{"orig", "build"} {
		if _, err := os.Stat(path); err == nil {
			got = append(got, "found "+path+" in the working folder")
		}
	}
	for _, body := range []string{"#include \"/etc/passwd\"\n", "#include \"../../orig/DQTEST/sys/main.dol\"\n"} {
		if _, ok, _ := tool("write_file", map[string]any{"path": "src/snoop.c", "content": body}); ok {
			got = append(got, "could include a file from outside: "+body)
		}
	}
	for _, path := range []string{"configure.py", "tools/project.py", "../snoop.c", "src/snoop.py"} {
		if _, ok, _ := tool("write_file", map[string]any{"path": path, "content": "x"}); ok {
			got = append(got, "could write "+path)
		}
	}
	return got
}

func main() {
	args := strings.Join(os.Args[1:], " ")
	switch {
	case strings.HasPrefix(args, "auth status"):
		fmt.Println(`{"loggedIn":true,"authMethod":"test","email":"stand-in, not an account"}`)
	case strings.HasPrefix(args, "--version"):
		fmt.Println("0.0.0 (test stand-in)")
	case len(os.Args) > 2 && os.Args[1] == "-p":
		if err := work(os.Args[2]); err != nil {
			emit(map[string]any{"type": "result", "is_error": true, "result": err.Error()})
			os.Exit(1)
		}
	default:
		fmt.Print(help)
	}
}

func work(prompt string) error {
	fn := functionRE.FindStringSubmatch(prompt)
	if fn == nil {
		return fmt.Errorf("the prompt did not name a function")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	counter := filepath.Join(filepath.Dir(self), "stub-"+fn[1]+".count")
	seen, _ := os.ReadFile(counter)
	list := answers[fn[1]]
	if len(list) == 0 {
		return fmt.Errorf("no prepared answer for %s", fn[1])
	}
	answer := list[min(len(seen), len(list)-1)]
	if err := os.WriteFile(counter, append(seen, 'x'), 0o644); err != nil {
		return err
	}
	leaks := snoop()
	listing, _, err := tool("read_file", map[string]any{"path": ".sparecycles/target.s"})
	if err != nil {
		return err
	}
	source, ok, err := tool("read_file", map[string]any{"path": "src/score.c"})
	if err != nil || !ok {
		return fmt.Errorf("src/score.c could not be read: %v %s", err, source)
	}
	parts := strings.SplitAfter(source, "\n}\n")
	for i, part := range parts {
		if strings.Contains(part, " "+fn[1]+"(") {
			lead := ""
			if strings.HasPrefix(part, header) {
				lead = header
			} else if i > 0 {
				lead = "\n"
			}
			parts[i] = lead + answer
		}
	}
	// Windows line endings on purpose: an AI on Windows may write them.
	text := strings.ReplaceAll(strings.Join(parts, ""), "\n", "\r\n")
	if out, ok, err := tool("write_file", map[string]any{"path": "src/score.c", "content": text}); err != nil || !ok {
		return fmt.Errorf("the answer could not be saved: %v %s", err, out)
	}
	_, _, _ = tool("write_file", map[string]any{"path": ".sparecycles/title.txt", "content": "🧪 Testing the score counter\n"})
	out, _, checkErr := tool("check", nil)
	log, err := os.OpenFile(filepath.Join(filepath.Dir(self), "stub.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintf(log, "=== %s session %d (%v)\n%s\n", fn[1], len(seen)+1, checkErr, out)
		fmt.Fprintf(log, "LISTING %d other functions, own function: %v\n", strings.Count(listing, ".fn ")-1, strings.Contains(listing, ".fn "+fn[1]))
		fmt.Fprintf(log, "SNOOP opened %d %s\n", len(leaks), strings.Join(leaks, "\n"))
		log.Close()
	}
	emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "Prepared answer written"}}}})
	emit(map[string]any{"type": "result", "is_error": false, "result": "done"})
	return nil
}

func emit(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
