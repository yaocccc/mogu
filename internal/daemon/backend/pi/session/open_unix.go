//go:build unix

package session

import (
	"os"
	"syscall"
)

const openReadOnlyFlags = os.O_RDONLY | syscall.O_NONBLOCK
