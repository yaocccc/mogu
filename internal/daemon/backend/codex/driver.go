// Package codex implements the native App Server stdio backend. A metadata
// connection never loads, creates, or resumes a thread.
package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

type Config struct {
	Bin, Home, Account string
	Args               []string
}
type Driver struct {
	bin    string
	scope  native.Scope
	titles driver.TitleCache
}

// ResolveHome resolves the effective CODEX_HOME directory from an explicit
// override, the CODEX_HOME environment variable, or ~/.codex.
func ResolveHome(root string) (string, error) {
	if root = cmp.Or(root, os.Getenv("CODEX_HOME")); root != "" {
		return root, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".codex"), nil
}

func New(cfg Config) (*Driver, error) {
	if len(cfg.Args) != 0 {
		return nil, errors.New("codex app-server arguments not supported")
	}
	cfg.Bin = cmp.Or(cfg.Bin, "codex")
	if !filepath.IsAbs(cfg.Bin) && filepath.Base(cfg.Bin) != cfg.Bin {
		return nil, driver.ErrUnavailable
	}
	home, err := ResolveHome(cfg.Home)
	if err != nil {
		return nil, err
	}
	scope, e := native.NewScope(home, cfg.Account)
	if e != nil {
		return nil, e
	}
	return &Driver{bin: cfg.Bin, scope: scope}, nil
}
func (d *Driver) DiscoveryNamespace() string { return d.scope.Namespace() }
func (d *Driver) DiscoveryFingerprint(ctx context.Context) (string, error) {
	if _, e := d.scope.Key("probe"); e != nil {
		return "", e
	}
	return d.scope.Namespace(), ctx.Err()
}

// DashboardHome is only for historical activity scans. Recheck the pinned
// store on each scan; neither thread metadata nor the client selects paths.
func (d *Driver) DashboardHome(ctx context.Context) (string, error) {
	if _, err := d.DiscoveryFingerprint(ctx); err != nil {
		return "", err
	}
	return d.scope.Root(), nil
}

func (d *Driver) start(ctx context.Context, cwd string, experimental bool) (*rpc.Client, error) {
	if _, e := d.DiscoveryFingerprint(ctx); e != nil {
		return nil, e
	}
	cwd = cmp.Or(cwd, d.scope.Root())
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return nil, native.ErrOwnership
	}
	return rpc.Start(ctx, rpc.Config{Bin: d.bin, Dir: cwd, Home: d.scope.Root(), ExperimentalAPI: experimental})
}
func meta[T any](ctx context.Context, d *Driver, cwd string, f func(context.Context, *rpc.Client) (T, error)) (v T, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, e := d.start(ctx, cwd, false)
	if e != nil {
		return v, e
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	go rejectRequests(ctx, c)
	return f(ctx, c)
}

func rejectRequests(ctx context.Context, c *rpc.Client) {
	for ev := range c.Events() {
		if ev.Request != nil {
			_ = ev.Request.Reject(ctx, -32601)
		}
	}
}

func valid(s string) bool { return native.ValidToken(s) }

func callUnique(ctx context.Context, c *rpc.Client, method string, params, dst any) (bool, error) {
	var raw json.RawMessage
	w, err := c.Call(ctx, method, params, &raw)
	if err != nil {
		return w, err
	}
	return w, native.DecodeUnique(ctx, raw, dst)
}

type page[T any] struct {
	Data       []T
	NextCursor string
}

func pages[T any](ctx context.Context, c *rpc.Client, method string, p map[string]any, visit func(T) error) error {
	return walkPages(p, visit, func(r *page[T]) error {
		_, err := c.Call(ctx, method, p, r)
		return err
	})
}

// Unlike discovery, history and exclusion require an unambiguous page and
// explicit end-of-list (nextCursor: null), including on empty pages.
func verifiedPages[T any](ctx context.Context, c *rpc.Client, method string, p map[string]any, visit func(T) error) error {
	return walkPages(p, visit, func(r *page[T]) error {
		var result struct {
			Data       []T
			NextCursor json.RawMessage
		}
		if _, err := callUnique(ctx, c, method, p, &result); err != nil {
			if errors.Is(err, driver.ErrHistory) {
				return rpc.ErrProtocol
			}
			return err
		}
		r.Data = result.Data
		if string(result.NextCursor) != "null" && (json.Unmarshal(result.NextCursor, &r.NextCursor) != nil || r.NextCursor == "") {
			return rpc.ErrProtocol
		}
		return nil
	})
}

func walkPages[T any](p map[string]any, visit func(T) error, read func(*page[T]) error) error {
	seen := map[string]bool{}
	for len(seen) < 4096 {
		var r page[T]
		if err := read(&r); err != nil {
			return err
		}
		if r.Data == nil || r.NextCursor != "" && (!valid(r.NextCursor) || seen[r.NextCursor]) {
			return rpc.ErrProtocol
		}
		for _, v := range r.Data {
			if err := visit(v); err != nil {
				return err
			}
		}
		if r.NextCursor == "" {
			return nil
		}
		seen[r.NextCursor] = true
		p["cursor"] = r.NextCursor
	}
	return rpc.ErrLimit
}

type model struct {
	ServiceTiers              []struct{ ID, Name string }
	AdditionalSpeedTiers      []string
	Model, DisplayName        string
	Hidden, IsDefault         bool
	ContextWindow             int
	InputModalities           []string
	SupportedReasoningEfforts []struct{ ReasoningEffort string }
}

var tierSpelling = strings.NewReplacer(" ", "", "_", "", "-", "")

// Only offer speeds advertised by this model. Keep opaque native tier IDs
// inside the adapter, including the priority spelling used by some catalogs.
func (m model) speeds() map[string]string {
	tiers := map[string]string{}
	add := func(id, name string) {
		if !valid(id) || id == "default" {
			return
		}
		for _, label := range []string{id, name} {
			switch strings.ToLower(tierSpelling.Replace(label)) {
			case "fast", "priority":
				tiers["fast"] = id
				return
			case "ultrafast":
				tiers["ultrafast"] = id
				return
			}
		}
	}
	for _, tier := range m.ServiceTiers {
		add(tier.ID, tier.Name)
	}
	if len(m.ServiceTiers) == 0 {
		for _, id := range m.AdditionalSpeedTiers {
			add(id, "")
		}
	}
	if len(tiers) == 0 {
		return nil
	}
	tiers["normal"] = "default"
	return tiers
}

// model/list has no per-model provider field. The route provider is the native
// catalog, not a fabricated API provider to pass to turn/start.
const provider = "codex"

func models(ctx context.Context, c *rpc.Client) ([]driver.RouteModel, error) {
	rows := []driver.RouteModel{}
	seen := map[string]bool{}
	e := pages(ctx, c, "model/list", map[string]any{"limit": 100}, func(m model) error {
		if m.Hidden {
			return nil
		}
		if !valid(m.Model) || seen[m.Model] || len(rows) >= 8192 {
			return rpc.ErrProtocol
		}
		seen[m.Model] = true
		name := m.DisplayName
		if !valid(name) {
			name = m.Model
		}
		r := driver.RouteModel{SpeedTiers: m.speeds(), Default: m.IsDefault, Model: driver.Model{Provider: provider, ID: m.Model, Name: name}, Images: slices.Contains(m.InputModalities, "image")}
		for _, l := range m.SupportedReasoningEfforts {
			if !valid(l.ReasoningEffort) {
				return rpc.ErrProtocol
			}
			r.Thinking = append(r.Thinking, l.ReasoningEffort)
		}
		rows = append(rows, r)
		return nil
	})
	return rows, e
}
func (d *Driver) RouteModels(ctx context.Context, cwd string) ([]driver.RouteModel, error) {
	return meta(ctx, d, cwd, models)
}
func (d *Driver) Models(ctx context.Context, cwd string) ([]driver.Model, error) {
	rows, e := d.RouteModels(ctx, cwd)
	if e != nil {
		return nil, e
	}
	out := make([]driver.Model, len(rows))
	for j, m := range rows {
		out[j] = m.Model
	}
	return out, nil
}

// Keep only raw turn lengths in the metadata header. Native history is
// separately authenticated and decoded, without retaining a second copy.
type turnBytes int

func (n *turnBytes) UnmarshalJSON(raw []byte) error {
	*n = turnBytes(len(raw))
	return nil
}

type thread struct {
	Name, Model, ReasoningEffort                  string
	ID, SessionID, Cwd, HistoryMode, ForkedFromID string
	UpdatedAt                                     int64
	Source                                        json.RawMessage
	Ephemeral                                     *bool
	Status                                        struct{ Type string }
	Turns                                         []turnBytes
}

func (t thread) available() bool {
	return t.Status.Type == "notLoaded" || t.Status.Type == "idle"
}
func (t thread) main() bool {
	s := string(t.Source)
	return t.Ephemeral != nil && !*t.Ephemeral && (s == `"appServer"` || s == `"cli"` || s == `"vscode"` || s == `"exec"`)
}
func (t thread) check(id, cwd string) error {
	if !t.main() || !valid(t.ID) || !valid(t.SessionID) || t.ID != id || !filepath.IsAbs(t.Cwd) || filepath.Clean(t.Cwd) != t.Cwd || cwd != "" && cwd != t.Cwd {
		return native.ErrOwnership
	}
	return nil
}
func listFilter(archived bool) map[string]any {
	return map[string]any{"limit": 100, "modelProviders": []string{}, "sourceKinds": []string{"appServer", "cli", "vscode", "exec"}, "archived": archived}
}

// Exclusion is evidence only after the end of the accessible native catalog.
func listed(ctx context.Context, c *rpc.Client, id, cwd string, archived bool) (bool, error) {
	found := errors.New("thread found")
	p := listFilter(archived)
	if cwd != "" {
		p["cwd"] = cwd
	}
	err := pages(ctx, c, "thread/list", p, func(t thread) error {
		if t.ID != id {
			return nil
		}
		if e := t.check(id, cwd); e != nil {
			return e
		}
		return found
	})
	if errors.Is(err, found) {
		return true, nil
	}
	return false, err
}
func (d *Driver) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	return meta(ctx, d, "", func(ctx context.Context, c *rpc.Client) (driver.Page, error) {
		p := listFilter(false)
		if cursor != "" {
			if !valid(cursor) {
				return driver.Page{}, rpc.ErrProtocol
			}
			p["cursor"] = cursor
		}
		var r page[listedThread]
		if _, e := c.Call(ctx, "thread/list", p, &r); e != nil {
			return driver.Page{}, e
		}
		if r.Data == nil || r.NextCursor != "" && (!valid(r.NextCursor) || r.NextCursor == cursor) {
			return driver.Page{}, rpc.ErrProtocol
		}
		out := driver.Page{Next: r.NextCursor}
		for _, t := range r.Data {
			if !t.main() {
				continue
			}
			m, e := d.discovered(t.thread)
			if e != nil {
				return driver.Page{}, e
			}
			out.Entries = append(out.Entries, m)
		}
		return out, nil
	})
}

var _ driver.Driver = (*Driver)(nil)
var _ driver.RouteCatalog = (*Driver)(nil)
