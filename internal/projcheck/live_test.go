package projcheck

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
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
		b, _ := json.Marshal(f)
		config, err := g.ConfigProblem(f)
		t.Logf("%s\n  strange %q\n  changed %q\n  game files %q\n  config %q %v", b, f.Look.Strange, f.Look.Changed, f.Look.GameFiles, config, err)
	}
}
