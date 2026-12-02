package releasemeta

import (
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
