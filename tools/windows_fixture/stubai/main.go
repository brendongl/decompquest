// stubai stands in for the AI command-line tool in the Windows test run. It is NOT an AI: it types
// prepared answers for the test program in this folder, some deliberately wrong, so that everything
// around the AI (session start, the check script, the independent rebuild, accept and reject) is real.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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

var (
	functionRE = regexp.MustCompile(`(?m)^Function: .*\((\w+)\)$`)
	checkRE    = regexp.MustCompile(`python "([^"]+)"`)
)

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
		fmt.Println("  --tools <tools>  test stand-in")
	}
}

func work(prompt string) error {
	fn, check := functionRE.FindStringSubmatch(prompt), checkRE.FindStringSubmatch(prompt)
	if fn == nil || check == nil {
		return fmt.Errorf("the prompt did not name a function and a check command")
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
	path := filepath.Join("src", "score.c")
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	parts := strings.SplitAfter(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n}\n")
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
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(strings.Join(parts, ""), "\n", "\r\n")), 0o644); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(".sparecycles", "title.txt"), []byte("🧪 Testing the score counter\n"), 0o644)
	// The same command a real session runs, found on PATH the same way.
	out, checkErr := exec.Command("python", check[1]).CombinedOutput()
	log, err := os.OpenFile(filepath.Join(filepath.Dir(self), "stub.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintf(log, "=== %s session %d (%v)\n%s\n", fn[1], len(seen)+1, checkErr, out)
		log.Close()
	}
	emit(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "Prepared answer written"}}}})
	emit(map[string]any{"type": "result", "is_error": false, "result": "done"})
	return nil
}

func emit(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
