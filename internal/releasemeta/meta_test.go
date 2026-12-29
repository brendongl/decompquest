package releasemeta

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestRejectMalformedTrailer(t *testing.T) {
	for _, n := range []uint32{0, 4097, 0xffffffff, 1} {
		p := filepath.Join(t.TempDir(), "app")
		b := append([]byte("raw"), make([]byte, 4)...)
		binary.BigEndian.PutUint32(b[3:], n)
		b = append(b, Footer...)
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		if !Present(p) {
			t.Fatal("footer not detected")
		}
		if _, err := Read(p); err == nil {
			t.Fatal("malformed metadata accepted")
		}
	}
}

func TestWithoutAuthenticode(t *testing.T) {
	raw := make([]byte, 1032)
	copy(raw, "MZ")
	binary.LittleEndian.PutUint32(raw[60:], 128)
	copy(raw[128:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(raw[152:], 0x20b)
	copy(raw[1024:], "program!")
	if got, err := WithoutAuthenticode(raw); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("unsigned program changed")
	}
	signed := bytes.Clone(raw)
	binary.LittleEndian.PutUint32(signed[152+64:], 0xabcdef)
	binary.LittleEndian.PutUint32(signed[152+112+32:], uint32(len(raw)))
	binary.LittleEndian.PutUint32(signed[152+112+36:], 16)
	signed = append(signed, make([]byte, 16)...)
	if got, err := WithoutAuthenticode(signed); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("signature not removed cleanly: %v", err)
	}
	if _, err := WithoutAuthenticode(append(signed, 1)); err == nil {
		t.Fatal("accepted bytes hidden after the signature")
	}
}
