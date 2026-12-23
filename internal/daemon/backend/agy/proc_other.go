//go:build !linux && !darwin

package agy

func observeExit(c *Client) { <-c.done }
