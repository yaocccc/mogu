// Package pi adapts Pi's native JSONL storage and RPC process to driver.
// All executable paths, arguments and the agent namespace come from daemon
// configuration. No client message or history record selects an executable.
package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

type Config struct {
	Bin, AgentDir string
	Args          []string

	UsageCacheDir  string            // private quota cache directory; empty disables persistence
	UsageTransport http.RoundTripper // nil uses each provider's restricted transport
}
type Driver struct {
	active sync.Map // exact native key -> authenticated binding
	cfg    Config
	root   string
	titles driver.TitleCache
}

var _ driver.Driver = (*Driver)(nil)

// LegacyConfig supplies a detached copy to the daemon composition root. Old
// file-based sessions must use the same native bin, arguments and store.
func (d *Driver) LegacyConfig() Config { cfg := d.cfg; cfg.Args = slices.Clone(cfg.Args); return cfg }

func New(cfg Config) (*Driver, error) {
	agent, err := rpc.SessionAgentDir(cfg.AgentDir)
	if err != nil {
		return nil, err
	}
	cfg.AgentDir = agent
	cfg.Args = slices.Clone(cfg.Args)
	return &Driver{cfg: cfg, root: filepath.Join(agent, "sessions")}, nil
}

func (d *Driver) Models(ctx context.Context, cwd string) ([]driver.Model, error) {
	rows, err := d.RouteModels(ctx, cwd)
	var out []driver.Model
	for _, r := range rows {
		out = append(out, r.Model)
	}
	return out, err
}
func (cfg PreviewConfig) routePreview() (proto.ModelsPreviewResult, []proto.ModelPreview) {
	var st session.State
	cfg.Apply(&st)
	p := cfg.Result(&st)
	if len(cfg.enabled) > 0 || len(p.Available) == 0 {
		return p, p.Models
	}
	return p, p.Available
}

func (d *Driver) RouteModels(ctx context.Context, cwd string) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("absolute preview directory required")
	}
	cfg := ReadPreviewConfig(d.cfg.AgentDir, cwd)
	p, models := cfg.routePreview()
	var out []driver.RouteModel
	for _, m := range models {
		preferred := m.Provider == p.Current.Provider && m.ID == p.Current.ID
		if p.Current.Provider == "" && p.Current.ID == "" {
			preferred = len(out) == 0
		}
		// The local catalog may omit input or the entire default model. Allow
		// an image attempt in that case; dispatch still requires live Pi proof.
		input := cfg.catalog[[2]string{m.Provider, m.ID}].Input
		out = append(out, driver.RouteModel{Default: preferred, Model: driver.Model{Provider: m.Provider, ID: m.ID, Name: m.Name}, Thinking: m.Levels, Images: input == nil || slices.Contains(input, "image")})
	}
	return out, ctx.Err()
}

func (d *Driver) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(r.CWD) {
		return nil, errors.New("absolute execution directory required")
	}
	cwd := filepath.Clean(r.CWD)
	st, err := os.Stat(cwd)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errors.New("execution directory is not a directory")
	}
	var rel string
	var expected driver.NativeKey
	var before os.FileInfo
	if r.Resume != nil && r.CreatePath != "" {
		return nil, driver.ErrHistory
	}
	if r.Resume != nil {
		expected = *r.Resume
		if _, ok := d.active.Load(expected); ok {
			return nil, driver.ErrBusy
		}
		_, rel, err = d.locator(expected)
		if err != nil {
			return nil, err
		}
		h, info, err := d.inspect(rel)
		if err != nil {
			return nil, err
		}
		before = info
		if !d.matches(expected, rel, h.ID, info) || !filepath.IsAbs(h.Cwd) || filepath.Clean(h.Cwd) != cwd {
			return nil, driver.ErrHistory
		}
	} else if r.CreatePath != "" {
		rel = r.CreatePath
		if !validRelative(rel) {
			return nil, driver.ErrHistory
		}
		if _, e := os.Lstat(filepath.Join(d.root, rel)); !errors.Is(e, os.ErrNotExist) {
			return nil, driver.ErrHistory
		}
	} else {
		rel, err = d.ReserveCreatePath(cwd)
		if err != nil {
			return nil, err
		}
	}
	path := filepath.Join(d.root, rel)
	if err = d.check(rel, r.Resume == nil); err != nil {
		return nil, err
	}
	var selected os.FileInfo
	c, err := rpc.Start(rpc.Config{Bin: d.cfg.Bin, Cwd: cwd, AgentDir: d.cfg.AgentDir, SessionFile: path, Args: d.cfg.Args, ResumeThinking: func(path string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := d.check(rel, false); err != nil {
			return "", err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		selected = info
		if before == nil {
			if info.Size() != 0 {
				return "", driver.ErrHistory
			}
			return "", nil
		}
		if !os.SameFile(before, info) || info.Size() < before.Size() {
			return "", driver.ErrHistory
		}
		hdr, _, err := d.inspect(rel)
		if err != nil {
			return "", err
		}
		if hdr.ID != expected.ID || filepath.Clean(hdr.Cwd) != cwd {
			return "", driver.ErrHistory
		}
		return session.BlankSessionThinking(path)
	}})
	if err != nil {
		return nil, safeBindingError(err)
	}
	fail := func(cause error) (driver.Binding, error) {
		if err := c.Close(); err != nil {
			// Keep the controller slot if process cleanup failed.
			return newCleanupBinding(c, r.Epoch), safeBindingError(errors.Join(cause, err))
		}
		return nil, safeBindingError(cause)
	}
	q, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var events runEvents
	data, initial, err := initialState(q, c, &events)
	if err != nil {
		return fail(err)
	}
	var state struct{ SessionFile, SessionID, Cwd string }
	if json.Unmarshal(data, &state) != nil || state.SessionFile != path || state.SessionID == "" || r.Resume != nil && state.SessionID != expected.ID || state.Cwd != "" && (!filepath.IsAbs(state.Cwd) || filepath.Clean(state.Cwd) != cwd) {
		return fail(fmt.Errorf("Pi reported an unexpected session: %w", driver.ErrHistory))
	}
	if err = d.check(rel, false); err != nil {
		return fail(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fail(err)
	}
	if selected == nil || !os.SameFile(info, selected) {
		return fail(driver.ErrHistory)
	}
	// Pi may not have persisted a new header yet. The selected empty inode and
	// the native get_state response identify that writer; never invent an ID.
	if info.Size() > 0 {
		h, now, err := d.inspect(rel)
		if err != nil {
			return fail(err)
		}
		if !os.SameFile(now, info) || h.ID != state.SessionID || !filepath.IsAbs(h.Cwd) || filepath.Clean(h.Cwd) != cwd {
			return fail(driver.ErrHistory)
		}
	}
	key, err := d.key(rel, state.SessionID, info)
	if err != nil {
		return fail(err)
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	sizeAtOpen := info.Size()
	var headerSeen atomic.Bool
	guard := &identityGuard{client: c, path: path, id: key.ID, cwd: cwd, disk: func() error {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !os.SameFile(info, selected) || !info.Mode().IsRegular() || info.Size() < sizeAtOpen {
			return driver.ErrHistory
		}
		if err := d.check(rel, false); err != nil {
			return err
		}
		if info.Size() == 0 && before == nil && !headerSeen.Load() {
			return nil
		}
		h, now, err := d.inspect(rel)
		if err != nil {
			return err
		}
		if !os.SameFile(selected, now) || h.ID != key.ID || filepath.Clean(h.Cwd) != cwd {
			return driver.ErrHistory
		}
		headerSeen.Store(true)
		return nil
	}}
	b := newBinding(c, driver.Source{Key: key, Epoch: r.Epoch}, guard.check)
	live := &liveBinding{binding: b, d: d, cwd: cwd, guard: guard}
	b.prepare = live.prepareRoute
	b.beforePrefix, b.prefixMessage = live.checkPrefix, live.prefixID
	live.reserved = r.CreatePath != "" && sizeAtOpen == 0
	b.history = live.ReadLiveHistory
	if _, loaded := d.active.LoadOrStore(key, live); loaded {
		return fail(driver.ErrBusy)
	}
	go b.pump(initial, &events)
	return live, nil
}

// A subprocess may publish events before answering get_state. Drain that
// stream concurrently or a full pipe could prevent the identity reply itself.
// Before identity is authenticated nothing can leave this adapter. If that
// bounded staging area fills, fail the startup instead of dropping events.
type stagedEvent struct {
	event    driver.Event
	received time.Time
}

func initialState(ctx context.Context, c *rpc.Client, events *runEvents) (json.RawMessage, []stagedEvent, error) {
	q, cancel := context.WithCancel(ctx)
	type result struct {
		data json.RawMessage
		err  error
	}
	ready := make(chan result, 1)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		data, err := pirpc.State(q, c)
		ready <- result{data, err}
	}()
	defer func() { cancel(); <-joined }()
	var staged []stagedEvent
	var size int
	for {
		select {
		case <-q.Done():
			return nil, nil, q.Err()
		case r := <-ready:
			return r.data, staged, r.err
		case raw, ok := <-c.Events():
			if !ok {
				return nil, nil, errors.New("Pi exited during identity check")
			}
			e, ok, err := events.translateFrame(raw)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
			size += len(raw.Data) + len(e.Text)
			if len(staged) >= 256 || size > 1<<20 {
				return nil, nil, errors.New("Pi startup event buffer exhausted")
			}
			staged = append(staged, stagedEvent{e, time.Now()})
		}
	}
}
