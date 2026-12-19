//go:build !unix

package main

import "io"

func runResetIndex(dir string, _ io.Reader, _ io.Writer) error {
	_, err := lockState(dir) // daemon locking is unavailable
	return err
}
