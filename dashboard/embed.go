// Package dashboard has the built management console inside the controller.
package dashboard

import (
	"embed"
	"io/fs"
)

// The folder has only a placeholder until `npm run build` has been run.
//
//go:embed all:dist
var dist embed.FS

// Files is the built console.
func Files() fs.FS {
	f, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return f
}
