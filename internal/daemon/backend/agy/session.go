package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const Kind = "agy"

// AdapterConfig configures an isolated Agy ACP adapter prototype.
// Note: No production backend.Factory is registered until Gates A-C pass.
type AdapterConfig struct {
	Bin  string
	Home string
	Args []string
	Env  []string
}

// Adapter enforces Mogu's ownership, security, and fail-closed cold-gate
// invariants around `agy acp` subprocesses.
type Adapter struct {
	bin       string
	home      string
	namespace string
	args      []string
	env       []string

	mu     sync.Mutex
	active map[driver.NativeKey]*SessionWriter
	fenced map[driver.NativeKey]bool
}

func NewAdapter(cfg AdapterConfig) (*Adapter, error) {
	if cfg.Bin == "" || (!filepath.IsAbs(cfg.Bin) && filepath.Base(cfg.Bin) != cfg.Bin) {
		return nil, errors.New("invalid agy executable")
	}
	if cfg.Home == "" || !filepath.IsAbs(cfg.Home) || strings.ContainsRune(cfg.Home, 0) {
		return nil, errors.New("absolute agy home directory required")
	}
	checkedArgs, err := StartupArgs(cfg.Args)
	if err != nil {
		return nil, err
	}
	cleanHome := filepath.Clean(cfg.Home)
	ns := cleanHome
	if resolved, err := filepath.EvalSymlinks(cleanHome); err == nil && filepath.IsAbs(resolved) {
		ns = filepath.Clean(resolved)
	}
	if info, err := os.Lstat(cleanHome); err == nil && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return nil, errors.New("agy home path is not a directory")
	}
	return &Adapter{
		bin:       cfg.Bin,
		home:      cleanHome,
		namespace: filepath.Join(ns, ".gemini", "antigravity-cli"),
		args:      checkedArgs,
		env:       cfg.Env,
		active:    make(map[driver.NativeKey]*SessionWriter),
		fenced:    make(map[driver.NativeKey]bool),
	}, nil
}

func (a *Adapter) DiscoveryNamespace() string { return a.namespace }

func (a *Adapter) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		EOF:                 driver.RetainOnEOF,
		FenceCleanupFailure: true,
	}
}

// ReadHistory fails closed (Gate A): cold history reads must never start or
// resume a writer, substitute session/load replay, or fabricate empty history.
func (a *Adapter) ReadHistory(context.Context, driver.NativeKey, driver.Span) (driver.History, error) {
	return driver.History{}, driver.ErrUnavailable
}

// Models fails closed (Gate B): `agy` 1.6.2 provides no verified pre-session
// machine-readable model catalog (`session/options` returns -32601), and hidden
// temporary sessions or hardcoded offline catalogs are prohibited.
func (a *Adapter) Models(context.Context, string) ([]driver.Model, error) {
	return nil, driver.ErrUnavailable
}

// RouteModels fails closed (Gate B) for the same reason as Models.
func (a *Adapter) RouteModels(context.Context, string) ([]driver.RouteModel, error) {
	return nil, driver.ErrUnavailable
}

// Discover fails closed rather than publishing a misleading empty Page while
// side-effect-free cold discovery remains unverified.
func (a *Adapter) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, driver.ErrUnavailable
}

// PromptOutcome captures the structured request-level terminal outcome of one
// ACP `session/prompt` invocation (evaluated for Gate C).
type PromptOutcome struct {
	State      driver.Delivery
	StopReason string
	Outcome    driver.TurnOutcome
	Reason     string
}

// SessionWriter owns one `agy acp` subprocess and one native ACP session ID.
type SessionWriter struct {
	adapter *Adapter
	client  *Client
	src     driver.Source
	cwd     string
	cfg     *ConfigController
	proj    *Projector

	events   chan driver.Event
	done     chan struct{}
	pumpDone chan struct{}

	closeMu    sync.Mutex
	mu         sync.Mutex
	sending    bool
	closed     bool
	turnCancel context.CancelFunc

	procMu     sync.Mutex
	procCond   *sync.Cond
	processed  uint64
	pumpExited bool
}

// Open launches one dedicated `agy acp` subprocess and either creates a fresh
// native session or resumes an exact existing identity.
//
// Security invariant (Gate M): Open never calls req.IssueMCP and always passes
// `mcpServers: []` so Mogu bearer tokens can never persist into native SQLite
// databases, WAL files, or forked conversations.
func (a *Adapter) Open(ctx context.Context, req driver.OpenRequest) (*SessionWriter, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(driver.ErrCreateNotWritten, err)
	}
	if req.CWD == "" || !filepath.IsAbs(req.CWD) || strings.ContainsRune(req.CWD, 0) {
		return nil, errors.Join(driver.ErrCreateNotWritten, errors.New("absolute working directory required"))
	}
	if req.Resume != nil {
		if req.Resume.Kind != Kind || req.Resume.Namespace != a.namespace || req.Resume.ID == "" {
			return nil, driver.ErrHistory
		}
		a.mu.Lock()
		busy := a.active[*req.Resume] != nil || a.fenced[*req.Resume]
		a.mu.Unlock()
		if busy {
			return nil, driver.ErrBusy
		}
	}

	c, err := Start(ctx, Config{
		Bin:  a.bin,
		Dir:  req.CWD,
		Home: a.home,
		Args: a.args,
		Env:  a.env,
	})
	if err != nil {
		if c != nil {
			_ = c.Close()
		}
		if req.Resume == nil {
			return nil, errors.Join(driver.ErrCreateNotWritten, driver.ErrUnavailable)
		}
		return nil, driver.ErrUnavailable
	}

	var sessionID string
	var rawOpts json.RawMessage
	if req.Resume == nil {
		var res struct {
			SessionID     string          `json:"sessionId"`
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		written, callErr := c.Call(ctx, "session/new", map[string]any{
			"cwd":        req.CWD,
			"mcpServers": []any{}, // Gate M: strictly empty, never call req.IssueMCP.
		}, &res)
		if callErr != nil {
			_ = c.Close()
			if !written {
				return nil, errors.Join(driver.ErrCreateNotWritten, driver.ErrUnavailable)
			}
			var rerr *RemoteError
			if errors.As(callErr, &rerr) && (rerr.AuthRequired || rerr.InvalidParams) {
				return nil, errors.Join(driver.ErrCreateNotWritten, driver.ErrUnavailable)
			}
			// session/new was written and reply was lost: preserve uncertainty!
			return nil, errors.Join(driver.ErrDeliveryUnknown, driver.ErrUnavailable)
		}
		if res.SessionID == "" {
			_ = c.Close()
			return nil, errors.Join(driver.ErrDeliveryUnknown, ErrProtocol)
		}
		sessionID = res.SessionID
		rawOpts = res.ConfigOptions
	} else {
		if !c.Capabilities().SessionResume {
			_ = c.Close()
			return nil, driver.ErrUnavailable
		}
		var res struct {
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		_, callErr := c.Call(ctx, "session/resume", map[string]any{
			"sessionId":  req.Resume.ID,
			"cwd":        req.CWD,
			"mcpServers": []any{}, // Gate M: strictly empty.
		}, &res)
		if callErr != nil {
			_ = c.Close()
			var rerr *RemoteError
			if errors.As(callErr, &rerr) && rerr.SessionNotFound {
				// Per E3/design: -32002 on load/resume may indicate missing or
				// cross-surface conversation; only report ErrNotFound for -32002.
				return nil, driver.ErrNotFound
			}
			return nil, driver.ErrUnavailable
		}
		sessionID = req.Resume.ID
		rawOpts = res.ConfigOptions
	}

	snap, err := ParseConfigOptions(rawOpts)
	if err != nil {
		_ = c.Close()
		return nil, driver.ErrUnavailable
	}
	key := driver.NativeKey{Kind: Kind, Namespace: a.namespace, ID: sessionID}

	a.mu.Lock()
	if a.active[key] != nil || a.fenced[key] {
		a.mu.Unlock()
		_ = c.Close()
		return nil, driver.ErrBusy
	}
	cfgCtrl := NewConfigController(snap)
	src := driver.Source{Key: key, Epoch: req.Epoch}
	w := &SessionWriter{
		adapter:  a,
		client:   c,
		src:      src,
		cwd:      req.CWD,
		cfg:      cfgCtrl,
		proj:     NewProjector(src, cfgCtrl),
		events:   make(chan driver.Event, 64),
		done:     make(chan struct{}),
		pumpDone: make(chan struct{}),
	}
	w.procCond = sync.NewCond(&w.procMu)
	a.active[key] = w
	a.mu.Unlock()

	go w.pumpEvents()

	// Apply requested initial model/thinking on fresh creation before publishing
	// the writer. If this fails AFTER session/new succeeded, never report
	// ErrCreateNotWritten because the native session already exists on disk.
	if req.Resume == nil && (req.InitialModel.ID != "" || req.InitialThinking != "" || (snap.HasMode && snap.CurrentMode != SafeDefaultMode)) {
		_, err := w.cfg.ApplySelection(ctx, w.client, sessionID, Selection{
			Provider: req.InitialModel.Provider,
			Model:    req.InitialModel.ID,
			Thinking: req.InitialThinking,
		}, w.drainThrough, nil)
		if err != nil {
			if closeErr := w.Close(); closeErr != nil {
				return nil, errors.Join(driver.ErrSettingsUnconfirmed, closeErr)
			}
			return nil, driver.ErrSettingsUnconfirmed
		}
	}

	return w, nil
}

func (w *SessionWriter) Source() driver.Source       { return w.src }
func (w *SessionWriter) Events() <-chan driver.Event { return w.events }

func (w *SessionWriter) LiveModels(_ context.Context, _ *driver.ModelList) ([]driver.RouteModel, error) {
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return nil, driver.ErrClosed
	}
	return w.cfg.RouteModels()
}

func (w *SessionWriter) emit(ev driver.Event) bool {
	select {
	case w.events <- ev:
		return true
	case <-w.done:
		return false
	}
}

func (w *SessionWriter) markProcessed() {
	w.procMu.Lock()
	w.processed++
	w.procCond.Broadcast()
	w.procMu.Unlock()
}

func (w *SessionWriter) drainThrough(ctx context.Context, target uint64) error {
	stop := context.AfterFunc(ctx, func() {
		w.procMu.Lock()
		w.procCond.Broadcast()
		w.procMu.Unlock()
	})
	defer stop()

	w.procMu.Lock()
	defer w.procMu.Unlock()
	for w.processed < target && !w.pumpExited && ctx.Err() == nil {
		w.procCond.Wait()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.processed < target && w.pumpExited {
		return driver.ErrClosed
	}
	return nil
}

func (w *SessionWriter) pumpEvents() {
	defer func() {
		w.procMu.Lock()
		w.pumpExited = true
		w.procCond.Broadcast()
		w.procMu.Unlock()
		close(w.pumpDone)
		close(w.events)
	}()
	if !w.emit(w.proj.NextEvent(driver.Event{Kind: driver.IdentityReady})) {
		return
	}
	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-w.client.Events():
			if !ok {
				if cErr := w.client.Err(); cErr != nil && !errors.Is(cErr, ErrClosed) {
					w.emit(w.proj.NextEvent(driver.Event{
						Kind: driver.BindingError,
						Text: "agy acp protocol error",
					}))
				}
				w.emit(w.proj.NextEvent(driver.Event{Kind: driver.BindingExited}))
				return
			}
			if ev.Request != nil {
				handled, _ := RejectUnsupported(context.Background(), ev)
				if handled {
					w.markProcessed()
					continue
				}
				if ev.Method == "session/request_permission" {
					// Without a native turn ID (Gate C), cancel permissions
					// safely at source rather than auto-approving or hanging.
					dlgEv, _ := w.proj.HandlePermission(context.Background(), ev.Request, ev.Params, "")
					w.markProcessed()
					if dlgEv != nil && !w.emit(*dlgEv) {
						return
					}
					continue
				}
				w.markProcessed()
				continue
			}
			if ev.Method == "session/update" {
				out, err := w.proj.HandleUpdate(ev.Params)
				w.markProcessed()
				if err != nil {
					w.client.stop(ErrProtocol)
					continue
				}
				for _, item := range out {
					if !w.emit(item) {
						return
					}
				}
				continue
			}
			w.markProcessed()
		}
	}
}

// SubmitPrompt validates settings, releases the write barrier immediately after
// writing `session/prompt` (or on pre-write rejection), and awaits the ACP
// request-level terminal stopReason without ever resending on ambiguity.
func (w *SessionWriter) SubmitPrompt(ctx context.Context, in driver.Input, written chan<- struct{}) (PromptOutcome, error) {
	releaseBarrier := func() {
		if written != nil {
			close(written)
			written = nil
		}
	}
	defer releaseBarrier()

	notWritten := PromptOutcome{State: driver.NotWritten}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return notWritten, driver.ErrClosed
	}
	if w.sending {
		w.mu.Unlock()
		return notWritten, driver.ErrBusy
	}
	if err := ctx.Err(); err != nil {
		w.mu.Unlock()
		return notWritten, err
	}
	runCtx, runCancel := context.WithCancel(ctx)
	w.sending = true
	w.turnCancel = runCancel
	w.mu.Unlock()

	defer func() {
		runCancel()
		w.mu.Lock()
		w.sending = false
		w.turnCancel = nil
		w.mu.Unlock()
	}()

	trimmed := strings.TrimSpace(in.Text)
	if in.OperationID == "" || trimmed == "" {
		return notWritten, errors.New("prompt requires operation ID and non-empty text")
	}
	if in.Intent != "" && in.Intent != "next" {
		return notWritten, driver.ErrUnavailable
	}
	if in.Speed != "" || len(in.Images) > 0 {
		return notWritten, driver.ErrUnavailable
	}
	// Slash-command-shaped text is intercepted while Commands capability is disabled
	// so ordinary chat/handoff text cannot invoke CLI control mutations.
	if strings.HasPrefix(trimmed, "/") {
		return notWritten, driver.ErrUnavailable
	}

	if _, err := w.cfg.ApplySelection(runCtx, w.client, w.src.Key.ID, Selection{
		Provider: in.Provider,
		Model:    in.Model,
		Thinking: in.Thinking,
	}, w.drainThrough, in.ConfirmSettings); err != nil {
		return notWritten, err
	}

	if err := runCtx.Err(); err != nil {
		return notWritten, err
	}
	w.proj.ResetTurnDisplay()

	var res struct {
		StopReason string `json:"stopReason"`
	}
	promptBarrier := written
	written = nil
	didWrite, err := w.client.CallStreamWritten(runCtx, "session/prompt", map[string]any{
		"sessionId": w.src.Key.ID,
		"prompt": []map[string]string{
			{"type": "text", "text": in.Text},
		},
	}, &res, promptBarrier)

	if err != nil {
		if !didWrite {
			return notWritten, err
		}
		var rerr *RemoteError
		if errors.As(err, &rerr) && (rerr.InvalidParams || rerr.SessionNotFound || rerr.AuthRequired) {
			return PromptOutcome{State: driver.Rejected, Reason: "rejected"}, err
		}
		return PromptOutcome{State: driver.Unknown, Reason: "delivery_unknown"}, errors.Join(driver.ErrDeliveryUnknown, err)
	}
	outcome, reason := ClassifyStopReason(res.StopReason)
	if outcome == driver.NoTurnEvidence {
		return PromptOutcome{
			State:      driver.Accepted,
			StopReason: res.StopReason,
			Outcome:    driver.NoTurnEvidence,
			Reason:     reason,
		}, driver.ErrDeliveryUnknown
	}
	return PromptOutcome{
		State:      driver.Accepted,
		StopReason: res.StopReason,
		Outcome:    outcome,
		Reason:     reason,
	}, nil
}

// Stop cancels pending permission requests with the `cancelled` outcome and
// sends `session/cancel` for this session without releasing writer ownership.
func (w *SessionWriter) Stop(ctx context.Context) error {
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return driver.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, ev := range w.proj.CancelAllPermissions(ctx) {
		w.emit(ev)
	}
	_, err := w.client.CancelSession(ctx, w.src.Key.ID)
	if err != nil {
		if errors.Is(err, ErrClosed) {
			return driver.ErrClosed
		}
		return driver.ErrUnavailable
	}
	return nil
}

// ConfirmIdle fails closed (false) because `agy` 1.6.2 provides no independent
// `session/status` RPC and CLI list status reported `idle` during active turns (E2).
func (w *SessionWriter) ConfirmIdle(context.Context) (bool, error) {
	return false, nil
}

// BackgroundIdle fails closed (false) because background tasks/subagents cannot
// be independently ruled out via ACP v1 in `agy` 1.6.2.
func (w *SessionWriter) BackgroundIdle(context.Context) (bool, error) {
	return false, nil
}

// Close is idempotent. It cancels pending requests, attempts a bounded
// `session/close` when advertised, reaps the subprocess group, drains events,
// and retains a native-key fence if process-group cleanup fails.
func (w *SessionWriter) Close() error {
	w.closeMu.Lock()
	defer w.closeMu.Unlock()

	w.mu.Lock()
	firstClose := !w.closed
	w.closed = true
	cancelTurn := w.turnCancel
	w.mu.Unlock()

	if firstClose {
		if cancelTurn != nil {
			cancelTurn()
		}
		_ = w.proj.CancelAllPermissions(context.Background())
		if w.client.Capabilities().SessionClose && w.client.Err() == nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = w.client.Call(closeCtx, "session/close", map[string]string{"sessionId": w.src.Key.ID}, nil)
			cancel()
		}
		close(w.done)
	}

	cleanupErr := w.client.Close()
	<-w.pumpDone

	w.adapter.mu.Lock()
	if cleanupErr != nil {
		w.adapter.fenced[w.src.Key] = true
	} else if w.adapter.active[w.src.Key] == w {
		delete(w.adapter.active, w.src.Key)
	}
	w.adapter.mu.Unlock()

	return cleanupErr
}
