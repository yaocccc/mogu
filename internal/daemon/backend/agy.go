package backend

import (
	"cmp"
	"errors"
	"os"
	"os/exec"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func init() {
	register(Factory{
		Kind: "agy", Name: "Antigravity CLI",
		Capabilities: agy.Capabilities(),
		Projection:   Projection{EventualHistory: true, LiveContext: true, TurnProgress: true},
		args:         agy.StartupArgs,
		configure:    configureAgy,
		storage: func(d driver.Driver) Storage {
			if a, ok := d.(*agy.Driver); ok && a != nil {
				return Storage{Root: a.StorageRoot()}
			}
			return Storage{}
		},
		Check: checkAgy,
	})
}

func configureAgy(o Options) (Result, error) {
	bin := cmp.Or(o.Bin, "agy")
	if err := ValidatePaths(bin, ""); err != nil {
		return Result{}, err
	}
	d, err := agy.New(agy.Config{Bin: bin, Root: o.Root, Args: o.Args})
	if err != nil {
		reason := "Antigravity CLI storage unavailable"
		if errors.Is(err, store.ErrDesktopStore) {
			reason = "Antigravity desktop storage is not supported; use antigravity-cli"
		}
		return Result{Root: o.Root, Health: driver.Unavailable, Reason: reason}, nil
	}
	r := Result{Driver: d, Root: d.StorageRoot(), Health: driver.Ready}
	if _, err := exec.LookPath(bin); err != nil {
		r.Health, r.Reason = driver.Unavailable, "Antigravity CLI executable not available"
	}
	return r, nil
}

func checkAgy(d driver.Driver) (bool, string) {
	info, err := os.Lstat(d.(*agy.Driver).StorageRoot())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, "Antigravity CLI directory not created yet"
	case err != nil || !info.IsDir():
		return false, "Antigravity CLI storage unavailable"
	}
	return true, ""
}
