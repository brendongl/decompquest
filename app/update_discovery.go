package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const updateReleasesURL = "https://api.github.com/repos/brendongl/decompquest/releases?per_page=20"

type updateRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

func readUpdateResponse(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "DecompQuest-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("Could not reach the update server. Your app is unchanged; try again later.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Update check unavailable (server status %d). Your app is unchanged.", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("The update check was interrupted. Your app is unchanged.")
	}
	if int64(len(b)) > limit {
		return nil, errors.New("The update server response exceeds the safety limit.")
	}
	return b, nil
}

// GitHub metadata locates a manifest, but never authorizes an installation.
// Each candidate is independently signed, version-bound and sequence-checked.
// One bounded page and at most twenty bounded manifests prevent unbounded work.
func discoverUpdateEnvelope(ctx context.Context, client *http.Client, key ed25519.PublicKey, current uint64, preview bool, now time.Time) ([]byte, updateManifest, error) {
	var best updateManifest
	var envelope []byte
	if len(key) != ed25519.PublicKeySize {
		return nil, best, errors.New("Automatic updates are not configured in this build.")
	}
	b, err := readUpdateResponse(ctx, client, updateReleasesURL, 1<<20)
	if err != nil {
		return nil, best, err
	}
	var releases []updateRelease
	if err := json.Unmarshal(b, &releases); err != nil || len(releases) > 20 {
		return nil, best, errors.New("The update release list is invalid or too large.")
	}
	seen := map[string]bool{}
	var candidateErr error
	reject := func(err error) {
		if candidateErr == nil {
			candidateErr = err
		}
	}
releasesLoop:
	for _, release := range releases {
		if release.Draft || release.Prerelease != preview {
			continue
		}
		if !updateVersionPattern.MatchString(release.Tag) {
			continue
		}
		// Tags and GitHub's channel marker must agree; stable clients must not
		// silently switch to prerelease code after a metadata-only change.
		if strings.Contains(release.Tag, "-") != release.Prerelease {
			continue
		}
		manifestURL := ""
		for _, a := range release.Assets {
			if a.Name != "update-manifest.json" {
				continue
			}
			if manifestURL != "" || a.Size <= 0 || a.Size > 256<<10 || a.URL != "https://github.com/brendongl/decompquest/releases/download/"+release.Tag+"/update-manifest.json" || !officialUpdateAssetURL(a.URL, release.Tag) {
				reject(errors.New("The update manifest location is not a valid official release asset."))
				continue releasesLoop
			}
			manifestURL = a.URL
		}
		if manifestURL == "" || seen[manifestURL] {
			continue
		}
		seen[manifestURL] = true
		raw, err := readUpdateResponse(ctx, client, manifestURL, 256<<10)
		if err != nil {
			reject(err)
			continue
		}
		m, err := verifyUpdateManifest(raw, key, current, now)
		if m.Version != release.Tag {
			reject(errors.New("The signed update version does not match its GitHub release."))
			continue
		}
		if errors.Is(err, errNoNewerUpdate) {
			continue
		}
		if err != nil {
			reject(err)
			continue
		}
		if m.Sequence > best.Sequence {
			best, envelope = m, raw
		}
	}
	if envelope == nil {
		if candidateErr != nil {
			return nil, best, candidateErr
		}
		return nil, best, errNoNewerUpdate
	}
	// An unusable historical entry must not hide an independently verified,
	// unexpired newer release. Rejected candidates never authorize installation.
	return envelope, best, nil
}
