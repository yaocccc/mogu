//go:build (!unix && !windows) || aix

package statefile

import (
	"errors"
	"os"
)

func tryLock(*os.File) (bool, error) {
	return false, errors.New("activity ledger locking unsupported")
}
