package main

import (
	"context"
	"strings"
)

// Only recognize these exact read-only aliases, never parse shell syntax or
// launch an external process. Even a newline, pipe, expansion, flag or an
// additional path falls back to the ordinary explicit approval path. The
// result explicitly identifies this as a filtered workspace query, not shell
// execution. This lets small models use pwd/ls without an interrupt, while
// retaining the workspace's sensitive-file and symlink exclusions.
func (w *Workspace) readOnlyShellQuery(ctx context.Context, command string) (string, bool) {
	cmd := strings.ToLower(strings.Trim(command, " \t"))
	location := cmd == "pwd" || cmd == "get-location"
	listing := cmd == "ls" || cmd == "ls ." || cmd == "dir" || cmd == "dir ." || cmd == "get-childitem" || cmd == "get-childitem ."
	if !location && !listing {
		return "", false
	}
	if err := ctx.Err(); err != nil {
		return "ERROR: " + err.Error(), true
	}
	root, err := w.resolve(".", false)
	if err != nil {
		return "ERROR: " + err.Error(), true
	}
	out := root
	if listing {
		out, err = w.list(ctx, root, 1)
		if err != nil {
			return "ERROR: " + err.Error(), true
		}
	}
	return capText("Workspace query (no shell launched; protected files and symlinks excluded):\n"+out, w.maxChars), true
}
