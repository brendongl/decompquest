package teamfile

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

const good = `{"schema":1,"repo":"team/game-decomp","acceptsAI":true,"noGameFiles":true,"contact":"lead"`

func TestParseDefaultsAndOwner(t *testing.T) {
	f, err := Parse([]byte(good+`}`), "Team/Game-Decomp")
	if err != nil || *f.MaxOpen != 3 || *f.Batch != 3 || f.Claim != "none" {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := Parse([]byte(good+`}`), "someone/game-decomp"); err == nil || !strings.Contains(err.Error(), "written for team/game-decomp") {
		t.Fatalf("a file from another repository was accepted: %v", err)
	}
	if f, err := Parse([]byte(good+`,"maxOpen":0,"claim":"issue"}`), "team/game-decomp"); err != nil || *f.MaxOpen != 0 || f.ClaimTitle != "claim: {file}" {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestParseRefuses(t *testing.T) {
	for name, extra := range map[string]string{
		"typo": `,"pausd":true}`, "text after": `} {}`, "half": ``, "too many": `,"maxOpen":11}`, "negative": `,"batch":0}`,
		"wrong type": `,"paused":"yes"}`, "prefix": `,"branchPrefix":"../x/"}`, "branch": `,"targetBranch":"a..b"}`,
		"branch option": `,"targetBranch":"--force"}`, "path": `,"doNotTouch":["../secret"]}`, "absolute": `,"doNotTouch":["/etc"]}`,
		"line break": `,"rules":["one\ntwo"]}`, "hidden": `,"rules":["a\u202eb"]}`, "url": `,"progressUrl":"javascript:alert(1)"}`,
		"title": `,"claim":"issue","claimTitle":"no place"}`, "braces": `,"pullTitle":"{evil}"}`, "claim": `,"claim":"always"}`,
		"game files": `,"noGameFiles":false}`, "contact": `,"contact":"<b>x</b>"}`, "schema": `,"schema":2}`, "long": `,"extraCheck":"` + strings.Repeat("x", 300) + `"}`,
		"huge": `,"aiConditions":"` + strings.Repeat("x", MaxBytes) + `"}`,
	} {
		if _, err := Parse([]byte(good+extra), "team/game-decomp"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// HTML is legal text here. Whoever shows it has to escape it.
	if _, err := Parse([]byte(good+`,"rules":["<img src=x onerror=alert(1)>"]}`), "team/game-decomp"); err != nil {
		t.Fatal(err)
	}
}

func TestNames(t *testing.T) {
	for s, want := range map[string]bool{"a/b": true, "a/b.c-d_e": true, "a/..": false, "a/.": false, "a/b/c": false, "a": false, "a/b.git": false,
		"-a/b": false, "a/b?x=1": false, "a/b#c": false, "a@evil.com/b": false, "../b": false, "a/%2e%2e": false} {
		if GoodRepo(s) != want {
			t.Errorf("%q", s)
		}
	}
}

func TestBlocked(t *testing.T) {
	p := []string{"src/dolphin/", "include/*.inc", "src/main.c", "lib/**", "src/*/gen_*.c"}
	for file, want := range map[string]bool{"src/dolphin/os/OS.c": true, "SRC/Dolphin/x.c": true, "src/dolphin2/x.c": false, "include/a.inc": true,
		"include/b/a.inc": false, "src/main.c": true, "src/main.cpp": false, "lib/a/b": true, "src/game/gen_x.c": true, "src/game/x.c": false} {
		if Blocked(p, file) != want {
			t.Errorf("%s", file)
		}
	}
}

// The published schema, the documentation and this package describe the same file.
func TestSchemaAndDocsAgree(t *testing.T) {
	b, err := os.ReadFile("../../site/decompquest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Pattern  string `json:"pattern"`
			Maximum  int    `json:"maximum"`
			MaxItems int    `json:"maxItems"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	docs, err := os.ReadFile("../../docs/team-file.md")
	if err != nil {
		t.Fatal(err)
	}
	kind := reflect.TypeOf(File{})
	for i := 0; i < kind.NumField(); i++ {
		name, _, _ := strings.Cut(kind.Field(i).Tag.Get("json"), ",")
		if _, ok := schema.Properties[name]; !ok {
			t.Errorf("the schema does not know %q", name)
		}
		if name != "$schema" && !strings.Contains(string(docs), "`"+name+"`") {
			t.Errorf("the documentation does not explain %q", name)
		}
	}
	if len(schema.Properties) != kind.NumField() {
		t.Error("the schema has entries the parser refuses")
	}
	p := schema.Properties
	if p["maxOpen"].Maximum != MaxOpen || p["batch"].Maximum != MaxBatch || p["doNotTouch"].MaxItems != 30 || p["rules"].MaxItems != 10 ||
		p["branchPrefix"].Pattern != prefixRe.String() || p["targetBranch"].Pattern != branchRe.String() || p["version"].Pattern != versionRe.String() {
		t.Error("the schema and the parser have different limits")
	}
}
