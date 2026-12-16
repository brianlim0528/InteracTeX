// Package web holds the viewer page, embedded into the helper binary.
package web

import "embed"

// FS is served at / (index.html) and /static/*.
// Task 9 extends the pattern with app.js, style.css and vendor/.
//
//go:embed index.html
var FS embed.FS
