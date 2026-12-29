// Package web provides the optional built-in browser client.
package web

import "net/http"

// UI is nil in Go-only builds.
var UI http.Handler
