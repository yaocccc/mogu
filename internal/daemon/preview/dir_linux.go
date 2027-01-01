package preview

import "golang.org/x/sys/unix"

// Only search permission is needed to open a known file in a directory.
const dirAccess = unix.O_PATH
