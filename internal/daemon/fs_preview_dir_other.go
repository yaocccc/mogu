//go:build unix && !linux

package daemon

import "golang.org/x/sys/unix"

const previewDirAccess = unix.O_RDONLY
