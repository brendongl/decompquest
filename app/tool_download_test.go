package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type toolDownloadTransport func(*http.Request) (*http.Response, error)

func (f toolDownloadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixtureToolClient(t *testing.T, transport toolDownloadTransport) {
	t.Helper()
	old := httpc
	httpc = &http.Client{Transport: transport}
	t.Cleanup(func() { httpc = old })
}

func assertToolDirectory(t *testing.T, dir, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "tool"))
	if err != nil || string(b) != want {
		t.Fatalf("destination: %q %v", b, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "tool" {
		t.Fatalf("temporary file leaked: %v", entries)
	}
}

func TestToolDownloadSuccess(t *testing.T) {
	fixtureToolClient(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.Header.Get("User-Agent") == "" {
			t.Fatal("invalid download request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("synthetic binary")), Header: make(http.Header)}, nil
	})
	dir := t.TempDir()
	if err := downloadContext(context.Background(), "https://fixture.invalid/tool", filepath.Join(dir, "tool")); err != nil {
		t.Fatal(err)
	}
	assertToolDirectory(t, dir, "synthetic binary")
}

func TestToolDownloadHTTPFailurePreservesDestination(t *testing.T) {
	fixtureToolClient(t, func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Status: "503 Service Unavailable", Body: io.NopCloser(strings.NewReader("failed")), Header: make(http.Header)}, nil
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := downloadContext(context.Background(), "https://fixture.invalid/tool", filepath.Join(dir, "tool")); err == nil {
		t.Fatal("HTTP failure accepted")
	}
	assertToolDirectory(t, dir, "old")
}

type cancelledToolBody struct {
	ctx    context.Context
	cancel context.CancelFunc
	wrote  bool
	closed bool
}

func (b *cancelledToolBody) Read(p []byte) (int, error) {
	if !b.wrote {
		b.wrote = true
		n := copy(p, "partial")
		b.cancel()
		return n, nil
	}
	return 0, b.ctx.Err()
}
func (b *cancelledToolBody) Close() error { b.closed = true; return nil }

func TestToolDownloadCancellationPreservesDestinationAndCleansTemp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &cancelledToolBody{ctx: ctx, cancel: cancel}
	fixtureToolClient(t, func(req *http.Request) (*http.Response, error) {
		if req.Context() != ctx {
			t.Fatal("download did not propagate context")
		}
		return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header)}, nil
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	err := downloadContext(ctx, "https://fixture.invalid/tool", filepath.Join(dir, "tool"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if !body.closed || !body.wrote {
		t.Fatal("response not consumed/closed")
	}
	assertToolDirectory(t, dir, "old")
}

func TestToolDownloadCancelledBeforeResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fixtureToolClient(t, func(req *http.Request) (*http.Response, error) { return nil, req.Context().Err() })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := downloadContext(ctx, "https://fixture.invalid/tool", filepath.Join(dir, "tool")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	assertToolDirectory(t, dir, "old")
}
