// Package web provides the optional built-in browser client.
package web

import (
	"net/http"

	"github.com/yaocccc/mogu/internal/proto"
)

// UI is nil when built with -tags noweb.
var UI http.Handler

// Bundle packages the same embedded files for paired clients. Nil without Web.
var Bundle func() (proto.WebBundle, error)
