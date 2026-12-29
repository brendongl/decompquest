package main

import (
	"encoding/json"
	"net/http"

	"github.com/sparecycles/sparecycles/app/demo"
)

type getRoute = func(string, func(http.ResponseWriter, *http.Request))
type postRoute = func(string, bool, func(http.ResponseWriter, *http.Request))

// registerDemoRoutes adds the endpoints for the one-minute demo. The demo keeps nothing: it reads and
// writes no settings or files, starts no program and never uses the network. The recorded answers are
// plain reading matter; compiling needs the same permission as any other button.
func registerDemoRoutes(get getRoute, post postRoute) {
	get("/api/demo", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, demo.Load()) })
	post("/api/demo/check", false, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Piece string `json:"piece"`
			Code  string `json:"code"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*demo.MaxSource)).Decode(&in) != nil {
			httpErr(w, 400, "The demo could not read that code. It may be too long for this small game. Put the original back and try a smaller change.")
			return
		}
		if !demo.Known(in.Piece) {
			httpErr(w, 404, "The demo game has no piece with that name. Close the demo and open it again.")
			return
		}
		writeJSON(w, demo.Check(in.Piece, in.Code))
	})
}
