// Package tinyhelper exposes the repository's embedded legal notices to its app.
package tinyhelper

import (
	"embed"
	"io/fs"
)

// Keep LICENSE and all third-party notices available in the standalone EXE,
// without maintaining duplicate copies of the root license files.
//
//go:embed LICENSE licenses/*.txt
var notices embed.FS

// NoticeFiles returns the read-only license files embedded in the application.
func NoticeFiles() fs.ReadFileFS { return notices }
