//go:build unix

package activity

import (
	"os"
	"syscall"
)

const openReadOnlyFlags = os.O_RDONLY | syscall.O_NONBLOCK
