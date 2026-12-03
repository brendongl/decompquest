// Package releasemeta checks packaging consistency, not source authenticity.
package releasemeta

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
)

const Footer = "DQRELEASEMETA01!"

func Present(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 16 {
		return false
	}
	b := make([]byte, 16)
	_, err = f.ReadAt(b, st.Size()-16)
	return err == nil && string(b) == Footer
}

type Metadata struct {
	Schema      int    `json:"schema"`
	RawSHA256   string `json:"rawSHA256"`
	PublicKey   string `json:"publicKey"`
	Sequence    uint64 `json:"sequence"`
	Version     string `json:"version"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	VCSRevision string `json:"vcsRevision"`
}

func Read(path string) (Metadata, error) {
	var m Metadata
	bad := errors.New("release metadata is missing, invalid, or does not match the executable")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 21 || info.Size() > 128<<20 {
		return m, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer f.Close()
	snapshot, err := io.ReadAll(io.LimitReader(f, (128<<20)+1))
	if err != nil || int64(len(snapshot)) != info.Size() {
		return m, bad
	}
	return ReadBytes(snapshot)
}

// ReadBytes validates only this snapshot; it never reopens a mutable path.
func ReadBytes(snapshot []byte) (Metadata, error) {
	var m Metadata
	bad := errors.New("release metadata is missing, invalid, or does not match the executable")
	size := int64(len(snapshot))
	if size < 21 || size > 128<<20 {
		return m, bad
	}
	f := bytes.NewReader(snapshot)
	tail := make([]byte, 20)
	if _, err := f.ReadAt(tail, size-20); err != nil || string(tail[4:]) != Footer {
		return m, bad
	}
	n := int64(binary.BigEndian.Uint32(tail[:4]))
	rawSize := size - 20 - n
	if n < 1 || n > 4096 || rawSize < 1 {
		return m, bad
	}
	data := make([]byte, n)
	if _, err := f.ReadAt(data, rawSize); err != nil {
		return m, bad
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	// Reject duplicate fields: different JSON readers must not disagree about
	// which packaging settings were signed.
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return m, bad
	}
	seen := map[string]bool{}
	allowed := map[string]bool{"schema": true, "rawSHA256": true, "publicKey": true, "sequence": true, "version": true, "os": true, "arch": true, "vcsRevision": true}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] || !allowed[name] {
			return m, bad
		}
		seen[name] = true
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return m, bad
		}
	}
	if _, err := dec.Token(); err != nil {
		return m, bad
	}
	dec = json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF || m.Schema != 1 || len(m.RawSHA256) != 64 {
		return m, bad
	}
	h := sha256.New()
	if count, err := io.Copy(h, io.NewSectionReader(f, 0, rawSize)); err != nil || count != rawSize || hex.EncodeToString(h.Sum(nil)) != m.RawSHA256 {
		return m, bad
	}
	// Reject nested trailers rather than allowing several competing records.
	if rawSize >= 16 {
		b := make([]byte, 16)
		f.ReadAt(b, rawSize-16)
		if string(b) == Footer {
			return m, bad
		}
	}
	bi, err := buildinfo.Read(f)
	if err != nil {
		return m, bad
	}
	s := map[string]string{}
	for _, v := range bi.Settings {
		s[v.Key] = v.Value
	}
	if s["GOOS"] != m.OS || s["GOARCH"] != m.Arch || s["vcs.modified"] != "false" || s["vcs.revision"] == "" || s["vcs.revision"] != m.VCSRevision {
		return m, bad
	}
	return m, nil
}
