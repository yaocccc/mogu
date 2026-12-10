package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// maxSocketPath stays below the smallest sun_path limit (104 on BSDs).
const maxSocketPath = 100

var errRemoteListen = errors.New("mogud listens on loopback only (127.0.0.1, ::1 or localhost); " +
	"for remote access put a trusted HTTPS/WSS reverse proxy or an SSH tunnel in front of it")

// checkLoopbackListen refuses any listen address that is not loopback. Host
// names other than "localhost" are refused: they may resolve anywhere.
func checkLoopbackListen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --listen address: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	host, _, _ = strings.Cut(host, "%")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errRemoteListen
}

// boundLoopback checks the address actually bound, after resolution.
func boundLoopback(a net.Addr) error {
	t, ok := a.(*net.TCPAddr)
	if !ok || !t.IP.IsLoopback() {
		return errRemoteListen
	}
	return nil
}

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
