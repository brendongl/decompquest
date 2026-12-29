// Package registry holds the hand-in rules that ship with the app. The app refreshes them from the
// same file on the repository's main branch.
package registry

import _ "embed"

// Launch is registry/launch.json: per project, whether its maintainer agreed to receive DecompQuest
// work, how much at once, and whether it is paused. See docs/hand-in.md.
//
//go:embed launch.json
var Launch []byte
