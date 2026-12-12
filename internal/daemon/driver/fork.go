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
}

type ForkResult struct {
	Metadata Metadata // independent, persisted child; no live binding
	Turn     int      // 1-based user message number in the source
}

// Forker is optional on cold drivers and live bindings. Do not fall back to
// a cold call on a live writer or retry a possibly delivered fork.
type Forker interface {
	Fork(context.Context, ForkRequest) (ForkResult, error)
}
