//go:build web && !noweb

package web

import "embed"

// make mogud builds the current Web sources. Leave uncompressed JS/CSS in dist/.
const dist = "dist/"

//go:embed public dist/index.html dist/web-build.json dist/assets/*.js.gz dist/assets/*.css.gz
var assets embed.FS
