package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	ps2ISOSectorSize   = 2048
	ps2ISOMaxDirectory = 8 << 20
	ps2ISOMaxRecords   = 65536
)

// ps2ExecutableFromISO reads only the requested root executable, never paths
// supplied by the disc. ECMA-119 sections 9.4 and 10.1 define the descriptor and
// directory fields: https://ecma-international.org/publications-and-standards/standards/ecma-119/
// This intentionally supports only ordinary single-volume, 2048-byte ISO files;
// a caller must independently verify the executable's exact expected hash.
func ps2ExecutableFromISO(ctx context.Context, path string, serial string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ps2ISOValidBasename(serial) {
		return nil, fmt.Errorf("the project has no safe PS2 executable filename to check")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	keepOpen := false
	defer func() {
		if !keepOpen {
			f.Close()
		}
	}()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() < 17*ps2ISOSectorSize {
		return nil, fmt.Errorf("this is not a complete 2048-byte-sector PS2 ISO image")
	}
	pvd := make([]byte, ps2ISOSectorSize)
	if _, err := f.ReadAt(pvd, 16*ps2ISOSectorSize); err != nil {
		return nil, fmt.Errorf("could not read the PS2 ISO volume information: %w", err)
	}
	if pvd[0] != 1 || string(pvd[1:6]) != "CD001" || pvd[6] != 1 || pvd[881] != 1 {
		return nil, fmt.Errorf("this disc format is not supported: choose a normal PS2 ISO with 2048-byte sectors")
	}
	blocks, err := ps2ISOBoth32(pvd[80:88])
	if err != nil {
		return nil, err
	}
	blockSize, err := ps2ISOBoth16(pvd[128:132])
	if err != nil {
		return nil, err
	}
	volumeSet, err := ps2ISOBoth16(pvd[120:124])
	if err != nil {
		return nil, err
	}
	volumeSequence, err := ps2ISOBoth16(pvd[124:128])
	if err != nil {
		return nil, err
	}
	if blockSize != ps2ISOSectorSize || volumeSet != 1 || volumeSequence != 1 {
		return nil, fmt.Errorf("this PS2 ISO uses an unsupported sector size or multi-volume layout")
	}
	volumeBytes := int64(blocks) * ps2ISOSectorSize
	if volumeBytes < 17*ps2ISOSectorSize || volumeBytes > stat.Size() {
		return nil, fmt.Errorf("this PS2 ISO is incomplete: its declared size goes beyond the available file")
	}
	root, err := ps2ISOParseRecord(pvd[156:190], volumeBytes)
	if err != nil {
		return nil, err
	}
	if root.name != "\x00" || root.flags != 2 || root.attributes != 0 || root.unit != 0 || root.gap != 0 || root.length == 0 || root.length > ps2ISOMaxDirectory || root.length%ps2ISOSectorSize != 0 {
		return nil, fmt.Errorf("this PS2 ISO has an unsupported or oversized main folder")
	}
	sector := make([]byte, ps2ISOSectorSize)
	var found *ps2ISORecord
	records := 0
	for offset := int64(0); offset < root.length; offset += ps2ISOSectorSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := f.ReadAt(sector, root.offset+offset); err != nil {
			return nil, fmt.Errorf("could not read the PS2 ISO main folder: %w", err)
		}
		for pos := 0; pos < len(sector); {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n := int(sector[pos])
			if n == 0 {
				for _, b := range sector[pos:] {
					if b != 0 {
						return nil, fmt.Errorf("the PS2 ISO main folder has invalid record padding")
					}
				}
				break
			}
			records++
			if records > ps2ISOMaxRecords || pos+n > len(sector) {
				return nil, fmt.Errorf("the PS2 ISO main folder is too large or contains a broken record")
			}
			record, err := ps2ISOParseRecord(sector[pos:pos+n], volumeBytes)
			if err != nil {
				return nil, err
			}
			pos += n
			name := strings.TrimSuffix(record.name, ";1")
			if !ps2ISOValidBasename(name) || !strings.EqualFold(name, serial) {
				continue
			}
			if found != nil {
				return nil, fmt.Errorf("this PS2 ISO lists the required executable more than once; choose a clean disc image")
			}
			if record.flags&^byte(1) != 0 || record.attributes != 0 || record.unit != 0 || record.gap != 0 || record.length == 0 {
				return nil, fmt.Errorf("the required PS2 executable uses an unsupported folder, split-file or interleaved layout")
			}
			found = &record
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if found == nil {
		return nil, fmt.Errorf("this disc does not contain %s in its main folder; choose the game and version required by the selected project", serial)
	}
	keepOpen = true
	return &ps2ISOExecutableReader{ctx: ctx, section: io.NewSectionReader(f, found.offset, found.length), file: f}, nil
}

func ps2ISOValidBasename(name string) bool {
	if len(name) == 0 || len(name) > 64 || name[0] == '.' {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

type ps2ISORecord struct {
	name                         string
	offset, length               int64
	flags, attributes, unit, gap byte
}

func ps2ISOParseRecord(record []byte, volumeBytes int64) (ps2ISORecord, error) {
	var out ps2ISORecord
	if len(record) < 34 || int(record[0]) != len(record) || record[32] == 0 || int(record[32])+33 > len(record) {
		return out, fmt.Errorf("this PS2 ISO has a damaged directory record")
	}
	nameLength := int(record[32])
	if nameLength%2 == 0 && (33+nameLength >= len(record) || record[33+nameLength] != 0) {
		return out, fmt.Errorf("this PS2 ISO has invalid filename padding")
	}
	extent, err := ps2ISOBoth32(record[2:10])
	if err != nil {
		return out, err
	}
	length, err := ps2ISOBoth32(record[10:18])
	if err != nil {
		return out, err
	}
	sequence, err := ps2ISOBoth16(record[28:32])
	if err != nil {
		return out, err
	}
	out = ps2ISORecord{name: string(record[33 : 33+nameLength]), offset: int64(extent) * ps2ISOSectorSize, length: int64(length), flags: record[25], attributes: record[1], unit: record[26], gap: record[27]}
	if sequence != 1 || out.offset > volumeBytes || out.length > volumeBytes-out.offset || (out.length > 0 && out.offset < 17*ps2ISOSectorSize) {
		return out, fmt.Errorf("this PS2 ISO has file data outside its recorded volume")
	}
	return out, nil
}

func ps2ISOBoth32(b []byte) (uint32, error) {
	v := binary.LittleEndian.Uint32(b[:4])
	if v != binary.BigEndian.Uint32(b[4:8]) {
		return 0, fmt.Errorf("this PS2 ISO contains conflicting byte-order metadata; its files cannot be checked safely")
	}
	return v, nil
}

func ps2ISOBoth16(b []byte) (uint16, error) {
	v := binary.LittleEndian.Uint16(b[:2])
	if v != binary.BigEndian.Uint16(b[2:4]) {
		return 0, fmt.Errorf("this PS2 ISO contains conflicting byte-order metadata; its files cannot be checked safely")
	}
	return v, nil
}

type ps2ISOExecutableReader struct {
	ctx     context.Context
	section *io.SectionReader
	file    *os.File
}

func (r *ps2ISOExecutableReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.section.Read(b)
}

func (r *ps2ISOExecutableReader) Close() error { return r.file.Close() }
