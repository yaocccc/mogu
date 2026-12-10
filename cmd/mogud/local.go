package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
)

// maxSocketPath stays below the smallest sun_path limit (104 on BSDs).
const maxSocketPath = 100

// listenPrivateSocket creates dir/daemon.sock with owner-only access. dir is
// the private (0700) state directory whose lock the caller holds, so a
// leftover socket can only be a crashed predecessor's; anything else at the
// path (a regular file, a directory, a link, another user's socket) is left
// untouched and refused. Closing the listener removes the socket.
func listenPrivateSocket(dir string) (net.Listener, string, error) {
	path := filepath.Join(dir, proto.LocalSocketFile)
	if len(path) > maxSocketPath {
		return nil, "", fmt.Errorf("state directory path too long for the private socket (%d > %d bytes); use a shorter --state-dir", len(path), maxSocketPath)
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 || !ownedByUs(st) {
			return nil, "", fmt.Errorf("refusing to replace %s: not a socket owned by this user", path)
		}
		if err = os.Remove(path); err != nil {
			return nil, "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", err
	}
	// The directory is 0700, so nobody else can reach the socket before
	// this tightening; the socket itself is owner-only from here on.
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, "", err
	}
	return l, path, nil
}
