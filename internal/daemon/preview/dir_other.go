//go:build unix && !linux

package preview

import "golang.org/x/sys/unix"

const dirAccess = unix.O_RDONLY
