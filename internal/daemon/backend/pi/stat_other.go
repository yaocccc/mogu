//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package pi

import (
	"os"
	"reflect"
)

func sameFileMetadata(a, b os.FileInfo) bool {
	return reflect.DeepEqual(a.Sys(), b.Sys())
}
