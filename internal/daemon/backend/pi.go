package backend

import (
	"cmp"
	"errors"
	"os"
	"os/exec"

	"github.com/yaocccc/mogu/internal/daemon/backend/brand"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func init() {
	register(Factory{
		Kind: "pi", Name: "Pi", Identity: brand.Pi, Implicit: true,
		Tools:        []string{"read", "bash", "powershell", "edit", "write", "grep", "find", "ls", pi.QuestionTool},
		CustomNames:  true,
		Capabilities: pi.Capabilities(),
		Projection:   Projection{RecordedContext: true},
		Index:        pi.IndexPolicy(),
		args:         pi.StartupArgs,
		configure:    configurePi,
		storage: func(d driver.Driver) Storage {
			if p, ok := d.(*pi.Driver); ok && p != nil {
				return Storage{Root: p.StorageRoot(), Files: true}
			}
			return Storage{}
		},
		Check: checkPi,
	})
}

func configurePi(o Options) (Result, error) {
	bin := cmp.Or(o.Bin, os.Getenv("PI_BIN"), "pi")
	if err := ValidatePaths(bin, ""); err != nil {
		return Result{}, err
	}
	d, err := pi.New(pi.Config{
		Bin: bin, AgentDir: o.Root, Args: o.Args, FileAliases: o.FileAliases,
		UsageCacheDir: o.UsageCacheDir, UsageTransport: o.UsageTransport,
	})
	if err != nil {
		return Result{Root: o.Root, Health: driver.Unavailable, Reason: "Pi storage unavailable"}, nil
	}
	r := Result{Driver: d, Root: d.StorageRoot(), Health: driver.Ready}
	if _, err := exec.LookPath(bin); err != nil {
		r.Health, r.Reason = driver.Unavailable, "Pi executable not available"
	}
	return r, nil
}

func checkPi(d driver.Driver) (bool, string) {
	p, ok := d.(*pi.Driver)
	if !ok || p == nil {
		return false, "Pi storage unavailable"
	}
	// A first run can create a missing agent directory, not replace a file.
	info, err := os.Lstat(p.StorageRoot())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, "Pi agent directory not created yet"
	case err != nil || !info.IsDir():
		return false, "Pi storage unavailable"
	}
	return true, ""
}
