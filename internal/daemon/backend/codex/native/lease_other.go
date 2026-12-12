//go:build !unix

package native

import (
	"os"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// No verified user-scoped registry implementation on this platform.
type Lease struct{}

func (s Scope) AcquireIdle(k driver.NativeKey) (*Lease, error) { return nil, ErrOwnership }

func canonicalRoot(string) (string, error) { return "", ErrOwnership }

func checkedRoot(string) (os.FileInfo, string, error)    { return nil, "", ErrOwnership }
func (s Scope) Acquire(driver.NativeKey) (*Lease, error) { return nil, ErrOwnership }
func (*Lease) Check() error                              { return ErrOwnership }
func (*Lease) Close() error                              { return ErrOwnership }
