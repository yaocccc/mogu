package backend

import (
	"cmp"
	"os/exec"

	"github.com/yaocccc/mogu/internal/daemon/backend/brand"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func init() {
	register(Factory{
		Kind: "codex", Name: "Codex App Server", Identity: brand.OpenAI,
		order:        -1, // Keep the original second choice and two-driver shortcut in mogud init.
		Tools:        codex.ToolNames(),
		Capabilities: codex.Capabilities(),
		Projection:   Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true},
		Index:        driver.IndexPolicy{IdleEvidence: driver.ReceiptEvidence},
		Detect:       func() (string, bool) { return detectExecutable("codex") },
		configure:    configureCodex,
		storage: func(d driver.Driver) Storage {
			if c, ok := d.(*codex.Driver); ok && c != nil {
				return Storage{Root: c.StorageRoot(), Deletion: true}
			}
			return Storage{}
		},
	})
}

func configureCodex(o Options) (Result, error) {
	r := Result{Health: driver.Unavailable, Reason: "Codex storage unavailable"}
	root, err := codex.ResolveHome(o.Root)
	if err != nil {
		return r, nil
	}
	r.Root = root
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
