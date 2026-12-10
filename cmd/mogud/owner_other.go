//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package main

import "os"

// ownedByUs cannot be checked here; the daemon does not run on these
// systems (see lock_other.go).
func ownedByUs(os.FileInfo) bool { return false }
