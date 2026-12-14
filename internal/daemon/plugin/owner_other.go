//go:build !unix

package plugin

import "os"

const openFlags = 0

func owned(os.FileInfo) bool { return true }
