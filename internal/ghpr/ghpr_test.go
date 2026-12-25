package ghpr

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSubmitInlinesTextAndPreservesBinary(t *testing.T) {
	empty, binary := "", "\x00\xff\xc3\x28"
	files := map[string]*string{"empty.c": &empty, "binary": &binary}
	for i := 0; i < 200; i++ {
		n := strconv.Itoa(i)
		content := "// café 雪 <&>\r\nconst char *name = \"" + n + "\";\n"
		files["src/"+n+".c"] = &content
	}
	var trees, blobs int
	client := &Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := "{}"
		switch r.Method + " " + r.URL.Path {
		case "GET /user":
			body = `{"login":"me"}`
		case "POST /repos/them/game/forks":
			body = `{"full_name":"me/game"}`
		case "GET /repos/me/game/git/ref/heads/b":
			body = `{"object":{"sha":"head"}}`
		case "GET /repos/me/game/git/commits/head":
			body = `{"tree":{"sha":"base"}}`
		case "POST /repos/me/game/git/blobs":
			blobs++
			var in struct{ Content, Encoding string }
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Fatal(err)
			}
			if in.Encoding != "base64" || in.Content != base64.StdEncoding.EncodeToString([]byte(binary)) {
				t.Fatalf("unexpected blob: %+v", in)
			}
			body = `{"sha":"binary-sha"}`
		case "POST /repos/me/game/git/trees":
			trees++
			var in struct {
				Base string           `json:"base_tree"`
				Tree []map[string]any `json:"tree"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Fatal(err)
			}
			if in.Base != "base" || len(in.Tree) != len(files) {
				t.Fatalf("tree base %q, entries %d, want base and %d", in.Base, len(in.Tree), len(files))
			}
			seen := map[string]bool{}
			for _, e := range in.Tree {
				path, _ := e["path"].(string)
				if files[path] == nil || seen[path] || e["type"] != "blob" || e["mode"] != "100644" {
					t.Fatalf("unexpected tree entry: %v", e)
				}
				seen[path] = true
				content, inline := e["content"]
				sha, referenced := e["sha"]
				if path == "binary" {
					if inline || sha != "binary-sha" {
						t.Fatalf("binary must reference its blob: %v", e)
					}
				} else if referenced || content != *files[path] {
					t.Fatalf("wrong inline content: %v", e)
				}
			}
			body = `{"sha":"tree"}`
		case "POST /repos/me/game/git/commits":
			body = `{"sha":"commit"}`
		case "GET /repos/them/game/pulls":
			body = `[{"html_url":"u","number":1}]`
		case "GET /repos/me/game", "POST /repos/me/game/merge-upstream", "PATCH /repos/me/game/git/refs/heads/b":
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	if _, err := client.Submit(Submission{Upstream: "them/game", BaseBranch: "main", Branch: "b", Files: files}); err != nil {
		t.Fatal(err)
	}
	if trees != 1 || blobs != 1 {
		t.Fatalf("got %d trees and %d blobs, want one tree and only the binary blob", trees, blobs)
	}
}

// A second batch on an open pull request repeats the earlier batch's deletions.
func TestStackedBatchSkipsFilesAlreadyDeleted(t *testing.T) {
	var paths []string
	client := &Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := 200, "{}"
		switch p := r.URL.Path; {
		case p == "/user":
			body = `{"login":"me"}`
		case strings.HasSuffix(p, "/forks"):
			body = `{"full_name":"me/game"}`
		case strings.Contains(p, "/contents/best/gone.c"):
			status, body = 404, `{"message":"Not Found"}`
		case strings.Contains(p, "/git/ref/heads/"):
			body = `{"object":{"sha":"head"}}`
		case r.Method == "POST" && strings.HasSuffix(p, "/git/trees"):
			var in struct {
				Tree []struct {
					Path string `json:"path"`
				} `json:"tree"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			for _, e := range in.Tree {
				paths = append(paths, e.Path)
			}
		case strings.HasSuffix(p, "/pulls"):
			body = `[{"html_url":"u","number":1}]`
		}
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	client.HTTP.Transport = withStatusLine(client.HTTP.Transport)
	_, err := client.Submit(Submission{Upstream: "them/game", BaseBranch: "main", Branch: "b",
		Files: map[string]*string{"best/gone.c": nil, "best/there.c": nil}})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "best/there.c" {
		t.Fatalf("tree entries: %v", paths)
	}
}

// Real responses carry the number in Status ("404 Not Found"), which the client's errors quote.
func withStatusLine(next http.RoundTripper) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		resp, err := next.RoundTrip(r)
		if err == nil {
			resp.Status = strconv.Itoa(resp.StatusCode) + " " + resp.Status
		}
		return resp, err
	})
}
