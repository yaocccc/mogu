package driver

import "errors"

var (
	ErrDeleteUnsupported = errors.New("native session deletion unsupported")
	ErrThreadReferenced  = errors.New("native session is still referenced")
)

// DeletionMode controls whether verified absence can stand in for removal.
type DeletionMode uint8

const (
	DeleteExisting DeletionMode = iota
	DeleteOrConfirmMissing
	ConfirmMissingOnly // Never delete a session that reappears.
)
