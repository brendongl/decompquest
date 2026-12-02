package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Make a stored RAR4 from arbitrary synthetic bytes, never from game data.
func syntheticRAR(t *testing.T, name string, data []byte) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("Rar!\x1a\x07\x00")
	block := func(kind byte, flags uint16, body []byte) {
		h := make([]byte, 7)
		h[2] = kind
		binary.LittleEndian.PutUint16(h[3:], flags)
		binary.LittleEndian.PutUint16(h[5:], uint16(7+len(body)))
		h = append(h, body...)
		binary.LittleEndian.PutUint16(h, uint16(crc32.ChecksumIEEE(h[2:])))
		b.Write(h)
	}
	block(0x73, 0, make([]byte, 6))
	file := make([]byte, 25)
	binary.LittleEndian.PutUint32(file, uint32(len(data)))
	binary.LittleEndian.PutUint32(file[4:], uint32(len(data)))
	file[8] = 3
	binary.LittleEndian.PutUint32(file[9:], crc32.ChecksumIEEE(data))
	file[17], file[18] = 20, 0x30
	binary.LittleEndian.PutUint16(file[19:], uint16(len(name)))
	binary.LittleEndian.PutUint32(file[21:], 0100644)
	block(0x74, 0x8000, append(file, name...))
	b.Write(data)
	block(0x7b, 0, nil)
	p := filepath.Join(t.TempDir(), "fixture.rar")
	if err := os.WriteFile(p, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRARStoredCandidate(t *testing.T) {
	data := []byte("synthetic game file, not copyrighted data")
	path := syntheticRAR(t, "../../outside.dol", data)
	root := t.TempDir()
	paths, err := unpackRAR(context.Background(), path, root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || filepath.Dir(paths[0]) != root || filepath.Base(paths[0]) == "outside.dol" {
		t.Fatalf("unsafe paths: %v", paths)
	}
	got, err := os.ReadFile(paths[0])
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("payload: %q %v", got, err)
	}
}

func TestRARLimitIncludesIgnoredMembers(t *testing.T) {
	path := syntheticRAR(t, "ignored.txt", bytes.Repeat([]byte("x"), 101))
	if _, err := unpackRAR(context.Background(), path, t.TempDir(), 100); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("limit not enforced: %v", err)
	}
}

func TestRARCancelled(t *testing.T) {
	path := syntheticRAR(t, "game.dol", []byte("fake"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := unpackRAR(ctx, path, t.TempDir(), 100); err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestRARCorruptData(t *testing.T) {
	path := syntheticRAR(t, "game.dol", []byte("payload"))
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(b, []byte("payload"))
	b[i] ^= 0xff
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := unpackRAR(context.Background(), path, t.TempDir(), 100); err == nil {
		t.Fatal("corrupt CRC accepted")
	}
}

func TestRARPasswordAndMultipartMessages(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag uint16
		want string
	}{
		{"encrypted", 0x4, "password protected"},
		{"split", 0x2, "split into"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := syntheticRAR(t, "game.dol", []byte("fake"))
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Signature (7) plus main header (13): first file header.
			h := b[20:]
			binary.LittleEndian.PutUint16(h[3:], 0x8000|tc.flag)
			size := binary.LittleEndian.Uint16(h[5:])
			binary.LittleEndian.PutUint16(h, uint16(crc32.ChecksumIEEE(h[2:size])))
			if err := os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			_, err = unpackRAR(context.Background(), path, t.TempDir(), 100)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %s, got %v", tc.want, err)
			}
		})
	}
}
