package daemon

import "golang.org/x/sys/unix"

// Only search permission is needed to open a known file in a directory.
const previewDirAccess = unix.O_PATH
