package demo

import (
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"time"
)

//go:embed original.hex
var originalHex string

//go:embed answers.json
var answersJSON []byte

// Try is one recorded AI answer. Nothing about the result is recorded: the app compiles and
// checks the code again every time.
type Try struct {
	Code string `json:"code"`
	Note string `json:"note"` // the AI's own one-line comment
}

// Piece is one function of the game.
type Piece struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Effect   string `json:"effect"` // what starts working in the game
	Tries    []Try  `json:"tries"`
	Original string `json:"original"` // the bytes to match
}

type recording struct {
	Model    string  `json:"model"`
	Recorded string  `json:"recorded"`
	Pieces   []Piece `json:"pieces"`
}

// Game is everything the page needs to start.
type Game struct {
	Name     string  `json:"name"`
	Model    string  `json:"model"`    // who wrote the recorded answers
	Recorded string  `json:"recorded"` // when
	Bytes    int     `json:"bytes"`
	Pieces   []Piece `json:"pieces"`
}

var (
	originals map[string][]byte
	game      Game
)

func init() {
	_, code, err := ParseOriginal(originalHex)
	if err != nil {
		panic(err)
	}
	originals = code
	var rec recording
	if err := json.Unmarshal(answersJSON, &rec); err != nil {
		panic("demo answers: " + err.Error())
	}
	game = Game{Name: "Kettle Hop", Model: rec.Model, Recorded: rec.Recorded, Pieces: rec.Pieces}
	for i := range game.Pieces {
		b := originals[game.Pieces[i].ID]
		game.Pieces[i].Original = hex.EncodeToString(b)
		game.Bytes += len(b)
	}
}

// Load returns the demo game with its recorded answers.
func Load() Game { return game }

// Known says whether id is a piece of the demo game.
func Known(id string) bool { return originals[id] != nil }

// Check compiles source for real and compares every byte with the original piece.
func Check(id, source string) Result {
	start := time.Now()
	original := originals[id]
	code, err := Compile(id, source)
	var res Result
	if err != nil {
		res = Result{Total: len(original), Wrong: len(original), Error: err.Error()}
	} else {
		res = compare(original, code)
	}
	res.Micros = time.Since(start).Microseconds()
	return res
}
