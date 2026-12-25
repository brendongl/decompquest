package ghpr

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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
