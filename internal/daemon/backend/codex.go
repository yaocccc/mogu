package backend

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func init() {
	register(Factory{
		Kind: "codex", Name: "Codex App Server",
		Tools:        codex.ToolNames(),
		Capabilities: codex.Capabilities(),
		Projection:   Projection{EventualHistory: true, LiveContext: true, TurnProgress: true},
		Index:        driver.IndexPolicy{IdleEvidence: driver.ReceiptEvidence},
		Detect: func() (string, bool) {
			// A relative PATH entry must not let a project supply a command.
			bin, err := exec.LookPath("codex")
			return bin, err == nil && filepath.IsAbs(bin)
		},
		configure: configureCodex,
		storage: func(d driver.Driver) Storage {
			if c, ok := d.(*codex.Driver); ok && c != nil {
				return Storage{Root: c.StorageRoot(), Deletion: true}
			}
			return Storage{}
		},
	})
}

func configureCodex(o Options) (Result, error) {
	r := Result{Root: cmp.Or(o.Root, os.Getenv("CODEX_HOME")), Health: driver.Unavailable, Reason: "Codex storage unavailable"}
	if r.Root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return r, nil
		}
		r.Root = filepath.Join(home, ".codex")
	}
	if err := ValidatePaths("", r.Root); err != nil {
		return Result{}, err
	}
	bin := cmp.Or(o.Bin, "codex")
	// Let the adapter check ownership of the original path and every link.
	d, err := codex.New(codex.Config{Bin: bin, Home: r.Root})
	if err != nil {
		return r, nil
	}
	r.Root = d.StorageRoot()
	if _, err := exec.LookPath(bin); err != nil {
		r.Reason = "Codex executable not available"
		return r, nil
	}
	return Result{Driver: d, Root: r.Root, Health: driver.Ready}, nil
}
