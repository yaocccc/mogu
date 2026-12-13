//go:build !unix

package runtime

import (
	"errors"
	"os/exec"
)

type SessionLease struct{}

func (*SessionLease) pendingFinish() bool       { return false }
func (*SessionLease) CheckIdentity() error      { return errors.New("session claim unsupported") }
func (l *SessionLease) CloseObservation() error { return l.Close() }
func (*SessionLease) Released() bool            { return true }

func RecoverPiSession(path string) error {
	return errors.New("Pi session recovery requires Unix file locking")
}

func ProbeSession(agentDir, path string) (SessionStatus, error) {
	if path == "" {
		return SessionStatus{}, nil
	}
	return SessionStatus{}, errors.New("persistent sessions require Unix file locking on this platform")
}
func AcquireSessionObservation(agentDir, path string) (*SessionLease, error) {
	return AcquireSession(agentDir, path)
}
func AcquireSession(agentDir, path string) (*SessionLease, error) {
	return nil, errors.New("persistent sessions require Unix file locking on this platform")
}
func (l *SessionLease) Close() error { return nil }
func (l *SessionLease) attach(cmd *exec.Cmd) error {
	return errors.New("session lock inheritance is unsupported")
}
func (l *SessionLease) started(pid int) error                  { return nil }
func (l *SessionLease) finish(clean bool, reason string) error { return nil }
func (l *SessionLease) retryFinish() (bool, error)             { return false, nil }

func (l *SessionLease) prepareFile() error {
	return errors.New("persistent sessions require Unix file locking")
}
func (l *SessionLease) abortStart() error { return nil }
