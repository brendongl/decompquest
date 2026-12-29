package gameart

import (
	"bytes"
	"image"
)

// UnpackSega opens the compression Sega used for its stage files (known as "PRS").
func UnpackSega(b []byte) []byte {
	var out []byte
	at, bits, left := 0, byte(0), 0
	next := func() (byte, bool) {
		if at >= len(b) {
			return 0, false
		}
		at++
		return b[at-1], true
	}
	bit := func() (int, bool) {
		if left == 0 {
			v, ok := next()
			if !ok {
				return 0, false
			}
			bits, left = v, 8
		}
		v := int(bits & 1)
		bits >>= 1
		left--
		return v, true
	}
	for len(out) < maxUnpacked {
		plain, ok := bit()
		if !ok {
			return out
		}
		if plain == 1 {
			v, ok := next()
			if !ok {
				return out
			}
			out = append(out, v)
			continue
		}
		long, ok := bit()
		if !ok {
			return out
		}
		var back, run int
		if long == 1 {
			lo, _ := next()
			hi, ok := next()
			if !ok || lo == 0 && hi == 0 {
				return out
			}
			back, run = (int(hi)<<5|int(lo)>>3)-0x2000, int(lo&7)+2
			if lo&7 == 0 {
				n, ok := next()
				if !ok {
					return out
				}
				run = int(n) + 1
			}
		} else {
			hi, _ := bit()
			lo, _ := bit()
			v, ok := next()
			if !ok {
				return out
			}
			back, run = int(v)-256, hi*2+lo+2
		}
		if back = -back; back <= 0 || back > len(out) {
			return nil
		}
		for ; run > 0; run-- {
			out = append(out, out[len(out)-back])
		}
	}
	return out
}

// find returns every place a marker appears, up to a limit.
func find(b []byte, mark string, limit int) (at []int) {
	for from := 0; len(at) < limit; {
		i := bytes.Index(b[from:], []byte(mark))
		if i < 0 {
			break
		}
		at = append(at, from+i)
		from += i + len(mark)
	}
	return at
}

// Named is one picture and the name the game gives it, when it has one.
type Named struct {
	Name string
	Img  *image.NRGBA
}

// SegaTextures reads every "GVR" picture in a file. Their names sit in a list in front of them.
func SegaTextures(b []byte) (out []Named) {
	names := segaNames(b)
	for i, at := range find(b, "GVRT", 4096) {
		w, h, format := u16(b, at+12), u16(b, at+14), 0
		flags := slice(b, at+10, 2)
		if flags == nil {
			continue
		}
		format = int(flags[1])
		data := at + 16
		var pal []rgba
		if format == fC4 || format == fC8 {
			n := 16
			if format == fC8 {
				n = 256
			}
			if flags[0]&8 == 0 {
				continue // its colours are in another file
			}
			pal = palette(int(flags[0]>>4), slice(b, data, n*2))
			data += n * 2
		}
		if img, err := decode(format, w, h, slice(b, data, texSize(format, w, h)), pal); err == nil {
			name := ""
			if i < len(names) {
				name = names[i]
			}
			out = append(out, Named{name, img})
		}
	}
	return out
}

func text(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	for _, c := range b {
		if c < 32 || c > 126 {
			return ""
		}
	}
	return string(b)
}

func segaNames(b []byte) (out []string) {
	for _, at := range find(b, "GVMH", 256) {
		n := u16(b, at+10)
		for i := 0; i < n && i < 1024; i++ {
			out = append(out, text(slice(b, at+14+i*38, 28)))
		}
	}
	return out
}

// RenderWare reads the pictures of games built on the RenderWare engine.
func RenderWare(b []byte) (out []Named) {
	le := func(at int) int {
		if s := slice(b, at, 4); s != nil {
			return int(s[0]) | int(s[1])<<8 | int(s[2])<<16 | int(s[3])<<24
		}
		return -1
	}
	for _, at := range find(b, "\x15\x00\x00\x00", 1<<16) {
		p := at + 24
		if le(at+12) != 1 || u32(b, p) != 6 || slice(b, p, 100) == nil {
			continue
		}
		head := p + 24 + 64
		kind := slice(b, head+8, 4)
		if kind == nil {
			continue
		}
		w, h, format := u16(b, head+4), u16(b, head+6), int(kind[2])
		data := head + 16 // after the header and one more number, which says whether the picture has see-through parts
		var pal []rgba
		if format == fC4 || format == fC8 {
			n := 16
			if format == fC8 {
				n = 256
			}
			pal = palette(2, slice(b, data, n*2))
			data += n * 2
		}
		need := texSize(format, w, h)
		if need == 0 {
			continue
		}
		if u32(b, data) < need {
			continue
		}
		if img, err := decode(format, w, h, slice(b, data+4, need), pal); err == nil {
			out = append(out, Named{text(slice(b, p+24, 32)), img})
		}
	}
	return out
}
