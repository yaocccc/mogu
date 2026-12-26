//go:build !unix

package daemon

import "github.com/yaocccc/mogu/internal/proto"

// No file preview without nonblocking, no-follow opens.
const previewSupported = false

func readFilePreview(string, string) (proto.FSPreviewResult, error) {
	return proto.FSPreviewResult{}, previewNotFound()
}
