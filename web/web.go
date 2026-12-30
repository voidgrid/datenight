// Package web holds the pages and the files they use, built into the program.
package web

import "embed"

// Files has templates/ and static/.
//
//go:embed templates static
var Files embed.FS
