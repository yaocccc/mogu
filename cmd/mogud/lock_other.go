//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package main

import "errors"

func lockState(string) (func(), error) {
	return nil, errors.New("daemon requires Unix session locking; use WSL on Windows")
}
