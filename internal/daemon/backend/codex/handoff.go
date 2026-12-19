package codex

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

// Codex dialog-display predicate. History export uses the shared handoff policy.
var sensitive = regexp.MustCompile(`(?i)(password|passphrase|passwd|credential|api[ _-]?key|private[ _-]?key|secret|authorization|bearer|\btoken\s*[:=]|access[ _-]?token|refresh[ _-]?token|session[ _-]?cookie|ssh-(?:rsa|ed25519)|seed phrase|mnemonic|-----BEGIN|://[^\s/]+@|[A-Za-z0-9+/=_-]{32,}|\b(?:sk-|gh[pousr]_|xox[baprs]-)|密码|密钥|口令|助记词|凭据)`)

func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == "codex" && k.Namespace == d.DiscoveryNamespace() && (r.Role == "user" || r.Role == "assistant")
}

// Some servers advertise a per-model window; absence is not capacity.
// A configured window alone is evidence only for its own effective model.
type budgetModel struct {
	Model             string
	InputModalities   []string
	Hidden, IsDefault bool
	ContextWindow     int
}

func unavailable(code handoff.Reason) error { return errors.Join(code, driver.ErrUnavailable) }
func modelRoom(m budgetModel, configModel string, configured int, textBytes int) (int, error) {
	if !slices.Contains(m.InputModalities, "text") {
		return 0, unavailable("handoff_model_text_input_unconfirmed")
	}
	w := m.ContextWindow
	if configured > 0 {
		if w > 0 {
			w = min(w, configured)
		} else if configModel == m.Model || configModel == "" && m.IsDefault {
			w = configured
		}
	}
	if w <= 0 {
		return 0, unavailable("handoff_model_window_unconfirmed")
	}
	n := min(w/2, 8<<20) - textBytes
	if n <= 0 {
		return 0, handoff.ErrBudget
	}
	return n, nil
}
func (d *Driver) prefixLimit(ctx context.Context, c *rpc.Client, cwd string, in driver.Input) (int, error) {
	if len(in.Images) > 0 {
		return 0, unavailable("handoff_image_readback_unsupported")
	}
	if in.Provider != provider || !valid(in.Model) {
		return 0, unavailable("handoff_model_unconfirmed")
	}
	var m *budgetModel
	if err := pages(ctx, c, "model/list", map[string]any{"limit": 100}, func(row budgetModel) error {
		if row.Model == in.Model && !row.Hidden {
			if m != nil {
				return rpc.ErrProtocol
			}
			m = &row
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if m == nil {
		return 0, unavailable("handoff_model_unconfirmed")
	}
	var r struct {
		Config struct {
			Model    string
			Window   int    `json:"model_context_window"`
			Provider string `json:"model_provider"`
		}
	}
	if _, e := c.Call(ctx, "config/read", map[string]any{"cwd": cwd, "includeLayers": false}, &r); e != nil {
		return 0, e
	}
	room, err := modelRoom(*m, r.Config.Model, r.Config.Window, len(in.Text))
	if errors.Is(err, handoff.Reason("handoff_model_window_unconfirmed")) && (r.Config.Provider == "" || r.Config.Provider == "openai") {
		if w := d.cachedWindow(ctx, in.Model); w > 0 {
			m.ContextWindow = w
			return modelRoom(*m, r.Config.Model, r.Config.Window, len(in.Text))
		}
	}
	return room, err
}
func (d *Driver) PrefixBudget(ctx context.Context, cwd string, in driver.Input) (int, error) {
	return meta(ctx, d, cwd, func(ctx context.Context, c *rpc.Client) (int, error) { return d.prefixLimit(ctx, c, cwd, in) })
}
