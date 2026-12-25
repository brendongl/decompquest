package projcheck

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/teamfile"
)

// DQ_LIVE="owner/a owner/b" go test ./internal/projcheck -run Live -v   reads real repositories, nothing else.
func TestLive(t *testing.T) {
	names := strings.Fields(os.Getenv("DQ_LIVE"))
	if len(names) == 0 {
		t.Skip("reads real repositories only when asked")
	}
	g := NewGitHub(os.Getenv("GITHUB_TOKEN"))
	for _, n := range names {
		f, err := g.Inspect(n, "")
		if err != nil {
			t.Errorf("%s: %v", n, err)
			continue
		}
		if f.Team == nil { // as if the team had just added a file with only a yes
			n := 3
			f.Team, f.TeamProblem = &teamfile.File{AcceptsAI: true, Claim: "none", MaxOpen: &n, Batch: &n}, ""
		}
		check, err := CheckConfigure(context.Background(), "python3", f.Configure)
		if err != nil {
			t.Error(err)
		}
		config, err := g.ConfigProblem(f)
		if err != nil {
			t.Error(err)
		}
		v := Decide(f, check, config, Known{})
		b, _ := json.Marshal(f)
		d, _ := json.MarshalIndent(v, "", " ")
		t.Logf("%s\n%s", b, d)
	}
}
