package gameart

import (
	"encoding/binary"
	"image"
	"strconv"
	"strings"
)

// Four Swords Adventures builds its players from 8x8 tiles, the way Game Boy Advance games do: a list per
// frame says which tiles go where. which is "frame/colour table".
func linkFrame(files map[string][]byte, which string) *image.NRGBA {
	a, b, _ := strings.Cut(which, "/")
	frame, err1 := strconv.Atoi(a)
	own, err2 := strconv.Atoi(b)
	list, common, player := files["sob/player_sob.bin"], Unpack(files["sch/gb_ch_obj_base_sch.szs"]), Unpack(files["sch/player_sch.szs"])
	colors := Unpack(files["scl/cu_cl_obj_base_scl.szs"])
	le := binary.LittleEndian
	if err1 != nil || err2 != nil || len(list) < 4 || len(colors) < 512 || own < 0 || own > 15 {
		return nil
	}
	n := int(le.Uint16(list))
	table := slice(list, 2, (n+1)*2)
	if table == nil || frame < 0 || frame >= n {
		return nil
	}
	from, to := int(le.Uint16(table[frame*2:])), int(le.Uint16(table[frame*2+2:]))
	parts := slice(list, from, to-from)
	const side, middle, base = 96, 48, 64
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	sizes := [3][4][2]int{{{8, 8}, {16, 16}, {32, 32}, {64, 64}}, {{16, 8}, {32, 8}, {32, 16}, {64, 32}}, {{8, 16}, {8, 32}, {16, 32}, {32, 64}}}
	for at := len(parts) - 6; at >= 0; at -= 6 { // the first part in the list is in front, so draw it last
		p := parts[at:]
		top, left, look := int(int8(p[0])), int(int8(p[2])), int(le.Uint16(p[4:]))
		if p[1]>>6 > 2 {
			continue
		}
		size := sizes[p[1]>>6][p[3]>>6]
		tile, table := look&1023, look>>12
		sheet := common
		if tile >= 512 {
			sheet, tile, table = player, tile-512, own
		} else if table == 7 {
			table = own
		}
		for y := 0; y < size[1]; y++ {
			for x := 0; x < size[0]; x++ {
				sx, sy := x, y
				if p[3]&16 != 0 {
					sx = size[0] - 1 - x
				}
				if p[3]&32 != 0 {
					sy = size[1] - 1 - y
				}
				spot := slice(sheet, (tile+sx/8+sy/8*32)*32+(sy%8*8+sx%8)/2, 1)
				if spot == nil {
					continue
				}
				v := int(spot[0]>>(sx%2*4)) & 15
				px, py := middle+left+x, base+top+y
				if v == 0 || px < 0 || py < 0 || px >= side || py >= side {
					continue
				}
				c := le.Uint16(colors[(table*16+v)*2:])
				copy(img.Pix[img.PixOffset(px, py):], []byte{five(c & 31), five(c >> 5 & 31), five(c >> 10 & 31), 255})
			}
		}
	}
	return img
}
