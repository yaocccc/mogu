//go:build unix

package activity

import (
	"os"
	"syscall"
)

const OpenReadOnlyFlags = os.O_RDONLY | syscall.O_NONBLOCK
