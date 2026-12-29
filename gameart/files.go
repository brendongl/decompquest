package gameart

import (
	"bytes"
	"image"
	"strings"
)

const maxUnpacked = 64 << 20 // no packed game file we read opens up to more than this

func slice(b []byte, off, n int) []byte {
	if off < 0 || n < 0 || off > len(b) || n > len(b)-off {
		return nil
	}
	return b[off : off+n]
}

func u16(b []byte, off int) int {
	if s := slice(b, off, 2); s != nil {
		return int(be.Uint16(s))
	}
	return 0
}

func u32(b []byte, off int) int {
	if s := slice(b, off, 4); s != nil {
		return int(be.Uint32(s))
	}
	return 0
}

// Unpack opens Nintendo's "Yaz0" compression. Anything else comes back unchanged.
func Unpack(b []byte) []byte {
	if len(b) < 16 || string(b[:4]) != "Yaz0" {
		return b
	}
	n := u32(b, 4)
	if n > maxUnpacked {
		return nil
	}
	out := make([]byte, 0, n)
	for p := 16; len(out) < n; {
		if p >= len(b) {
			return nil
		}
		code := b[p]
		p++
		for bit := 0; bit < 8 && len(out) < n; bit++ {
			if code&(0x80>>bit) != 0 {
				if p >= len(b) {
					return nil
				}
				out = append(out, b[p])
				p++
				continue
			}
			if p+1 >= len(b) {
				return nil
			}
			dist, run := (int(b[p]&15)<<8|int(b[p+1]))+1, int(b[p]>>4)+2
			p += 2
			if run == 2 {
				if p >= len(b) {
					return nil
				}
				run = int(b[p]) + 18
				p++
			}
			if dist > len(out) {
				return nil
			}
			for ; run > 0 && len(out) < n; run-- {
				out = append(out, out[len(out)-dist])
			}
		}
	}
	return out
}

// Archive lists the files in a Nintendo "RARC" archive as folder/name.
func Archive(b []byte) map[string][]byte {
	if len(b) < 64 || string(b[:4]) != "RARC" {
		return nil
	}
	base, nodes, nodeAt, entryAt, nameAt := 32+u32(b, 12), u32(b, 32), 32+u32(b, 36), 32+u32(b, 44), 32+u32(b, 52)
	name := func(off int) string {
		s := slice(b, nameAt+off, 1)
		if s == nil {
			return ""
		}
		rest := b[nameAt+off:]
		if len(rest) > 256 {
			rest = rest[:256]
		}
		if i := bytes.IndexByte(rest, 0); i >= 0 {
			return string(rest[:i])
		}
		return ""
	}
	out := map[string][]byte{}
	for i := 0; i < nodes && i < 4096; i++ {
		node := nodeAt + i*16
		dir, count, first := name(u32(b, node+4)), u16(b, node+10), u32(b, node+12)
		for j := first; j < first+count; j++ {
			e := entryAt + j*20
			attr := u32(b, e+4)
			if slice(b, e, 20) == nil || attr>>24&2 != 0 {
				continue
			}
			if data := slice(b, base+u32(b, e+8), u32(b, e+12)); len(data) > 0 {
				out[dir+"/"+name(attr&0xffffff)] = data
			}
		}
	}
	return out
}

// BTI reads one Nintendo texture file.
func BTI(b []byte) (*image.NRGBA, error) {
	if len(b) < 32 {
		return nil, errBad
	}
	format, w, h := int(b[0]), u16(b, 2), u16(b, 4)
	pal := palette(int(b[9]), slice(b, u32(b, 12), u16(b, 10)*2))
	data := slice(b, u32(b, 28), texSize(format, w, h))
	return decode(format, w, h, data, pal)
}

// TPL reads the pictures of a console texture pack.
func TPL(b []byte) []*image.NRGBA {
	if u32(b, 0) != 0x0020AF30 {
		return nil
	}
	var out []*image.NRGBA
	for i := 0; i < u32(b, 4) && i < 512; i++ {
		row := u32(b, 8) + i*8
		tex, colors := u32(b, row), u32(b, row+4)
		h, w, format := u16(b, tex), u16(b, tex+2), u32(b, tex+4)
		var pal []rgba
		if colors != 0 {
			pal = palette(u32(b, colors+4), slice(b, u32(b, colors+8), u16(b, colors)*2))
		}
		if img, err := decode(format, w, h, slice(b, u32(b, tex+8), texSize(format, w, h)), pal); err == nil {
			out = append(out, img)
		}
	}
	return out
}

// Banner reads the 96x32 picture every GameCube disc has for the console's menu.
func Banner(b []byte) (*image.NRGBA, error) {
	if len(b) < 0x1820 || !strings.HasPrefix(string(b[:4]), "BNR") {
		return nil, errBad
	}
	return decode(fRGB5A3, 96, 32, b[0x20:0x1820], nil)
}
