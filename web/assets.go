//go:build !web && !noweb

package web

import "embed"

// Go installs use the snapshot committed with the release, never a local dist/.
const dist = "prebuilt/"

//go:embed public prebuilt/index.html prebuilt/web-build.json prebuilt/assets/*.js.gz prebuilt/assets/*.css.gz
var assets embed.FS
