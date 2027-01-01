// Package pi adapts Pi's native JSONL storage and RPC process to driver.
// All executable paths, arguments and the agent namespace come from daemon
// configuration. No client message or history record selects an executable.
package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

type Config struct {
	Bin, AgentDir string
	Args          []string
	FileAliases   bool // this store exposes native files to clients

	UsageCacheDir  string            // private quota cache directory; empty disables persistence
	UsageTransport http.RoundTripper // nil uses each provider's restricted transport
}
type Driver struct {
	active  sync.Map // exact native key -> authenticated binding
	suspect sync.Map // draft identity drift or unconfirmed writer exit
	cfg     Config
	root    string
	titles  driver.TitleCache
}

func New(cfg Config) (*Driver, error) {
	agent, err := rpc.SessionAgentDir(cfg.AgentDir)
	if err != nil {
		return nil, err
	}
	cfg.AgentDir = agent
	cfg.Args = slices.Clone(cfg.Args)
	return &Driver{cfg: cfg, root: filepath.Join(agent, "sessions")}, nil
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

func (d *Driver) Models(ctx context.Context, cwd string) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("absolute preview directory required")
	}
	cfg := ReadPreviewConfig(d.cfg.AgentDir, cwd)
	_, models := cfg.routePreview()
	var out []driver.RouteModel
	for _, m := range models {
		// The local catalog may omit input or the entire default model. Allow
		// an image attempt in that case; dispatch still requires live Pi proof.
		input := cfg.catalog[[2]string{m.Provider, m.ID}].Input
		out = append(out, driver.RouteModel{Model: driver.Model{Provider: m.Provider, ID: m.ID, Name: m.Name}, Thinking: m.Levels, Images: input == nil || slices.Contains(input, "image")})
	}
	return out, ctx.Err()
}

func (d *Driver) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	notWritten := func(err error) error {
		if r.Resume == nil && err != nil {
			return errors.Join(driver.ErrCreateNotWritten, err)
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return nil, notWritten(err)
	}
	if !filepath.IsAbs(r.CWD) {
		return nil, notWritten(errors.New("absolute execution directory required"))
	}
	cwd := filepath.Clean(r.CWD)
	st, err := os.Stat(cwd)
	if err != nil {
		return nil, notWritten(err)
	}
	if !st.IsDir() {
		return nil, notWritten(errors.New("execution directory is not a directory"))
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
			return nil, notWritten(driver.ErrHistory)
		}
		if _, e := os.Lstat(filepath.Join(d.root, rel)); !errors.Is(e, os.ErrNotExist) {
			return nil, notWritten(driver.ErrHistory)
		}
	} else {
		rel, err = d.ReserveCreatePath(cwd)
		if err != nil {
			return nil, notWritten(err)
		}
	}
	path := filepath.Join(d.root, rel)
	if err = d.check(rel, r.Resume == nil); err != nil {
		return nil, notWritten(err)
	}
	var selected os.FileInfo
	resumeThinking := func(path string) (string, error) {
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
	}
	var c *rpc.Client
	args, tools := writerArgs(d.cfg.Args, r.DisabledTools, r.MCPTools)
	cfg := rpc.Config{Bin: d.cfg.Bin, Cwd: cwd, AgentDir: d.cfg.AgentDir, SessionFile: path, Args: args}
	var inbox questionnaire.Inbox
	opened := false
	if r.IssueMCP != nil && len(tools) > 0 {
		defer func() {
			if !opened && cfg.OnExit != nil {
				cfg.OnExit()
			}
		}()
		inbox, err = installMCP(&cfg, r, tools)
		if err != nil {
			return nil, notWritten(driver.ErrUnavailable)
		}
	}
	recordLease := r.CreatePath != "" && r.RecordLease != nil
	if recordLease {
		var leaseErr error
		c, selected, err = rpcStartFresh(ctx, cfg, shared.SingleLink, func(created os.FileInfo) error {
			tag := InodeTag(created)
			if tag == "" {
				return driver.ErrHistory
			}
			leaseErr = r.RecordLease(tag)
			return leaseErr
		})
		if leaseErr != nil {
			return nil, notWritten(leaseErr) // local rejection, not a subprocess error
		}
	} else {
		cfg.ResumeThinking = resumeThinking
		c, err = rpc.Start(cfg)
	}
	if c == nil {
		return nil, notWritten(safeBindingError(err))
	}
	fail := func(cause error) (driver.Binding, error) {
		if err := c.Close(); err != nil {
			// Keep the controller slot if process cleanup failed.
			return newCleanupBinding(c, r.Epoch), safeBindingError(errors.Join(cause, err))
		}
		return nil, safeBindingError(cause)
	}
	if err != nil {
		// Missing supervisor readiness is not proof that Pi never ran.
		return fail(err)
	}
	q, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var events runEvents
	events.live.working.NewExtensions = r.NewToolUsage
	data, initial, err := startupRead(q, c, &events, nil, nil, func(ctx context.Context) (json.RawMessage, error) {
		return rpcState(ctx, c)
	})
	if err != nil {
		return fail(err)
	}
	expectedID := ""
	if r.Resume != nil {
		expectedID = expected.ID
	}
	sessionID, ok := decodeStateIdentity(data, path, expectedID, cwd)
	if !ok {
		return fail(fmt.Errorf("Pi reported an unexpected session: %w", driver.ErrHistory))
	}
	if err = d.check(rel, false); err != nil {
		return fail(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fail(err)
	}
	if selected == nil || !os.SameFile(info, selected) || info.Size() < selected.Size() {
		return fail(driver.ErrHistory)
	}
	// Pi may not have persisted a new header yet. The selected empty inode and
	// the native get_state response identify that writer; never invent an ID.
	if info.Size() > 0 {
		h, now, err := d.inspect(rel)
		partial := recordLease && errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !partial {
			return fail(err)
		}
		if !os.SameFile(now, info) || now.Size() < info.Size() || !partial && (h.ID != sessionID || !filepath.IsAbs(h.Cwd) || filepath.Clean(h.Cwd) != cwd) {
			return fail(driver.ErrHistory)
		}
		info = now
	}
	key, err := d.key(rel, sessionID, info)
	if err != nil {
		return fail(err)
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	// Concurrent identity probes must never lower the verified length of
	// this append-only history, including after the writer's first turn.
	var diskMu sync.Mutex
	guard := &identityGuard{client: c, path: path, id: key.ID, cwd: cwd}
	guard.selected.Store(info)
	guard.disk = func() error {
		diskMu.Lock()
		defer diskMu.Unlock()
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !os.SameFile(info, selected) || !info.Mode().IsRegular() || info.Size() < guard.selected.Load().(os.FileInfo).Size() {
			return driver.ErrHistory
		}
		if err := d.check(rel, false); err != nil {
			return err
		}
		if info.Size() == 0 && before == nil {
			return nil
		}
		h, now, err := d.inspect(rel)
		if err != nil {
			if recordLease && errors.Is(err, io.ErrUnexpectedEOF) && os.SameFile(selected, now) && now.Size() >= info.Size() {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		if !os.SameFile(selected, now) || now.Size() < info.Size() || h.ID != key.ID || filepath.Clean(h.Cwd) != cwd {
			return driver.ErrHistory
		}
		guard.selected.Store(now)
		return nil
	}
	b := newBinding(c, driver.Source{Key: key, Epoch: r.Epoch}, guard.check)
	b.d, b.cwd, b.guard, b.draft = d, cwd, guard, recordLease
	b.dialogs.isolateConflicts = d.cfg.FileAliases
	b.initial, events.initialName = initialDisplay(data)
	if b.initial != nil && b.initial.Model != nil {
		events.window = b.initial.Model.ContextWindow
		var raw json.RawMessage
		raw, initial, err = startupRead(q, c, &events, initial, nil, func(ctx context.Context) (json.RawMessage, error) {
			// Statistics are optional; failure to read them is not a failed binding.
			ctx, cancel := context.WithTimeout(ctx, statsTimeout)
			defer cancel()
			data, _ := rpcStats(ctx, c)
			return data, nil
		})
		if err != nil {
			return fail(err)
		}
		b.initial.Stats = fullStats(raw, events.window)
	}
	if r.Resume == nil && (r.InitialModel.Provider != "" || r.InitialModel.ID != "") {
		initial, err = b.applyInitialSettings(q, &events, initial, r.InitialModel, r.InitialThinking)
		if err != nil {
			cleanup, failure := fail(err)
			if cleanup == nil && recordLease && !errors.Is(err, driver.ErrHistory) && r.CheckDiscard != nil && r.CheckDiscard() == nil {
				_ = d.DiscardEmptyDraft(ctx, key, cwd)
			}
			return cleanup, failure
		}
	}
	if b.initial != nil && b.initial.Model != nil {
		events.window = b.initial.Model.ContextWindow
		b.refreshStats = true
	}
	b.reserved = r.CreatePath != "" && info.Size() == 0
	b.history = b.ReadLiveHistory
	if _, loaded := d.active.LoadOrStore(key, b); loaded {
		return fail(driver.ErrBusy)
	}
	b.questions, b.releaseMCP = inbox, cfg.OnExit
	if r.IssueMCP != nil {
		for _, tool := range r.MCPTools {
			if slices.Contains(tools, tool) {
				b.delegateTools = append(b.delegateTools, mcpPrefix+tool)
			}
		}
	}
	opened = true
	go b.pump(initial, &events)
	return b, nil
}

// A subprocess may publish events before any startup reply. Drain that
// stream concurrently or a full pipe could prevent the identity reply itself.
// Before identity is authenticated nothing can leave this adapter. If that
// bounded staging area fills, fail the startup instead of dropping events.
type stagedEvent struct {
	event    driver.Event
	received time.Time
}

func startupRead(ctx context.Context, c *rpc.Client, events *runEvents, staged []stagedEvent, overtaken *bool, read func(context.Context) (json.RawMessage, error)) (json.RawMessage, []stagedEvent, error) {
	data, err := startupRPC(ctx, c, events.received, read, func(raw rpc.Event) error {
		// As in the direct actor, non-UI records can invalidate a read
		// even when the controller has no display event for them.
		before := events.activity
		e, ok, err := events.translateFrame(raw)
		if overtaken != nil && events.activity != before {
			*overtaken = true
		}
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if len(staged) >= 256 {
			return errors.New("Pi startup event buffer exhausted")
		}
		staged = append(staged, stagedEvent{e, time.Now()})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return data, staged, nil
}

func startupRPC(ctx context.Context, c *rpc.Client, received uint64, read func(context.Context) (json.RawMessage, error), consume func(rpc.Event) error) (json.RawMessage, error) {
	q, cancel := context.WithCancel(ctx)
	type result struct {
		data json.RawMessage
		err  error
	}
	ready := make(chan result, 1)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		data, err := read(q)
		ready <- result{data, err}
	}()
	defer func() { cancel(); <-joined }()
	// Responses bypass the event queue. Stage the finite prefix already
	// received by the time this read returns before starting the next one.
	var reply result
	var through uint64
	for ready != nil || received < through {
		select {
		case <-q.Done():
			return nil, q.Err()
		case reply = <-ready:
			through = c.EnqueuedEvents()
			ready = nil
		case raw, ok := <-c.Events():
			if !ok {
				return nil, errors.New("Pi exited during startup")
			}
			received++
			if err := consume(raw); err != nil {
				return nil, err
			}
		}
	}
	return reply.data, reply.err
}
