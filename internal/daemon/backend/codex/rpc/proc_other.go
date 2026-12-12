//go:build !linux && !darwin

package rpc

// On other Unix systems EOF, an I/O deadline, or explicit Close starts cleanup.
// Do not reap the leader or signal a group after losing its ownership.
func observeExit(c *Client) { <-c.done }
