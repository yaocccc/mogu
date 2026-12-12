package codex

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

// Existing Codex dialog-display predicate. History export uses the shared policy below.
var sensitive = regexp.MustCompile(`(?i)(password|passphrase|passwd|credential|api[ _-]?key|private[ _-]?key|secret|authorization|bearer|\btoken\s*[:=]|access[ _-]?token|refresh[ _-]?token|session[ _-]?cookie|ssh-(?:rsa|ed25519)|seed phrase|mnemonic|-----BEGIN|://[^\s/]+@|[A-Za-z0-9+/=_-]{32,}|\b(?:sk-|gh[pousr]_|xox[baprs]-)|密码|密钥|口令|助记词|凭据)`)

func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == "codex" && k.Namespace == d.DiscoveryNamespace() && (r.Role == "user" || r.Role == "assistant")
}

func (d *Driver) ExportRecord(k driver.NativeKey, r driver.Record) (bool, bool) {
	a, req, _ := d.ExportRecordReason(k, r)
	return a, req
}

// ExportRecordReason adds a body-free explanation to the legacy two-bit policy.
func (d *Driver) ExportRecordReason(k driver.NativeKey, r driver.Record) (bool, bool, error) {
	if !d.PublicRecord(k, r) {
		return false, false, nil
	}
	_, allowed, required, reason := handoff.LegacyExportText(r.Role, r.Text)
	return allowed, required, reason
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

// Read-only preflight while the controller owns the target. The binding
// repeats this check against its own session immediately before writing.
func (d *Driver) CheckTransferCapacity(ctx context.Context, k driver.NativeKey, cwd string, in driver.Input) error {
	_, e := meta(ctx, d, cwd, func(ctx context.Context, c *rpc.Client) (bool, error) {
		return true, d.checkPrefix(ctx, c, k, cwd, "", in)
	})
	return e
}
func (b *binding) checkPrefix(ctx context.Context, in driver.Input) error {
	return b.d.checkPrefix(ctx, b.c, b.src.Key, b.cwd, b.sessionID, in)
}
func (d *Driver) checkPrefix(ctx context.Context, c *rpc.Client, k driver.NativeKey, cwd, sid string, in driver.Input) error {
	if in.Intent != "next" || in.PrefixStart == nil || in.PrefixStart.Fingerprint == "" {
		return driver.ErrHistory
	}
	room, e := d.prefixLimit(ctx, c, cwd, in)
	if e != nil {
		return e
	}
	s, e := d.load(ctx, c, k, cwd)
	if e != nil {
		return e
	}
	p, e := s.projection.Project(driver.Span{})
	if e != nil || sid != "" && s.header.SessionID != sid || p.History.Through != in.PrefixStart.Through || p.History.Fingerprint != in.PrefixStart.Fingerprint {
		return driver.ErrHistory
	}
	for _, j := range s.header.Turns {
		room -= len(j)
		if room <= 0 {
			return handoff.ErrBudget
		}
	}
	return nil
}
func (s snapshot) firstUser(k driver.NativeKey, turn string) (string, error) {
	for _, raw := range s.header.Turns {
		var t struct {
			ID    string
			Items []struct {
				Type, ID string
				Content  json.RawMessage
			}
		}
		if json.Unmarshal(raw, &t) != nil {
			return "", driver.ErrHistory
		}
		if t.ID != turn {
			continue
		}
		if len(t.Items) == 0 {
			return "", driver.ErrNotFound
		}
		if t.Items[0].Type != "userMessage" {
			return "", driver.ErrHistory
		}
		// Prefix handoffs use exactly one text part. Do not authenticate
		// a projected string that discarded another input part, or a turn
		// with several possible user messages.
		for _, other := range t.Items[1:] {
			if other.Type == "userMessage" {
				return "", driver.ErrHistory
			}
		}
		var parts []struct {
			Type string
			Text *string
		}
		if json.Unmarshal(t.Items[0].Content, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" || parts[0].Text == nil {
			return "", driver.ErrHistory
		}
		return native.Cursor(k, t.ID, t.Items[0].ID)
	}
	return "", driver.ErrNotFound
}
func (d *Driver) ReadAcceptedInput(ctx context.Context, k driver.NativeKey, r driver.Receipt) (driver.History, driver.Record, error) {
	var h driver.History
	var rec driver.Record
	if r.State != driver.Accepted || !valid(r.TurnID) || (r.MessageID != "" && !valid(r.MessageID)) {
		return h, rec, driver.ErrHistory
	}
	s, e := d.read(ctx, k)
	if e != nil {
		return h, rec, e
	}
	id, e := s.firstUser(k, r.TurnID)
	if e != nil {
		return h, rec, e
	}
	if r.MessageID != "" && id != r.MessageID {
		return h, rec, driver.ErrHistory
	}
	p, e := s.projection.Project(driver.Span{Through: id})
	if e != nil || len(p.History.Records) == 0 {
		return h, rec, driver.ErrHistory
	}
	rec = p.History.Records[len(p.History.Records)-1]
	if rec.Role != "user" {
		return h, rec, driver.ErrHistory
	}
	if rec.Parent == "" {
		h.Fingerprint = s.projection.RootFingerprint()
		return h, rec, nil
	}
	p, e = s.projection.Project(driver.Span{Through: rec.Parent})
	return p.History, rec, e
}
func (d *Driver) RecoverReceipt(ctx context.Context, k driver.NativeKey, ack, item string) (driver.Receipt, error) {
	r := driver.Receipt{State: driver.Accepted, TurnID: ack, MessageID: item}
	_, row, e := d.ReadAcceptedInput(ctx, k, r)
	if e != nil {
		return driver.Receipt{}, e
	}
	r.MessageID = row.ID
	return r, nil
}
