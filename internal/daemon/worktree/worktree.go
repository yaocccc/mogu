// Package worktree checks Git checkout membership and manages linked checkouts.
// The caller authorizes operations and serializes mutations.
package worktree

import (
	"context"
	"errors"
	"os"
)

// Runner uses the daemon's bounded, non-interactive Git command and its
// platform-specific ownership check. Git must never return partial output.
type Runner struct {
	Git         func(ctx context.Context, cwd string, args ...string) (string, error)
	OwnedByUser func(os.FileInfo) bool
}

type Entry struct {
	Cwd    string
	Branch string
	Head   string
}

type CreateParams struct {
	Cwd                 string
	Name                string
	Base                string
	Branch              string
	Path                string
	OverwriteBranchHead string // reset only if the confirmed tip is still current
}

type Kind uint8

const (
	Failure Kind = iota
	Invalid
	NotFound
	Conflict
)

// Error contains only safe diagnostics. BranchHead is set only for a local
// branch that can be reset with explicit confirmation.
type Error struct {
	Kind       Kind
	Message    string
	BranchHead string
}

func (e *Error) Error() string { return e.Message }

func problem(kind Kind, message string) error { return &Error{Kind: kind, Message: message} }

// Creation may have left a branch or a directory behind. Never retry it.
var (
	ErrUnknown   = errors.New("worktree creation outcome unknown; inspect before retrying")
	ErrAddFailed = errors.New("Git worktree creation failed; inspect branch and path")
)
