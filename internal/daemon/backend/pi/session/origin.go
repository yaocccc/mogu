package session

import (
	"fmt"
	"os"
)

// ForkProvenance is Mogu's optional moguFork header field. It records the
// exact branch point for the UI, never a conversation entry or model input.
// ParentSession remains the native direct-parent path on the session header.
type ForkProvenance struct {
	Version       int    `json:"version"`
	SourceID      string `json:"sourceId"`
	UserEntryID   string `json:"userEntryId"`
	CutoffEntryID string `json:"cutoffEntryId"`
	Turn          int    `json:"turn"`
}

type Header struct {
	Type          string          `json:"type"`
	ID            string          `json:"id"`
	Cwd           string          `json:"cwd"`
	ParentSession string          `json:"parentSession,omitempty"`
	Fork          *ForkProvenance `json:"moguFork,omitempty"`
}

// ReadHeader rejects symlinked paths and checks the opened file identity.
// expectedID prevents an old relationship
// from opening a different session that has replaced the file at that path.
func ReadHeader(path, expectedID string) (Header, error) {
	if _, err := regularSessionPath(path); err != nil {
		return Header{}, err
	}
	h, f, _, opened, err := openPreview(path)
	if err != nil {
		return Header{}, err
	}
	f.Close()
	if expectedID != "" && h.ID != expectedID {
		return Header{}, fmt.Errorf("session identity changed or invalid header")
	}
	final, err := regularSessionPath(path)
	if err != nil || !os.SameFile(opened, final) {
		return Header{}, fmt.Errorf("session file changed while reading")
	}
	return h, nil
}

func normalizeOrigin(h *Header) {
	if p := h.Fork; p != nil && (p.Version != 1 || p.SourceID == "" || p.UserEntryID == "" || p.CutoffEntryID == "" || p.Turn < 1 || h.ParentSession == "") {
		// Unknown/invalid UI metadata cannot establish an exact location.
		h.Fork = nil
	}
}
