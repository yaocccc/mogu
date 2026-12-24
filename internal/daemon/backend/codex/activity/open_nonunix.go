//go:build !unix

package activity

import "os"

const openReadOnlyFlags = os.O_RDONLY
