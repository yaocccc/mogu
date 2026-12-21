// Package session projects Pi's full session branch, not its compacted model context.
// Parts of this package are adapted from pi-goui (MIT; see LICENSE).
package session

import (
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/extensionapi"
	"github.com/yaocccc/mogu/internal/view"
)

// Published snapshots use the shared presentation types. Native tool merge
// state is private to the projection and never travels with a display item.
type ModelInfo = view.ModelInfo
type Stats = view.Stats
type Image = view.Image
type Item = view.Item

type toolFields struct {
	resultChars, argumentChars                                         int
	final, errorKnown, contentKnown, bashExecution, argumentCharsKnown bool
}

type toolState struct {
	Item
	toolFields
}

// State is owned exclusively by the UI event loop.
type State struct {
	ID, File, Name, Cwd, Thinking string
	Model                         ModelInfo
	Stats                         Stats
	Items                         []Item
	projection                    extensionapi.SessionProjection
	// MessageCount includes full-branch message records and summary boundaries,
	// independent of content blocks, wrapping, folding or thinking visibility.
	MessageCount       int
	Busy, Compacting   bool
	Steering, FollowUp []string
	historyState
	runActive        bool
	loadedState      bool
	metadataRevision uint64
	metadataChanges  map[string]uint64
}

// Native history and its transient overlays are adopted together. The
// owning State retains metadata, pending events and extension capabilities.
type historyState struct {
	records      []record
	live         []record
	tools        map[string]toolState
	toolIDs      []string
	stoppedTools map[string]bool
	aliases      map[string]string
	leaf         string
	pathIDs      map[string]bool
	serial       uint64
	active       string
	entriesCache *snapshotCache

	persistedTools map[string]bool // immutable for the lifetime of records

	// Only the same projection can seed a tail-only update.
	tailBase               *Item
	tailTool               toolFields
	tailBusy, tailFiltered bool
	// Only the owner appends. Snapshots retain immutable string prefixes.
	streamText *strings.Builder
}

type Summary struct {
	ID, Path, Name, FirstMessage, Cwd string
	Modified                          int64
	ParentSession                     string
	Fork                              *ForkProvenance
}
