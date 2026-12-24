//go:build !unix

package session

import "os"

const openReadOnlyFlags = os.O_RDONLY
