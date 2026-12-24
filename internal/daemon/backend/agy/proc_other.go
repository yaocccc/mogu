//go:build !linux && !darwin

package agy

func observeExit(c *client) { <-c.done }
