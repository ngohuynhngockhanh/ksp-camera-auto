//go:build prod_obf

// Package web bundles the Mức 2 obfuscated static web UI into the release
// binary via go:embed so the tool ships as a single self-contained executable.
package web

import (
	"embed"
	"io/fs"
)

// IsProdObf reports whether embedded frontend assets are Mức 2 obfuscated.
const IsProdObf = true

//go:embed static_dist
var files embed.FS

// Static returns the UI file system rooted at the static_dist directory.
func Static() (fs.FS, error) {
	return fs.Sub(files, "static_dist")
}
