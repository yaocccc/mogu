// Package tooldefs embeds optional per-backend tool declarations. A backend
// opts in by adding <kind>/tools.json and optionally <kind>/card-*.json.
// Keep this package data-only: adapters can themselves depend on toolview.
package tooldefs

import "embed"

//go:embed */*.json
var Files embed.FS
