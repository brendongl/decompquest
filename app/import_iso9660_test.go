package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ps2TestSerial = "SLUS_123.45"
const ps2TestRoot = 20 * ps2ISOSectorSize
const ps2TestEntry = ps2TestRoot + 68

func ps2TestBoth32(dst []byte, v uint32) {
	binary.LittleEndian.PutUint32(dst[:4], v)
	binary.BigEndian.PutUint32(dst[4:8], v)
}

func ps2TestBoth16(dst []byte, v uint16) {
	binary.LittleEndian.PutUint16(dst[:2], v)
	binary.BigEndian.PutUint16(dst[2:4], v)
}

func ps2TestRecord(name string, extent, size uint32, flags byte) []byte {
	n := 33 + len(name)
	if n%2 != 0 {
		n++
	}
	b := make([]byte, n)
	b[0], b[25], b[32] = byte(n), flags, byte(len(name))
	ps2TestBoth32(b[2:10], extent)
	ps2TestBoth32(b[10:18], size)
	ps2TestBoth16(b[28:32], 1)
	copy(b[33:], name)
	return b
}

func ps2TestISO(name string) []byte {
	b := make([]byte, 32*ps2ISOSectorSize)
	pvd := b[16*ps2ISOSectorSize : 17*ps2ISOSectorSize]
	pvd[0], pvd[6], pvd[881] = 1, 1, 1
	copy(pvd[1:6], "CD001")
	ps2TestBoth32(pvd[80:88], 32)
	ps2TestBoth16(pvd[120:124], 1)
	ps2TestBoth16(pvd[124:128], 1)
	ps2TestBoth16(pvd[128:132], ps2ISOSectorSize)
	copy(pvd[156:190], ps2TestRecord("\x00", 20, ps2ISOSectorSize, 2))
	copy(b[ps2TestRoot:], ps2TestRecord("\x00", 20, ps2ISOSectorSize, 2))
	copy(b[ps2TestRoot+34:], ps2TestRecord("\x01", 20, ps2ISOSectorSize, 2))
	copy(b[ps2TestEntry:], ps2TestRecord(name, 24, 7, 0))
	copy(b[24*ps2ISOSectorSize:], []byte("fixtureDO NOT INCLUDE ADJACENT BYTES"))
	return b
}

func ps2TestWriteISO(t *testing.T, b []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synthetic.iso")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPS2ExecutableFromISOBoundedAndOwned(t *testing.T) {
	for _, name := range []string{ps2TestSerial, ps2TestSerial + ";1", strings.ToLower(ps2TestSerial) + ";1"} {
		t.Run(name, func(t *testing.T) {
			r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, ps2TestISO(name)), ps2TestSerial)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			got, err := io.ReadAll(r)
			if err != nil || string(got) != "fixture" {
				t.Fatalf("got %q, %v", got, err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := r.(*ps2ISOExecutableReader).file.Stat(); err == nil {
				t.Fatalf("Close did not close the source file: %v", err)
			}
		})
	}
}

func TestPS2ExecutableFromISORejectsBrokenOrUnsupportedImages(t *testing.T) {
	const p = 16 * ps2ISOSectorSize
	tests := []struct {
		name string
		edit func([]byte) []byte
	}{
		{"short image", func(b []byte) []byte { return b[:20] }},
		{"wrong format", func(b []byte) []byte { b[p+1] = 'X'; return b }},
		{"wrong descriptor type", func(b []byte) []byte { b[p] = 0; return b }},
		{"wrong descriptor version", func(b []byte) []byte { b[p+6] = 2; return b }},
		{"wrong file structure version", func(b []byte) []byte { b[p+881] = 2; return b }},
		{"volume endian mismatch", func(b []byte) []byte { b[p+84]++; return b }},
		{"sector endian mismatch", func(b []byte) []byte { b[p+130]++; return b }},
		{"volume set endian mismatch", func(b []byte) []byte { b[p+122]++; return b }},
		{"volume sequence endian mismatch", func(b []byte) []byte { b[p+126]++; return b }},
		{"wrong sectors", func(b []byte) []byte { ps2TestBoth16(b[p+128:], 512); return b }},
		{"multiple volumes", func(b []byte) []byte { ps2TestBoth16(b[p+120:], 2); return b }},
		{"truncated volume", func(b []byte) []byte { return b[:len(b)-1] }},
		{"too small volume", func(b []byte) []byte { ps2TestBoth32(b[p+80:], 16); return b }},
		{"invalid root record", func(b []byte) []byte { b[p+156] = 33; return b }},
		{"root not directory", func(b []byte) []byte { b[p+156+25] = 0; return b }},
		{"root wrong name", func(b []byte) []byte { b[p+156+33] = 1; return b }},
		{"root attribute", func(b []byte) []byte { b[p+156+1] = 1; return b }},
		{"root interleaved", func(b []byte) []byte { b[p+156+26] = 1; return b }},
		{"root empty", func(b []byte) []byte { ps2TestBoth32(b[p+156+10:], 0); return b }},
		{"root fractional sector", func(b []byte) []byte { ps2TestBoth32(b[p+156+10:], 2047); return b }},
		{"record short", func(b []byte) []byte { b[ps2TestEntry] = 15; return b }},
		{"record bad name length", func(b []byte) []byte { b[ps2TestEntry+32] = 250; return b }},
		{"record empty name", func(b []byte) []byte { b[ps2TestEntry+32] = 0; return b }},
		{"record filename padding", func(b []byte) []byte { b[ps2TestEntry+33+len(ps2TestSerial)] = 1; return b }},
		{"record extent endian mismatch", func(b []byte) []byte { b[ps2TestEntry+6]++; return b }},
		{"record size endian mismatch", func(b []byte) []byte { b[ps2TestEntry+14]++; return b }},
		{"record volume endian mismatch", func(b []byte) []byte { b[ps2TestEntry+30]++; return b }},
		{"record other volume", func(b []byte) []byte { ps2TestBoth16(b[ps2TestEntry+28:], 2); return b }},
		{"record out of volume", func(b []byte) []byte { ps2TestBoth32(b[ps2TestEntry+2:], 32); return b }},
		{"record huge extent", func(b []byte) []byte { ps2TestBoth32(b[ps2TestEntry+2:], ^uint32(0)); return b }},
		{"record huge data size", func(b []byte) []byte { ps2TestBoth32(b[ps2TestEntry+10:], ^uint32(0)); return b }},
		{"record system area", func(b []byte) []byte { ps2TestBoth32(b[ps2TestEntry+2:], 1); return b }},
		{"executable directory", func(b []byte) []byte { b[ps2TestEntry+25] = 2; return b }},
		{"executable associated file", func(b []byte) []byte { b[ps2TestEntry+25] = 4; return b }},
		{"executable split file", func(b []byte) []byte { b[ps2TestEntry+25] = 128; return b }},
		{"executable unit size", func(b []byte) []byte { b[ps2TestEntry+26] = 1; return b }},
		{"executable interleave gap", func(b []byte) []byte { b[ps2TestEntry+27] = 1; return b }},
		{"executable extended attributes", func(b []byte) []byte { b[ps2TestEntry+1] = 1; return b }},
		{"executable empty", func(b []byte) []byte { ps2TestBoth32(b[ps2TestEntry+10:], 0); return b }},
		{"padding not zero", func(b []byte) []byte { b[ps2TestRoot+1024] = 1; return b }},
		{"duplicate executable", func(b []byte) []byte {
			n := int(b[ps2TestEntry])
			copy(b[ps2TestEntry+n:], ps2TestRecord(strings.ToLower(ps2TestSerial)+";1", 25, 7, 0))
			return b
		}},
		{"wrong version suffix", func(b []byte) []byte { copy(b[ps2TestEntry:], ps2TestRecord(ps2TestSerial+";2", 24, 7, 0)); return b }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, tt.edit(ps2TestISO(ps2TestSerial))), ps2TestSerial)
			if err == nil {
				r.Close()
				t.Fatal("unsafe or unsupported ISO accepted")
			}
		})
	}
}

func TestPS2ExecutableFromISONoTraversalOrFuzzyMatching(t *testing.T) {
	for _, name := range []string{"OTHER.ELF", "../" + ps2TestSerial, "DIR/" + ps2TestSerial, ps2TestSerial + "X", "X" + ps2TestSerial, "ſLUS_123.45"} {
		t.Run(name, func(t *testing.T) {
			r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, ps2TestISO(name)), ps2TestSerial)
			if err == nil {
				r.Close()
				t.Fatal("non-exact path accepted")
			}
		})
	}
	for _, serial := range []string{"", "../SLUS_123.45", "/SLUS_123.45", "C:\\SLUS_123.45", "SLUS_123.45;1", strings.Repeat("A", 65), "\x00", "SLUS_123.45\n"} {
		if _, err := ps2ExecutableFromISO(context.Background(), "not-opened", serial); err == nil || !strings.Contains(err.Error(), "safe PS2") {
			t.Fatalf("unsafe requested name %q: %v", serial, err)
		}
	}
}

func TestPS2ExecutableFromISOCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ps2ExecutableFromISO(ctx, "not-opened", ps2TestSerial); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancel: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	r, err := ps2ExecutableFromISO(ctx, ps2TestWriteISO(t, ps2TestISO(ps2TestSerial)), ps2TestSerial)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cancel()
	if n, err := r.Read(make([]byte, 10)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancel: %d, %v", n, err)
	}
}

func TestPS2ExecutableFromISOPaddedSectorsAndNoSubdirectoryTraversal(t *testing.T) {
	b := ps2TestISO(ps2TestSerial)
	entry := bytes.Clone(b[ps2TestEntry : ps2TestEntry+int(b[ps2TestEntry])])
	clear(b[ps2TestEntry : ps2TestRoot+ps2ISOSectorSize])
	copy(b[ps2TestEntry:], ps2TestRecord("DIRECTORY", 22, ps2ISOSectorSize, 2))
	copy(b[ps2TestRoot+ps2ISOSectorSize:], entry)
	ps2TestBoth32(b[16*ps2ISOSectorSize+156+10:], 2*ps2ISOSectorSize)
	r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, b), ps2TestSerial)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	clear(b[ps2TestRoot+ps2ISOSectorSize : ps2TestRoot+2*ps2ISOSectorSize])
	copy(b[22*ps2ISOSectorSize:], entry)
	if r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, b), ps2TestSerial); err == nil {
		r.Close()
		t.Fatal("must not search a subdirectory for the executable")
	}
}

func TestPS2ExecutableFromISODirectoryLimits(t *testing.T) {
	t.Run("directory byte cap", func(t *testing.T) {
		b := append(ps2TestISO(ps2TestSerial), make([]byte, 9<<20)...)
		ps2TestBoth32(b[16*ps2ISOSectorSize+80:], uint32(len(b)/ps2ISOSectorSize))
		ps2TestBoth32(b[16*ps2ISOSectorSize+156+10:], ps2ISOMaxDirectory+ps2ISOSectorSize)
		if r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, b), ps2TestSerial); err == nil || !strings.Contains(err.Error(), "oversized") {
			if r != nil {
				r.Close()
			}
			t.Fatalf("directory size cap: %v", err)
		}
	})
	t.Run("record count cap", func(t *testing.T) {
		b := append(ps2TestISO(ps2TestSerial), make([]byte, 9<<20)...)
		ps2TestBoth32(b[16*ps2ISOSectorSize+80:], uint32(len(b)/ps2ISOSectorSize))
		ps2TestBoth32(b[16*ps2ISOSectorSize+156+10:], ps2ISOMaxDirectory)
		clear(b[ps2TestRoot:])
		record := ps2TestRecord("OTHER.ELF", 24, 7, 0)
		pos := ps2TestRoot
		for i := 0; i <= ps2ISOMaxRecords; i++ {
			if pos%ps2ISOSectorSize+len(record) > ps2ISOSectorSize {
				pos += ps2ISOSectorSize - pos%ps2ISOSectorSize
			}
			copy(b[pos:], record)
			pos += len(record)
		}
		if r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, b), ps2TestSerial); err == nil || !strings.Contains(err.Error(), "too large") {
			if r != nil {
				r.Close()
			}
			t.Fatalf("record count cap: %v", err)
		}
	})
	t.Run("record crosses sector", func(t *testing.T) {
		b := ps2TestISO(ps2TestSerial)
		clear(b[ps2TestRoot : ps2TestRoot+ps2ISOSectorSize])
		record := ps2TestRecord(strings.Repeat("A", 221), 24, 7, 0)
		for i := 0; i < 8; i++ {
			copy(b[ps2TestRoot+i*len(record):], record)
		}
		copy(b[ps2TestRoot+8*len(record):], ps2TestRecord(ps2TestSerial, 24, 7, 0))
		if r, err := ps2ExecutableFromISO(context.Background(), ps2TestWriteISO(t, b), ps2TestSerial); err == nil || !strings.Contains(err.Error(), "broken record") {
			if r != nil {
				r.Close()
			}
			t.Fatalf("sector boundary: %v", err)
		}
	})
}

func FuzzPS2ISOParseRecord(f *testing.F) {
	f.Add(ps2TestRecord(ps2TestSerial, 24, 7, 0), int64(32*ps2ISOSectorSize))
	f.Add([]byte{0}, int64(0))
	f.Fuzz(func(t *testing.T, record []byte, size int64) {
		r, err := ps2ISOParseRecord(record, size)
		if err == nil && (r.offset < 0 || r.length < 0 || r.offset > size || r.length > size-r.offset) {
			t.Fatalf("accepted out-of-bounds record: %+v, volume %d", r, size)
		}
	})
}
