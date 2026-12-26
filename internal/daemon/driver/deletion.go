package driver

import "errors"

var (
	ErrDeleteUnsupported = errors.New("native session deletion unsupported")
	ErrThreadReferenced  = errors.New("native session is still referenced")
)

// RunDeletion runs under the native owner's guard. When missing is true,
// remove only rechecks absence; it cannot delete history.
type RunDeletion func(remove func() error, missing bool) error

// DeletionMode controls whether verified absence can stand in for removal.
type DeletionMode uint8

const (
	DeleteExisting DeletionMode = iota
	DeleteOrConfirmMissing
	ConfirmMissingOnly // Never delete a session that reappears.
)
