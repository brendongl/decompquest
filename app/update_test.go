package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func updateFixture(t *testing.T) (updateManifest, []byte, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := []byte("test executable contents")
	h := sha256.Sum256(b)
	m := updateManifest{Version: "v1.2.3", Sequence: 12, Expires: time.Now().Add(time.Hour), Assets: []updateAsset{{OS: "windows", Arch: "amd64", URL: "https://github.com/brendongl/decompquest/releases/download/v1.2.3/DecompQuest.exe", Size: int64(len(b)), SHA256: hex.EncodeToString(h[:])}}}
	return m, b, pub, priv
}
func signTestUpdate(t *testing.T, m updateManifest, priv ed25519.PrivateKey) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	r, err := json.Marshal(signedUpdate{Payload: base64.StdEncoding.EncodeToString(b), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func TestUpdateManifestSecurity(t *testing.T) {
	m, _, pub, priv := updateFixture(t)
	if _, err := verifyUpdateManifest(signTestUpdate(t, m, priv), pub, 11, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*updateManifest)
	}{
		{"rollback", func(m *updateManifest) { m.Sequence = 11 }},
		{"expired", func(m *updateManifest) { m.Expires = time.Now().Add(-time.Hour) }},
		{"invalid version", func(m *updateManifest) { m.Version = "../../bad" }},
		{"wrong repository", func(m *updateManifest) {
			m.Assets[0].URL = "https://github.com/attacker/decompquest/releases/download/v1.2.3/app"
		}},
		{"wrong release", func(m *updateManifest) {
			m.Assets[0].URL = "https://github.com/brendongl/decompquest/releases/download/v1.2.2/app"
		}},
		{"oversized", func(m *updateManifest) { m.Assets[0].Size = maxUpdateBytes + 1 }},
		{"invalid hash", func(m *updateManifest) { m.Assets[0].SHA256 = "abc" }},
		{"duplicate platform", func(m *updateManifest) { m.Assets = append(m.Assets, m.Assets[0]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyM := m
			copyM.Assets = append([]updateAsset(nil), m.Assets...)
			tc.mutate(&copyM)
			if _, err := verifyUpdateManifest(signTestUpdate(t, copyM, priv), pub, 11, time.Now()); err == nil {
				t.Fatal("unsafe manifest accepted")
			}
		})
	}
	_, _, wrong, _ := updateFixture(t)
	if _, err := verifyUpdateManifest(signTestUpdate(t, m, priv), wrong, 11, time.Now()); err == nil {
		t.Fatal("wrong signer accepted")
	}
	if _, err := verifyUpdateManifest(signTestUpdate(t, m, priv), nil, 11, time.Now()); err == nil {
		t.Fatal("missing signer accepted")
	}
}
func TestUpdateURLRestrictions(t *testing.T) {
	for _, raw := range []string{
		"http://github.com/brendongl/decompquest/releases/download/v1.2.3/app",
		"https://github.com:443/brendongl/decompquest/releases/download/v1.2.3/app",
		"https://user@github.com/brendongl/decompquest/releases/download/v1.2.3/app",
		"https://github.com/brendongl/decompquest/releases/download/v1.2.3/../app",
		"https://github.com/brendongl/decompquest/releases/download/v1.2.3/%2e%2e",
		"https://github.com/brendongl/decompquest/releases/download/v1.2.3/app?url=evil",
	} {
		if officialUpdateAssetURL(raw, "v1.2.3") {
			t.Errorf("accepted %s", raw)
		}
	}
}
func TestUpdateStagingChecksAndCancellation(t *testing.T) {
	m, b, _, _ := updateFixture(t)
	for _, tc := range []struct {
		name     string
		contents []byte
		cancel   bool
		wantOK   bool
	}{
		{"correct", b, false, true}, {"short", b[:3], false, false}, {"oversized", append(append([]byte(nil), b...), 1), false, false}, {"wrong hash", bytes.Repeat([]byte("x"), len(b)), false, false}, {"cancelled", b, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			p, err := stageUpdateReader(ctx, bytes.NewReader(tc.contents), m.Assets[0], root)
			if (err == nil) != tc.wantOK {
				t.Fatalf("path=%s err=%v", p, err)
			}
			if !tc.wantOK {
				entries, _ := os.ReadDir(root)
				if len(entries) != 0 {
					t.Fatal("failed stage left temporary data")
				}
			}
		})
	}
}
func TestUpdateReplacementAndRollback(t *testing.T) {
	m, b, _, _ := updateFixture(t)
	for _, tc := range []struct {
		name      string
		paused    bool
		failStart bool
	}{{"success", true, false}, {"startup failure", true, true}, {"working", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			exe := filepath.Join(root, "app.exe")
			if err := os.WriteFile(exe, []byte("previous app"), 0700); err != nil {
				t.Fatal(err)
			}
			candidate, err := stageUpdateReader(context.Background(), bytes.NewReader(b), m.Assets[0], root)
			if err != nil {
				t.Fatal(err)
			}
			called := false
			err = replaceUpdate(exe, candidate, m.Assets[0], tc.paused, func() error {
				called = true
				if tc.failStart {
					return errors.New("startup rejected")
				}
				return nil
			})
			got, _ := os.ReadFile(exe)
			if tc.paused && !tc.failStart {
				if err != nil || !bytes.Equal(got, b) {
					t.Fatalf("successful update: %v %q", err, got)
				}
				old, _ := os.ReadFile(exe + ".previous")
				if string(old) != "previous app" {
					t.Fatal("backup lost")
				}
			} else {
				if err == nil || string(got) != "previous app" {
					t.Fatalf("old app not preserved: %v %q", err, got)
				}
			}
			if !tc.paused && called {
				t.Fatal("started during work")
			}
		})
	}
}
func TestUpdateTamperingBeforeInstall(t *testing.T) {
	m, b, _, _ := updateFixture(t)
	root := t.TempDir()
	exe := filepath.Join(root, "app")
	os.WriteFile(exe, []byte("old"), 0700)
	candidate, err := stageUpdateReader(context.Background(), bytes.NewReader(b), m.Assets[0], root)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(candidate, bytes.Repeat([]byte("x"), len(b)), 0600)
	if err := replaceUpdate(exe, candidate, m.Assets[0], true, func() error { t.Fatal("tampered candidate started"); return nil }); err == nil {
		t.Fatal("tamper accepted")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old" {
		t.Fatal("original changed")
	}
}
