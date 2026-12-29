// Package gameart reads pictures out of a GameCube game the user already has on this computer, so the
// fight scene can show that game's own characters. It only reads files: nothing here writes, uploads or
// ships a picture. Game files are untrusted input, so every size and offset is checked.
package gameart

import (
	"encoding/binary"
	"errors"
	"image"
)

const maxSide = 2048 // the largest picture we will decode, in pixels

var errBad = errors.New("not a picture this app can read")

var be = binary.BigEndian

// GameCube texture formats, by the number the console uses.
const (
	fI4 = iota
	fI8
	fIA4
	fIA8
	fRGB565
	fRGB5A3
	fRGBA8
	_
	fC4
	fC8
	fC14
	_
	_
	_
	fCMPR
)

// blockOf is the width, height and byte size of one tile of a format.
func blockOf(format int) (w, h, size int) {
	switch format {
	case fI4, fC4, fCMPR:
		return 8, 8, 32
	case fI8, fIA4, fC8:
		return 8, 4, 32
	case fIA8, fRGB565, fRGB5A3, fC14:
		return 4, 4, 32
	case fRGBA8:
		return 4, 4, 64
	}
	return 0, 0, 0
}

func texSize(format, w, h int) int {
	bw, bh, size := blockOf(format)
	if bw == 0 || w <= 0 || h <= 0 || w > maxSide || h > maxSide {
		return 0
	}
	return ((w + bw - 1) / bw) * ((h + bh - 1) / bh) * size
}

type rgba [4]byte

func five(v uint16) byte { return byte(v<<3 | v>>2) }

func rgb565(v uint16) rgba {
	g := v >> 5 & 63
	return rgba{five(v >> 11 & 31), byte(g<<2 | g>>4), five(v & 31), 255}
}

func rgb5a3(v uint16) rgba {
	if v&0x8000 != 0 {
		return rgba{five(v >> 10 & 31), five(v >> 5 & 31), five(v & 31), 255}
	}
	a := v >> 12 & 7
	return rgba{byte(v>>8&15) * 17, byte(v>>4&15) * 17, byte(v&15) * 17, byte(a<<5 | a<<2 | a>>1)}
}

func ia8(v uint16) rgba { return rgba{byte(v), byte(v), byte(v), byte(v >> 8)} }

func color16(format int, v uint16) rgba {
	switch format {
	case fIA8:
		return ia8(v)
	case fRGB565:
		return rgb565(v)
	}
	return rgb5a3(v)
}

// palette turns a colour table into colours. The table's own format numbers are 0 IA8, 1 RGB565, 2 RGB5A3.
func palette(format int, data []byte) []rgba {
	formats := []int{fIA8, fRGB565, fRGB5A3}
	if format < 0 || format >= len(formats) {
		return nil
	}
	out := make([]rgba, len(data)/2)
	for i := range out {
		out[i] = color16(formats[format], be.Uint16(data[i*2:]))
	}
	return out
}

// decode turns console texture data into a normal picture.
func decode(format, w, h int, data []byte, pal []rgba) (*image.NRGBA, error) {
	need := texSize(format, w, h)
	if need == 0 || len(data) < need {
		return nil, errBad
	}
	if (format == fC4 || format == fC8 || format == fC14) && len(pal) == 0 {
		return nil, errBad
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	put := func(x, y int, c rgba) {
		if x < w && y < h {
			copy(img.Pix[y*img.Stride+x*4:], c[:])
		}
	}
	index := func(i int) rgba {
		if i < len(pal) {
			return pal[i]
		}
		return rgba{}
	}
	bw, bh, size := blockOf(format)
	at := 0
	for by := 0; by < h; by += bh {
		for bx := 0; bx < w; bx += bw {
			b := data[at : at+size]
			at += size
			if format == fCMPR {
				for i := 0; i < 4; i++ {
					dxt(b[i*8:i*8+8], bx+i%2*4, by+i/2*4, put)
				}
				continue
			}
			for i := 0; i < bw*bh; i++ {
				var c rgba
				switch format {
				case fI4, fC4:
					v := b[i/2]
					if i%2 == 0 {
						v >>= 4
					}
					v &= 15
					if format == fC4 {
						c = index(int(v))
					} else {
						c = rgba{v * 17, v * 17, v * 17, v * 17}
					}
				case fI8:
					c = rgba{b[i], b[i], b[i], b[i]}
				case fC8:
					c = index(int(b[i]))
				case fIA4:
					l := (b[i] & 15) * 17
					c = rgba{l, l, l, (b[i] >> 4) * 17}
				case fC14:
					c = index(int(be.Uint16(b[i*2:]) & 0x3fff))
				case fRGBA8:
					c = rgba{b[i*2+1], b[32+i*2], b[33+i*2], b[i*2]}
				default:
					c = color16(format, be.Uint16(b[i*2:]))
				}
				put(bx+i%bw, by+i/bw, c)
			}
		}
	}
	return img, nil
}

func dxt(b []byte, x, y int, put func(int, int, rgba)) {
	v0, v1 := be.Uint16(b), be.Uint16(b[2:])
	c := [4]rgba{rgb565(v0), rgb565(v1)}
	for i := 0; i < 3; i++ {
		a, z := int(c[0][i]), int(c[1][i])
		if v0 > v1 {
			c[2][i], c[3][i] = byte((a*5+z*3)/8), byte((a*3+z*5)/8)
		} else {
			c[2][i], c[3][i] = byte((a+z)/2), byte((a+z)/2)
		}
	}
	c[2][3] = 255
	if v0 > v1 {
		c[3][3] = 255
	}
	bits := be.Uint32(b[4:])
	for i := 0; i < 16; i++ {
		put(x+i%4, y+i/4, c[bits>>(30-2*i)&3])
	}
}
