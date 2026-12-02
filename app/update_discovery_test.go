package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type updateFixtureTransport func(*http.Request) (*http.Response, error)

func (f updateFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func updateDiscoveryClient(t *testing.T, releases []updateRelease, manifests map[string][]byte) *http.Client {
	t.Helper()
	listing, err := json.Marshal(releases)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: updateFixtureTransport(func(r *http.Request) (*http.Response, error) {
		var b []byte
		if r.URL.String() == updateReleasesURL {
			b = listing
		} else {
			var ok bool
			b, ok = manifests[r.URL.String()]
			if !ok {
				t.Fatalf("unexpected network request %s", r.URL.String())
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Header: make(http.Header), Request: r}, nil
	})}
}
func releaseFixture(tag string, preview, draft bool, raw []byte) updateRelease {
	r := updateRelease{Tag: tag, Prerelease: preview, Draft: draft}
	r.Assets = append(r.Assets, struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	}{"update-manifest.json", "https://github.com/brendongl/decompquest/releases/download/" + tag + "/update-manifest.json", int64(len(raw))})
	return r
}
func TestUpdateDiscoveryPreviewAndHighestSequence(t *testing.T) {
	m, _, pub, priv := updateFixture(t)
	m.Version = "v1.2.3-preview.1"
	m.Assets[0].URL = "https://github.com/brendongl/decompquest/releases/download/" + m.Version + "/app.exe"
	raw := signTestUpdate(t, m, priv)
	newer := m
	newer.Assets = append([]updateAsset(nil), m.Assets...)
	newer.Version = "v1.2.3-preview.2"
	newer.Sequence = 14
	newer.Assets[0].URL = "https://github.com/brendongl/decompquest/releases/download/" + newer.Version + "/app.exe"
	nextRaw := signTestUpdate(t, newer, priv)
	r1 := releaseFixture(m.Version, true, false, raw)
	r2 := releaseFixture(newer.Version, true, false, nextRaw)
	// Draft and stable entries are never fetched by a preview client. Listing
	// order is deliberately opposite the signed sequence ordering.
	client := updateDiscoveryClient(t, []updateRelease{releaseFixture("v9.0.0", false, false, raw), r1, releaseFixture("v8.0.0-preview.1", true, true, raw), r2}, map[string][]byte{r1.Assets[0].URL: raw, r2.Assets[0].URL: nextRaw})
	_, got, err := discoverUpdateEnvelope(context.Background(), client, pub, 11, true, time.Now())
	if err != nil || got.Sequence != 14 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
func TestUpdateDiscoveryStableAndCurrent(t *testing.T) {
	m, _, pub, priv := updateFixture(t)
	m.Expires = time.Now().Add(-time.Hour)
	raw := signTestUpdate(t, m, priv)
	r := releaseFixture(m.Version, false, false, raw)
	client := updateDiscoveryClient(t, []updateRelease{r, releaseFixture("v9.0.0-preview.1", true, false, raw)}, map[string][]byte{r.Assets[0].URL: raw})
	if _, _, err := discoverUpdateEnvelope(context.Background(), client, pub, m.Sequence, false, time.Now()); !errors.Is(err, errNoNewerUpdate) {
		t.Fatalf("current release should be non-installable/up-to-date: %v", err)
	}
	if _, _, err := discoverUpdateEnvelope(context.Background(), client, pub, m.Sequence-1, false, time.Now()); err == nil || errors.Is(err, errNoNewerUpdate) {
		t.Fatalf("newer expired release should fail: %v", err)
	}
}
func TestUpdateDiscoveryRejectsForeignAsset(t *testing.T) {
	m, _, pub, priv := updateFixture(t)
	raw := signTestUpdate(t, m, priv)
	r := releaseFixture(m.Version, false, false, raw)
	r.Assets[0].URL = "https://github.com/other/repo/releases/download/" + m.Version + "/update-manifest.json"
	client := updateDiscoveryClient(t, []updateRelease{r}, nil)
	if _, _, err := discoverUpdateEnvelope(context.Background(), client, pub, 11, false, time.Now()); err == nil {
		t.Fatal("foreign asset accepted")
	}
}
func TestUpdateDiscoveryRejectsUnsignedAndVersionMismatch(t *testing.T) {
	m, _, pub, priv := updateFixture(t)
	for _, tc := range []struct {
		name string
		raw  []byte
	}{{"unsigned", []byte(`{"payload":"e30=","signature":""}`)}, {"wrong version", signTestUpdate(t, m, priv)}} {
		t.Run(tc.name, func(t *testing.T) {
			r := releaseFixture("v2.0.0", false, false, tc.raw)
			client := updateDiscoveryClient(t, []updateRelease{r}, map[string][]byte{r.Assets[0].URL: tc.raw})
			if _, _, err := discoverUpdateEnvelope(context.Background(), client, pub, 11, false, time.Now()); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
}
func TestUpdateDiscoveryResponseBound(t *testing.T) {
	_, _, pub, _ := updateFixture(t)
	client := &http.Client{Transport: updateFixtureTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", (1<<20)+1)))}, nil
	})}
	if _, _, err := discoverUpdateEnvelope(context.Background(), client, pub, 11, true, time.Now()); err == nil {
		t.Fatal("oversized API response accepted")
	}
}
