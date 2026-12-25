package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/nwaples/rardecode/v2"
)

// A scan reads only the first bytes of each disc image: the six-character game
// code and the revision are enough to rule out every game that is not on the
// list. Only files that could match are opened further.

type discIdentity struct {
	Code     string // for example GMSJ01
	Revision int
	Title    string // printed on the disc header, only used in messages
}

// gameIdentity is what a cheap look at one file tells us.
type gameIdentity struct {
	Disc *discIdentity // GameCube or Wii disc
	SHA1 string        // loose programs and cartridges are small enough to hash straight away
	PS2  bool          // PlayStation 2 disc: the caller looks for the exact program inside
}

const (
	discHeaderSize  = 0x80
	looseGameLimit  = 64 << 20
	gczPointerLimit = 16 << 20
)

var projectDiscCode = regexp.MustCompile(`^[A-Z0-9]{6}`)

func parseDiscHeader(b []byte) *discIdentity {
	if len(b) < discHeaderSize {
		return nil
	}
	if binary.BigEndian.Uint32(b[0x1c:]) != 0xC2339F3D && binary.BigEndian.Uint32(b[0x18:]) != 0x5D1C9EA3 {
		return nil
	}
	code := string(b[:6])
	if !projectDiscCode.MatchString(code) {
		return nil
	}
	title := string(bytes.TrimRight(bytes.SplitN(b[0x20:discHeaderSize], []byte{0}, 2)[0], " "))
	title = strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, title)
	return &discIdentity{Code: code, Revision: int(b[7]), Title: strings.TrimSpace(title)}
}

// identifyDisc understands the plain and compressed GameCube/Wii containers.
// Layouts: Dolphin's docs/WiaAndRvz.md and Source/Core/DiscIO (CISOBlob, CompressedBlob, WbfsBlob).
func identifyDisc(r io.Reader) gameIdentity {
	head := make([]byte, 0x10000)
	n, _ := io.ReadFull(r, head)
	head = head[:n]
	at := func(off int) gameIdentity {
		if off < 0 || off+discHeaderSize > len(head) {
			return gameIdentity{}
		}
		return gameIdentity{Disc: parseDiscHeader(head[off:])}
	}
	if n < 0x200 {
		return gameIdentity{}
	}
	switch {
	case bytes.HasPrefix(head, []byte("RVZ\x01")), bytes.HasPrefix(head, []byte("WIA\x01")):
		return at(0x58) // a copy of the disc header is stored uncompressed
	case bytes.HasPrefix(head, []byte("CISO")):
		if head[8] == 0 {
			return gameIdentity{}
		}
		return at(0x8000)
	case bytes.HasPrefix(head, []byte("WBFS")):
		if head[8] < 9 || head[8] > 15 {
			return gameIdentity{}
		}
		return at(1 << head[8])
	case binary.LittleEndian.Uint32(head) == 0xB10BC001:
		return identifyGCZ(io.MultiReader(bytes.NewReader(head), r))
	}
	if id := parseDiscHeader(head); id != nil {
		return gameIdentity{Disc: id}
	}
	if len(head) > 16*ps2ISOSectorSize+6 && string(head[16*ps2ISOSectorSize:16*ps2ISOSectorSize+6]) == "\x01CD001" {
		return gameIdentity{PS2: true}
	}
	return gameIdentity{}
}

func identifyGCZ(r io.Reader) gameIdentity {
	var h struct {
		Magic, SubType     uint32
		Compressed, Data   uint64
		BlockSize, NBlocks uint32
	}
	if binary.Read(r, binary.LittleEndian, &h) != nil || h.NBlocks == 0 || h.BlockSize < discHeaderSize || h.BlockSize > 8<<20 {
		return gameIdentity{}
	}
	table := int64(h.NBlocks) * 12 // one 64-bit pointer and one 32-bit checksum per block
	if table > gczPointerLimit {
		return gameIdentity{}
	}
	var first uint64
	if binary.Read(r, binary.LittleEndian, &first) != nil {
		return gameIdentity{}
	}
	if _, err := io.CopyN(io.Discard, r, table-8); err != nil {
		return gameIdentity{}
	}
	const stored = uint64(1) << 63 // set when the block was kept uncompressed
	if first&^stored != 0 {
		return gameIdentity{}
	}
	block := io.Reader(io.LimitReader(r, int64(h.BlockSize)*2))
	if first&stored == 0 {
		z, err := zlib.NewReader(block)
		if err != nil {
			return gameIdentity{}
		}
		defer z.Close()
		block = z
	}
	head := make([]byte, discHeaderSize)
	if _, err := io.ReadFull(block, head); err != nil {
		return gameIdentity{}
	}
	return gameIdentity{Disc: parseDiscHeader(head)}
}

func identifyGame(ctx context.Context, name string, r io.Reader) (gameIdentity, error) {
	r = contextReader{ctx, r}
	ext := strings.ToLower(filepath.Ext(name))
	loose := ext == ".dol" || ext == ".elf" || ps2SerialName.MatchString(filepath.Base(name))
	cartridge := ext == ".z64" || ext == ".v64" || ext == ".n64"
	if !loose && !cartridge {
		id := identifyDisc(r)
		return id, ctx.Err()
	}
	if cartridge {
		var magic [4]byte
		if _, err := io.ReadFull(r, magic[:]); err != nil {
			return gameIdentity{}, ctx.Err()
		}
		r = io.MultiReader(bytes.NewReader(magic[:]), r)
		switch string(magic[:]) {
		case "\x80\x37\x12\x40":
		case "\x37\x80\x40\x12":
			r = &n64SwapReader{r: r, swap: 2}
		case "\x40\x12\x37\x80":
			r = &n64SwapReader{r: r, swap: 4}
		default:
			return gameIdentity{}, nil
		}
	}
	h := sha1.New()
	n, err := io.Copy(h, io.LimitReader(r, looseGameLimit+1))
	if ctx.Err() != nil {
		return gameIdentity{}, ctx.Err()
	}
	if err != nil || n > looseGameLimit {
		return gameIdentity{}, nil
	}
	return gameIdentity{SHA1: hex.EncodeToString(h.Sum(nil))}, nil
}

// peekArchive identifies the games inside an archive without unpacking them.
// known is false when the format cannot be read as a stream (7z).
func peekArchive(ctx context.Context, name string, f io.ReaderAt, size int64) (ids []gameIdentity, known bool, err error) {
	add := func(member string, r io.Reader) error {
		id, err := identifyGame(ctx, member, r)
		ids = append(ids, id)
		return err
	}
	lower := strings.ToLower(name)
	stream := io.Reader(contextReader{ctx, io.NewSectionReader(f, 0, size)})
	const maxMembers = 2000
	switch {
	case strings.HasSuffix(lower, ".7z"):
		return nil, false, nil // read by peekSevenZip, which needs the 7-Zip program
	case strings.HasSuffix(lower, ".zip"):
		z, err := zip.NewReader(f, size)
		if err != nil {
			return nil, true, fmt.Errorf("This ZIP could not be opened. It may be damaged or password protected.")
		}
		if len(z.File) > maxMembers {
			return nil, true, fmt.Errorf("This archive has too many files inside. Unpack it yourself, then scan again.")
		}
		for _, m := range z.File {
			if !m.Mode().IsRegular() || !gameExtension(m.Name) {
				continue
			}
			r, err := m.Open()
			if err != nil {
				return nil, true, fmt.Errorf("This ZIP is password protected or uses an unusual format. Unpack it yourself, then scan again.")
			}
			err = add(m.Name, r)
			r.Close()
			if err != nil {
				return nil, true, err
			}
		}
		return ids, true, nil
	case strings.HasSuffix(lower, ".rar"):
		r, err := rardecode.NewReader(stream, rardecode.MaxDictionarySize(64<<20))
		if err != nil {
			return nil, true, rarImportError(ctx, err)
		}
		for i := 0; i < maxMembers; i++ {
			h, err := r.Next()
			if err == io.EOF {
				return ids, true, nil
			}
			if err != nil {
				return nil, true, rarImportError(ctx, err)
			}
			if h.Encrypted || h.HeaderEncrypted {
				return nil, true, fmt.Errorf("This RAR is password protected. Unpack it yourself, then scan again.")
			}
			if h.IsDir || h.LinkType != 0 || !h.Mode().IsRegular() || !gameExtension(h.Name) {
				continue
			}
			if err := add(h.Name, r); err != nil {
				return nil, true, err
			}
		}
		return nil, true, fmt.Errorf("This archive has too many files inside. Unpack it yourself, then scan again.")
	}
	inner := lower
	if strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz") {
		gz, err := gzip.NewReader(stream)
		if err != nil {
			return nil, true, fmt.Errorf("This archive could not be opened. It may be damaged.")
		}
		defer gz.Close()
		stream = gz
		inner = strings.TrimSuffix(lower, ".gz")
		if strings.HasSuffix(lower, ".tgz") {
			inner = "archive.tar"
		}
	}
	if !strings.HasSuffix(inner, ".tar") {
		if !gameExtension(inner) {
			return nil, true, nil
		}
		return ids, true, add(inner, stream)
	}
	t := tar.NewReader(stream)
	for i := 0; i < maxMembers; i++ {
		h, err := t.Next()
		if err == io.EOF {
			return ids, true, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, true, ctx.Err()
			}
			return nil, true, fmt.Errorf("This archive could not be read to the end. It may be damaged.")
		}
		if h.Typeflag != tar.TypeReg || !gameExtension(h.Name) {
			continue
		}
		if err := add(h.Name, t); err != nil {
			return nil, true, err
		}
	}
	return nil, true, fmt.Errorf("This archive has too many files inside. Unpack it yourself, then scan again.")
}

// peekSevenZip looks at the start of each game inside a 7z file and stops
// 7-Zip as soon as the label is read, instead of unpacking gigabytes.
func peekSevenZip(ctx context.Context, path string) (ids []gameIdentity, err error) {
	tool := installedSevenZip()
	if tool == "" {
		return nil, fmt.Errorf("7z files need the free 7-Zip program. Install it, or unpack this file yourself, then scan again.")
	}
	var listing bytes.Buffer
	if err := runSevenZip(ctx, tool, os.TempDir(), &listing, 1<<20, "l", "-slt", "-sccUTF-8", "-bd", "--", path); err != nil {
		return nil, err
	}
	members, err := parseSevenZipListing(listing.String(), 1<<40)
	if err != nil {
		return nil, err
	}
	for _, member := range members {
		one, stop := context.WithCancel(ctx)
		r, w := io.Pipe()
		done := make(chan struct{})
		go func(name string) {
			defer close(done)
			w.CloseWithError(runSevenZip(one, tool, os.TempDir(), w, 1<<40, "x", "-so", "-spd", "-sccUTF-8", "-bd", "-mmt=1", "--", path, name))
		}(member.name)
		id, err := identifyGame(ctx, member.name, r)
		stop()
		r.Close()
		<-done
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ---------- matching ----------

func isDiscConsole(p Project) bool {
	return strings.EqualFold(p.Console, "GameCube") || strings.EqualFold(p.Console, "Wii")
}

func regionWords(region string) string {
	switch strings.ToUpper(region) {
	case "USA":
		return "American"
	case "EUR":
		return "European"
	case "JPN":
		return "Japanese"
	}
	return ""
}

func codeRegionWords(code string) string {
	if len(code) < 4 {
		return ""
	}
	switch code[3] {
	case 'E':
		return "American"
	case 'J':
		return "Japanese"
	case 'P', 'D', 'F', 'S', 'I', 'X', 'Y':
		return "European"
	}
	return ""
}

// discCandidates returns the projects that use this disc, and a plain
// explanation when the player owns a different version of a listed game.
func discCandidates(id discIdentity, ps []Project) (same []Project, near *libraryProblem) {
	var wants []string
	otherGame := ""
	for _, p := range ps {
		if !isDiscConsole(p) {
			continue
		}
		code := projectDiscCode.FindString(strings.ToUpper(p.Version))
		if code == "" {
			continue
		}
		if code == id.Code {
			if p.Revision != "" && p.Revision != fmt.Sprint(id.Revision) {
				near = &libraryProblem{Game: p.Game, Message: fmt.Sprintf("Right game, but this is disc revision %d. The team works with revision %s.", id.Revision, p.Revision)}
				continue
			}
			same = append(same, p)
			continue
		}
		if code[:3] == id.Code[:3] {
			want := regionWords(p.Region)
			if want == "" {
				want = p.Region
			}
			if otherGame == "" {
				otherGame = p.Game
			}
			if !strings.Contains(strings.Join(wants, "|"), want) {
				wants = append(wants, want)
			}
		}
	}
	if near == nil && otherGame != "" {
		message := "Right game, but the team works with the " + strings.Join(wants, " or ") + " version."
		if have := codeRegionWords(id.Code); have != "" && !strings.Contains(strings.Join(wants, "|"), have) {
			message = "This is the " + have + " version. It has to be the " + strings.Join(wants, " or ") + " one."
		}
		near = &libraryProblem{Game: otherGame, Message: message}
	}
	if len(same) > 0 {
		near = nil
	}
	return same, near
}

func hashMatches(sha string, ps []Project) (out []Project) {
	for _, p := range ps {
		if sha != "" && p.SHA1 != "" && strings.EqualFold(p.SHA1, sha) {
			out = append(out, p)
		}
	}
	return out
}
