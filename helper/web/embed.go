// Package web holds the viewer page, embedded into the helper binary.
package web

import (
	"embed"
	"mime"
)

// FS is served at / (index.html) and /static/*.
//
//go:embed index.html app.js editor.js preview.js merge.js source.js style.css vendor
var FS embed.FS

func init() {
	// Fixed types, so the OS registry (Windows) cannot change how module
	// scripts and fonts are served.
	mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")
	mime.AddExtensionType(".js", "text/javascript; charset=utf-8")
	mime.AddExtensionType(".css", "text/css; charset=utf-8")
	mime.AddExtensionType(".woff2", "font/woff2")
}
