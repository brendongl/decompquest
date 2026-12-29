package gameart

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// recipes.json says which picture in which game file plays which part. It holds names only, never pictures.
//
//go:embed recipes.json
var recipesJSON []byte

type actorRecipe struct {
	Name   string              `json:"name"`
	Frames map[string][]string `json:"frames"`
	Head   string              `json:"head"` // only a head: the scene draws the body
	Look   map[string]string   `json:"look"` // the body's colours
	Scale  float64             `json:"scale"`
	Size   int                 `json:"size"` // height on stage, for large pictures
	Fly    int                 `json:"fly"`
	Flip   bool                `json:"flip"`
	Clear  bool                `json:"clear"` // the picture has a solid background to remove
	Round  bool                `json:"round"` // cut a round portrait out of a busy picture
}

type stageRecipe struct {
	From string  `json:"from"`
	Y    float64 `json:"y"`
}

type recipe struct {
	Heroes  []actorRecipe `json:"heroes"`
	Enemies []actorRecipe `json:"enemies"`
	Bosses  []actorRecipe `json:"bosses"`
	Stages  []stageRecipe `json:"stages"`
}

// Frame is a place on the sheet, and where it sits compared with the actor's feet.
type Frame [6]int

type Actor struct {
	Name   string             `json:"name"`
	Frames map[string][]Frame `json:"frames,omitempty"`
	Head   *Frame             `json:"head,omitempty"`
	Look   map[string]string  `json:"look,omitempty"`
	Scale  float64            `json:"scale"`
	Fly    int                `json:"fly,omitempty"`
	Flip   bool               `json:"flip,omitempty"`
	Smooth bool               `json:"smooth,omitempty"`
}

type Stage struct {
	At [4]int  `json:"at"`
	Y  float64 `json:"y"`
}

// Set is everything the fight scene can use from one game.
type Set struct {
	Heroes  []Actor `json:"heroes"`
	Enemies []Actor `json:"enemies"`
	Bosses  []Actor `json:"bosses"`
	Stages  []Stage `json:"stages"`
	Banner  *[4]int `json:"banner,omitempty"` // the disc's own small banner, which every GameCube game has
	Sheet   []byte  `json:"-"`                // PNG
}

const (
	sheetWidth  = 1024
	sheetHeight = 8192
	maxFile     = 96 << 20
)

type loader struct {
	root  string
	files map[string][]byte
	inner map[string]map[string][]byte
	lists map[string][]*image.NRGBA
	sheet *image.NRGBA
	x, y  int
	row   int
	bad   bool
}

// Root finds the folder with the game's files inside an imported disc.
func Root(gameDir string) string {
	for _, pattern := range []string{"orig/files", "orig/*/files"} {
		if found, _ := filepath.Glob(filepath.Join(gameDir, filepath.FromSlash(pattern))); len(found) > 0 {
			return found[0]
		}
	}
	return ""
}

// Load reads the pictures for one game. It returns nil when nothing could be read; the scene then uses its
// own drawn characters.
func Load(project, gameDir string) (set *Set) {
	defer func() { // a damaged game file must never stop the app
		if recover() != nil {
			set = nil
		}
	}()
	root := Root(gameDir)
	if root == "" {
		return nil
	}
	var all map[string]recipe
	if json.Unmarshal(recipesJSON, &all) != nil {
		return nil
	}
	want := all[project]
	l := &loader{root: root, files: map[string][]byte{}, inner: map[string]map[string][]byte{}, lists: map[string][]*image.NRGBA{},
		sheet: image.NewNRGBA(image.Rect(0, 0, sheetWidth, sheetHeight))}
	set = &Set{Heroes: l.actors(want.Heroes), Enemies: l.actors(want.Enemies), Bosses: l.actors(want.Bosses), Stages: []Stage{}}
	for _, s := range want.Stages {
		if img := l.picture(s.From); img != nil {
			for img.Rect.Dx() > 640 {
				img = half(img)
			}
			if at, ok := l.put(img, img.Rect); ok {
				set.Stages = append(set.Stages, Stage{at, s.Y})
			}
		}
	}
	if img := l.picture("opening.bnr"); img != nil {
		if at, ok := l.put(img, img.Rect); ok {
			set.Banner = &at
		}
	}
	if len(set.Heroes)+len(set.Enemies)+len(set.Bosses)+len(set.Stages) == 0 && set.Banner == nil {
		return nil
	}
	var out bytes.Buffer
	if png.Encode(&out, l.sheet.SubImage(image.Rect(0, 0, sheetWidth, max(1, l.y+l.row)))) != nil {
		return nil
	}
	set.Sheet = out.Bytes()
	return set
}

func (l *loader) actors(want []actorRecipe) []Actor {
	out := []Actor{}
	for _, r := range want {
		a := Actor{Name: r.Name, Look: r.Look, Scale: r.Scale, Fly: r.Fly, Flip: r.Flip}
		if a.Scale == 0 {
			a.Scale = 1
		}
		if r.Head != "" {
			img := l.picture(r.Head)
			if img == nil {
				continue
			}
			if r.Clear {
				img = clearBackground(img)
			}
			if r.Round {
				img = round(img)
			}
			size := r.Size
			if size == 0 {
				size = 22
			}
			for img.Rect.Dy() > size*8 {
				img = half(img)
			}
			box := solid(img)
			at, ok := l.put(img, box)
			if !ok {
				continue
			}
			a.Head, a.Scale, a.Smooth = &Frame{at[0], at[1], at[2], at[3], -at[2] / 2, -at[3]}, float64(size)/float64(at[3]), true
			out = append(out, a)
			continue
		}
		a.Frames = map[string][]Frame{}
		feet := 0
		for _, name := range []string{"idle", "run", "slash", "stab", "spin", "duck", "win", "rest", "attack", "hurt", "dead"} {
			for _, from := range r.Frames[name] {
				for _, one := range expand(from) {
					img := l.picture(one)
					if img == nil {
						continue
					}
					for r.Size > 0 && img.Rect.Dy() > r.Size*6 {
						img = half(img)
					}
					box := solid(img)
					if box.Empty() {
						continue
					}
					if feet == 0 { // the first standing frame decides where the floor is
						feet = box.Max.Y
						if r.Size > 0 {
							a.Scale, a.Smooth = float64(r.Size)/float64(box.Dy()), true
						}
					}
					if at, ok := l.put(img, box); ok {
						a.Frames[name] = append(a.Frames[name], Frame{at[0], at[1], at[2], at[3], box.Min.X - img.Rect.Dx()/2, box.Min.Y - feet})
					}
				}
			}
		}
		if len(a.Frames["idle"]) > 0 {
			out = append(out, a)
		}
	}
	return out
}

var rangeRE = regexp.MustCompile(`\{(\d+)-(\d+)(?::(\d+))?\}`)

// expand turns "walk_{01-04}.bti" into its four names. A range may also count down or skip: {00-28:4}.
func expand(s string) []string {
	m := rangeRE.FindStringSubmatchIndex(s)
	if m == nil {
		return []string{s}
	}
	from, _ := strconv.Atoi(s[m[2]:m[3]])
	to, _ := strconv.Atoi(s[m[4]:m[5]])
	by := 1
	if m[6] >= 0 {
		by, _ = strconv.Atoi(s[m[6]:m[7]])
	}
	if by < 1 {
		by = 1
	}
	if to < from {
		by = -by
	}
	var out []string
	for i := from; (i-to)*by <= 0 && len(out) < 100; i += by {
		n := strconv.Itoa(i)
		for len(n) < m[3]-m[2] {
			n = "0" + n
		}
		out = append(out, s[:m[0]]+n+s[m[1]:])
	}
	return out
}

func (l *loader) file(name string) []byte {
	if b, ok := l.files[name]; ok {
		return b
	}
	l.files[name] = nil
	path := filepath.Join(l.root, filepath.FromSlash(name))
	if rel, err := filepath.Rel(l.root, path); err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if strings.HasSuffix(strings.ToLower(name), ".prd") && len(b) > 32 {
		b = UnpackSega(b[32:])
	}
	l.files[name] = Unpack(b)
	return l.files[name]
}

// picture finds one image. "file:folder/name" is a picture in an archive, "file#3" the fourth picture in a
// file, and "@x,y,w,h" at the end cuts out a part.
func (l *loader) picture(from string) *image.NRGBA {
	from, cut, _ := strings.Cut(from, "@")
	var img *image.NRGBA
	if name, inside, ok := strings.Cut(from, ":"); ok {
		if l.inner[name] == nil {
			l.inner[name] = Archive(l.file(name))
		}
		if rest, ok := strings.CutPrefix(inside, "link/"); ok {
			img = linkFrame(l.inner[name], rest)
		} else {
			img, _ = BTI(Unpack(l.inner[name][inside]))
		}
	} else if name, at, ok := strings.Cut(from, "#"); ok {
		if _, seen := l.lists[name]; !seen {
			l.lists[name] = pictures(l.file(name))
		}
		if i, err := strconv.Atoi(at); err == nil && i >= 0 && i < len(l.lists[name]) {
			img = l.lists[name][i]
		}
	} else {
		img, _ = Banner(l.file(from))
	}
	if img == nil || cut == "" {
		return img
	}
	var n [4]int
	for i, v := range strings.SplitN(cut, ",", 4) {
		n[i], _ = strconv.Atoi(v)
	}
	return copyOf(img, image.Rect(n[0], n[1], n[0]+n[2], n[1]+n[3]).Intersect(img.Rect))
}

func pictures(b []byte) []*image.NRGBA {
	if list := TPL(b); len(list) > 0 {
		return list
	}
	var out []*image.NRGBA
	for _, n := range append(SegaTextures(b), RenderWare(b)...) {
		out = append(out, n.Img)
	}
	return out
}

func copyOf(img *image.NRGBA, r image.Rectangle) *image.NRGBA {
	if r.Empty() {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		copy(out.Pix[y*out.Stride:][:r.Dx()*4], img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):])
	}
	return out
}

// put copies a picture onto the sheet, in rows.
func (l *loader) put(img *image.NRGBA, r image.Rectangle) (at [4]int, ok bool) {
	w, h := r.Dx(), r.Dy()
	if r.Empty() || w > sheetWidth {
		return at, false
	}
	if l.x+w > sheetWidth {
		l.x, l.y, l.row = 0, l.y+l.row, 0
	}
	if l.y+h > sheetHeight {
		return at, false
	}
	for y := 0; y < h; y++ {
		copy(l.sheet.Pix[l.sheet.PixOffset(l.x, l.y+y):][:w*4], img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):])
	}
	at = [4]int{l.x, l.y, w, h}
	l.x += w + 1
	l.row = max(l.row, h+1)
	return at, true
}

// solid is the part of a picture that is not see-through.
func solid(img *image.NRGBA) image.Rectangle {
	var box image.Rectangle
	for y := 0; y < img.Rect.Dy(); y++ {
		for x := 0; x < img.Rect.Dx(); x++ {
			if img.Pix[img.PixOffset(x, y)+3] > 24 {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box
}

func half(img *image.NRGBA) *image.NRGBA {
	w, h := max(1, img.Rect.Dx()/2), max(1, img.Rect.Dy()/2)
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum [3]int
			alpha := 0
			for i := 0; i < 4; i++ {
				p := img.Pix[img.PixOffset(min(x*2+i%2, img.Rect.Dx()-1), min(y*2+i/2, img.Rect.Dy()-1)):]
				a := int(p[3])
				alpha += a
				for c := range sum {
					sum[c] += int(p[c]) * a
				}
			}
			q := out.Pix[out.PixOffset(x, y):]
			for c := range sum {
				if alpha > 0 {
					q[c] = byte(sum[c] / alpha)
				}
			}
			q[3] = byte(alpha / 4)
		}
	}
	return out
}

// clearBackground makes the colour that touches the edges see-through, starting from the edges.
func clearBackground(img *image.NRGBA) *image.NRGBA {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := copyOf(img, img.Rect)
	var key [3]int // the usual colour along the top edge
	for i := range key {
		row := make([]int, w)
		for x := range row {
			row[x] = int(out.Pix[x*4+i])
		}
		sort.Ints(row)
		key[i] = row[w/2]
	}
	seen := make([]bool, w*h)
	var todo []int
	visit := func(x, y int) {
		if x < 0 || y < 0 || x >= w || y >= h || seen[y*w+x] {
			return
		}
		seen[y*w+x] = true
		p := out.Pix[out.PixOffset(x, y):]
		far := 0
		for i := range key {
			d := int(p[i]) - key[i]
			far += d * d
		}
		if far < 1800 {
			todo = append(todo, y*w+x)
		}
	}
	for x := 0; x < w; x++ {
		visit(x, 0)
		visit(x, h-1)
	}
	for y := 0; y < h; y++ {
		visit(0, y)
		visit(w-1, y)
	}
	for len(todo) > 0 {
		at := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		x, y := at%w, at/w
		out.Pix[out.PixOffset(x, y)+3] = 0
		visit(x-1, y)
		visit(x+1, y)
		visit(x, y-1)
		visit(x, y+1)
	}
	return out
}

func round(img *image.NRGBA) *image.NRGBA {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := copyOf(img, img.Rect)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := (2*x+1-w)*h, (2*y+1-h)*w
			if dx*dx+dy*dy > w*w*h*h {
				out.Pix[out.PixOffset(x, y)+3] = 0
			}
		}
	}
	return out
}
