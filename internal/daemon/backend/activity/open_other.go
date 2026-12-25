//go:build !unix

package activity

import "os"

const OpenReadOnlyFlags = os.O_RDONLY
