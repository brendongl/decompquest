// Package webui holds the dashboard's static files, shared by the app and the relay
// (the relay serves its own trusted copy so a hostile computer can't serve scripts on the relay's origin).
package webui

import (
	"embed"
	"io/fs"
)

//go:embed static
var embedded embed.FS

// FS is the static UI rooted at its folder (index.html, app.js, app.css, ...).
var FS, _ = fs.Sub(embedded, "static")
