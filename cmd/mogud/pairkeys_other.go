//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package main

import "os"

// Without poll(2) keys are not read: Ctrl+C (a signal) or the window's end
// stops the wait, and "mogud pair approve CODE" approves from another
// terminal.
func fileKeys(*os.File) keySource { return noKeys{} }
