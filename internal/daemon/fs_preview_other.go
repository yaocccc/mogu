//go:build !unix

package daemon

import "github.com/yaocccc/mogu/internal/proto"

// No file preview without ownership checks and nonblocking, no-follow opens.
const previewSupported = false

func readFilePreview(Config, string, string) (proto.FSPreviewResult, error) {
	return proto.FSPreviewResult{}, previewNotFound()
}
