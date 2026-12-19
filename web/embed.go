// Package web embeds the built SPA (SPEC.md §3, §15.1) so the binary carries its
// own assets. The embed must live beside the directory it names — Go forbids
// `//go:embed ../../web/dist` — so this tiny package is the only place the built
// output is compiled in; cmd/velo is its only importer.
//
// A committed placeholder, web/dist/.gitkeep, keeps `//go:embed all:dist`
// compiling on a fresh clone, where nothing has run `vite build` yet (plan
// §2.2). A missing index.html is not a build failure: the API edge answers 503
// with "run make web".
package web

import (
	"embed"
	"io/fs"
)

// dist is the built SPA. `all:` includes the .gitkeep placeholder, so the
// pattern matches even before the first build.
//
//go:embed all:dist
var dist embed.FS

// FS returns the embedded build output rooted at dist, as an fs.ReadDirFS (the
// shape statigz.FileServer takes).
func FS() fs.ReadDirFS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// fs.Sub on a compile-time-embedded directory cannot fail.
		panic("web: sub dist: " + err.Error())
	}

	readDirFS, ok := sub.(fs.ReadDirFS)
	if !ok {
		panic("web: embedded dist is not a ReadDirFS")
	}

	return readDirFS
}
