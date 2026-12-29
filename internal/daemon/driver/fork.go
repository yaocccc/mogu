package driver

import (
	"context"
	"errors"
)

var (
	ErrForkBusyTurn        = errors.New("native fork turn still running")
	ErrForkIncompleteReply = errors.New("native fork turn did not complete")
)

// ForkRequest selects the end of a native turn by its user item cursor.
// Entry is scoped to Key, never an array index or message text.
type ForkRequest struct {
	Key   NativeKey
	CWD   string
	Entry string
	// For an authenticated projected history, Entry is the native user
	// cursor behind the displayed item. Displayed pins the branch prefix
	// seen by the caller, even when newer turns have since been appended.
	Displayed Span
	Name      string
	// TrackUsers requests a cursor translation only for these native users.
	TrackUsers map[string]bool
	// Validate checks the actor's cursor and writer immediately before
	// committing the child. latest means there is no subsequent user turn.
	Validate func(ctx context.Context, latest bool) error
}

type ForkResult struct {
	Metadata    Metadata // independent, persisted child; no live binding
	Turn        int      // 1-based user message number in the source
	Name        string   // verified child display name when set by the adapter
	CopiedUsers []string // verified child cursors for copied TrackUsers entries
}

// Forker is optional on cold drivers and live bindings. Do not fall back to
// a cold call on a live writer or retry a possibly delivered fork.
type Forker interface {
	Fork(context.Context, ForkRequest) (ForkResult, error)
}
