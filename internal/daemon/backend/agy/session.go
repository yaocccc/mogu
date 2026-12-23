package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	Kind = "agy"

	maxBootstrapEvents = 256
	maxBootstrapBytes  = 4 << 20
)

type storageSessionKey struct {
	storageDir string
	sessionID  string
}

type slotState struct {
	reserved bool
	writer   *SessionWriter
	fenced   bool
}

var (
	storageMu    sync.Mutex
	storageSlots = make(map[storageSessionKey]*slotState)
)

// canonicalPath resolves symlinks along the deepest existing prefix of p so
// aliases (symlinked HOME, .gemini, or antigravity-cli directories) always map
// to the same physical in-process storage scope even before leaf creation.
func canonicalPath(p string) string {
	clean := filepath.Clean(p)
	cur := clean
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && filepath.IsAbs(resolved) {
			slices.Reverse(tail)
			parts := append([]string{filepath.Clean(resolved)}, tail...)
			return filepath.Join(parts...)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func canonicalStorageDir(home string) string {
	return canonicalPath(filepath.Join(filepath.Clean(home), ".gemini", "antigravity-cli"))
}

func validSessionID(id string) bool {
	if id == "" || len(id) > 256 || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if r == '/' || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func tryReserveSession(home, sessionID string) (storageSessionKey, bool) {
	k := storageSessionKey{
		storageDir: canonicalStorageDir(home),
		sessionID:  sessionID,
	}
	storageMu.Lock()
	defer storageMu.Unlock()
	if st := storageSlots[k]; st != nil && (st.reserved || st.writer != nil || st.fenced) {
		return storageSessionKey{}, false
	}
	storageSlots[k] = &slotState{reserved: true}
	return k, true
}

func activateSession(k storageSessionKey, w *SessionWriter) {
	storageMu.Lock()
	if st := storageSlots[k]; st != nil {
		st.reserved = false
		st.writer = w
	}
	storageMu.Unlock()
}

func releaseOrFenceSession(k storageSessionKey, w *SessionWriter, fence bool) {
	if k.storageDir == "" || k.sessionID == "" {
		return
	}
	storageMu.Lock()
	defer storageMu.Unlock()
	st := storageSlots[k]
	if st == nil {
		if fence {
			storageSlots[k] = &slotState{fenced: true}
		}
		return
	}
	if fence {
		st.reserved = false
		st.writer = nil
		st.fenced = true
		return
	}
	if !st.fenced && ((w == nil && st.reserved) || (w != nil && st.writer == w)) {
		delete(storageSlots, k)
	}
}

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
	if info, err := os.Lstat(cleanHome); err == nil && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return nil, errors.New("agy home path is not a directory")
	}
	return &Adapter{
		bin:       cfg.Bin,
		home:      cleanHome,
		namespace: canonicalStorageDir(cleanHome),
		args:      checkedArgs,
		env:       cfg.Env,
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
	slotKey storageSessionKey
	src     driver.Source
	cwd     string
	cfg     *ConfigController
	proj    *Projector

	activatedCh chan struct{}
	events      chan driver.Event
	done        chan struct{}
	pumpDone    chan struct{}

	closeMu        sync.Mutex
	mu             sync.Mutex
	sending        bool
	uncertainFence bool
	activeOp       string
	promptWritten  bool
	closed         bool
	preWriteCancel context.CancelFunc
	wireCancel     context.CancelFunc

	procMu     sync.Mutex
	procCond   *sync.Cond
	processed  uint64
	pumpExited bool
}

func newBootstrapWriter(a *Adapter, c *Client, cwd string) *SessionWriter {
	w := &SessionWriter{
		adapter:     a,
		client:      c,
		cwd:         cwd,
		activatedCh: make(chan struct{}),
		events:      make(chan driver.Event, 64),
		done:        make(chan struct{}),
		pumpDone:    make(chan struct{}),
	}
	w.procCond = sync.NewCond(&w.procMu)
	return w
}

func (w *SessionWriter) abortBootstrap() error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.done)
	}
	w.mu.Unlock()
	cleanupErr := w.client.Close()
	<-w.pumpDone
	return cleanupErr
}

func (w *SessionWriter) activateBootstrap(src driver.Source, slotKey storageSessionKey, cfg *ConfigController, proj *Projector) {
	w.src = src
	w.slotKey = slotKey
	w.cfg = cfg
	w.proj = proj
	close(w.activatedCh)
}

// Open launches one dedicated `agy acp` subprocess and either creates a fresh
// native session or resumes an exact existing identity.
//
// Security invariant (Gate M): Open never calls req.IssueMCP and always passes
// `mcpServers: []` so Mogu bearer tokens can never persist into native SQLite
// databases, WAL files, or forked conversations.
func (a *Adapter) Open(ctx context.Context, req driver.OpenRequest) (*SessionWriter, error) {
	preErr := func(err error) error {
		if req.Resume == nil {
			return errors.Join(driver.ErrCreateNotWritten, err)
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return nil, preErr(err)
	}
	if req.CWD == "" || !filepath.IsAbs(req.CWD) || strings.ContainsRune(req.CWD, 0) {
		return nil, preErr(errors.New("absolute working directory required"))
	}
	cleanCWD := filepath.Clean(req.CWD)
	if info, err := os.Stat(cleanCWD); err != nil || !info.IsDir() {
		if err != nil {
			return nil, preErr(err)
		}
		return nil, preErr(errors.New("working directory is not a directory"))
	}
	if req.CreatePath != "" {
		return nil, preErr(driver.ErrHistory)
	}

	var slotKey storageSessionKey
	if req.Resume != nil {
		if req.Resume.Kind != Kind || req.Resume.Discriminator != "" || req.Resume.Namespace != a.namespace || !validSessionID(req.Resume.ID) {
			return nil, driver.ErrHistory
		}
		var ok bool
		slotKey, ok = tryReserveSession(a.home, req.Resume.ID)
		if !ok {
			return nil, driver.ErrBusy
		}
	}

	c, err := Start(ctx, Config{
		Bin:  a.bin,
		Dir:  cleanCWD,
		Home: a.home,
		Args: a.args,
		Env:  a.env,
	})
	if err != nil {
		var cleanupErr error
		if c != nil {
			cleanupErr = c.Close()
		}
		if req.Resume != nil {
			releaseOrFenceSession(slotKey, nil, cleanupErr != nil)
			return nil, errors.Join(driver.ErrUnavailable, err, cleanupErr)
		}
		if cleanupErr != nil {
			return nil, errors.Join(driver.ErrDeliveryUnknown, driver.ErrUnavailable, err, cleanupErr)
		}
		return nil, errors.Join(driver.ErrCreateNotWritten, driver.ErrUnavailable, err)
	}

	// Single sole event consumer runs throughout session setup and normal operation.
	w := newBootstrapWriter(a, c, cleanCWD)
	go w.pumpEvents()

	var key driver.NativeKey
	var rawOpts json.RawMessage
	var openMeta CallMeta

	if req.Resume == nil {
		var res struct {
			SessionID     string          `json:"sessionId"`
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		status, meta, callErr := c.CallStatusFence(ctx, "session/new", map[string]any{
			"cwd":        cleanCWD,
			"mcpServers": []any{}, // Gate M: strictly empty, never call req.IssueMCP.
		}, &res)
		if callErr != nil {
			cleanupErr := w.abortBootstrap()
			if status == WriteNone && !errors.Is(callErr, ErrUnknown) && cleanupErr == nil {
				return nil, errors.Join(driver.ErrCreateNotWritten, driver.ErrUnavailable, callErr)
			}
			if status == WritePartial || errors.Is(callErr, ErrUnknown) || cleanupErr != nil {
				return nil, errors.Join(driver.ErrDeliveryUnknown, driver.ErrUnavailable, callErr, cleanupErr)
			}
			// Definitive native rejection after session/new was written: do not
			// report ErrCreateNotWritten because creation was attempted.
			return nil, errors.Join(driver.ErrUnavailable, callErr)
		}
		if !validSessionID(res.SessionID) {
			_ = w.abortBootstrap()
			return nil, errors.Join(driver.ErrDeliveryUnknown, ErrProtocol)
		}
		var ok bool
		slotKey, ok = tryReserveSession(a.home, res.SessionID)
		if !ok {
			_ = w.abortBootstrap()
			return nil, driver.ErrBusy
		}
		key = driver.NativeKey{Kind: Kind, Namespace: a.namespace, ID: res.SessionID}
		rawOpts = res.ConfigOptions
		openMeta = meta
	} else {
		if !c.Capabilities().SessionResume {
			cleanupErr := w.abortBootstrap()
			releaseOrFenceSession(slotKey, nil, cleanupErr != nil)
			return nil, driver.ErrUnavailable
		}
		var res struct {
			SessionID     string          `json:"sessionId"`
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		status, meta, callErr := c.CallStatusFence(ctx, "session/resume", map[string]any{
			"sessionId":  req.Resume.ID,
			"cwd":        cleanCWD,
			"mcpServers": []any{}, // Gate M: strictly empty.
		}, &res)
		if callErr != nil {
			cleanupErr := w.abortBootstrap()
			releaseOrFenceSession(slotKey, nil, cleanupErr != nil)
			if status == WritePartial || errors.Is(callErr, ErrUnknown) {
				return nil, errors.Join(driver.ErrDeliveryUnknown, driver.ErrUnavailable, callErr)
			}
			// Per E3, neither -32002 nor -32603 independently proves missing local
			// storage (cross-surface sessions also fail); do not upgrade to ErrNotFound.
			return nil, errors.Join(driver.ErrUnavailable, callErr)
		}
		if res.SessionID == "" || res.SessionID != req.Resume.ID {
			cleanupErr := w.abortBootstrap()
			releaseOrFenceSession(slotKey, nil, cleanupErr != nil)
			return nil, errors.Join(driver.ErrHistory, ErrProtocol)
		}
		key = *req.Resume
		rawOpts = res.ConfigOptions
		openMeta = meta
	}

	snap, err := ParseConfigOptions(rawOpts)
	if err != nil {
		cleanupErr := w.abortBootstrap()
		releaseOrFenceSession(slotKey, nil, cleanupErr != nil)
		return nil, errors.Join(driver.ErrUnavailable, err, cleanupErr)
	}

	cfgCtrl := NewConfigControllerAt(snap, openMeta.FrameSeq)
	src := driver.Source{Key: key, Epoch: req.Epoch}
	proj := NewProjector(src, cfgCtrl)
	activateSession(slotKey, w)
	w.activateBootstrap(src, slotKey, cfgCtrl, proj)

	// Apply requested initial model/thinking on fresh creation before publishing
	// the writer. If this fails AFTER session/new succeeded, never report
	// ErrCreateNotWritten because the native session already exists on disk.
	if req.Resume == nil && (req.InitialModel.ID != "" || req.InitialThinking != "" || (snap.HasMode && snap.CurrentMode != SafeDefaultMode)) {
		if _, err := w.cfg.ApplySelection(ctx, w.client, key.ID, Selection{
			Provider: req.InitialModel.Provider,
			Model:    req.InitialModel.ID,
			Thinking: req.InitialThinking,
		}, w.drainThrough, nil); err != nil {
			closeErr := w.Close()
			return nil, errors.Join(driver.ErrSettingsUnconfirmed, closeErr)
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

func (w *SessionWriter) processedCount() uint64 {
	w.procMu.Lock()
	defer w.procMu.Unlock()
	return w.processed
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

func (w *SessionWriter) processReverseRequest(ev Event, activated bool) bool {
	handled, _ := RejectUnsupported(context.Background(), ev)
	if handled {
		w.markProcessed()
		return true
	}
	if ev.Method == "session/request_permission" {
		if !activated || w.proj == nil {
			_ = ev.Request.CancelPermission(context.Background())
			w.markProcessed()
			return true
		}
		// Without a native turn ID (Gate C), cancel permissions safely at source
		// rather than auto-approving or hanging.
		dlgEv, _ := w.proj.HandlePermission(context.Background(), ev.Request, ev.Params, "")
		w.markProcessed()
		if dlgEv != nil && !w.emit(*dlgEv) {
			return false
		}
		return true
	}
	_ = ev.Request.Reject(context.Background(), -32601)
	w.markProcessed()
	return true
}

func (w *SessionWriter) processLiveNotification(ev Event) bool {
	if ev.Method == "session/update" {
		out, err := w.proj.HandleUpdateAt(ev.Params, ev.Seq)
		w.markProcessed()
		if err != nil {
			w.client.stop(ErrProtocol)
			return true
		}
		for _, item := range out {
			if !w.emit(item) {
				return false
			}
		}
		return true
	}
	w.markProcessed()
	return true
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

	var early []Event
	earlyBytes := 0
	activated := false
	activateCh := w.activatedCh

	completeActivation := func() bool {
		activateCh = nil
		activated = true
		if !w.emit(w.proj.NextEvent(driver.Event{Kind: driver.IdentityReady})) {
			return false
		}
		for _, prev := range early {
			if !w.processLiveNotification(prev) {
				return false
			}
		}
		early = nil
		earlyBytes = 0
		return true
	}

	for {
		if !activated {
			select {
			case <-w.done:
				return
			case <-activateCh:
				if !completeActivation() {
					return
				}
			default:
			}
		}
		select {
		case <-w.done:
			return
		case <-activateCh:
			if !completeActivation() {
				return
			}
		case ev, ok := <-w.client.Events():
			if !ok {
				if !activated {
					select {
					case <-activateCh:
						if !completeActivation() {
							return
						}
					default:
						return
					}
				}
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
				if !w.processReverseRequest(ev, activated) {
					return
				}
				continue
			}
			if !activated {
				earlyBytes += len(ev.Params)
				if len(early) >= maxBootstrapEvents || earlyBytes > maxBootstrapBytes {
					w.client.stop(ErrLimit)
					return
				}
				early = append(early, ev)
				continue
			}
			if !w.processLiveNotification(ev) {
				return
			}
		}
	}
}

// SubmitPrompt validates settings, re-verifies the confirmed configuration
// version at the serialized write boundary, releases the write barrier
// immediately after writing `session/prompt` (or on pre-write failure), and
// retains an uncertainty fence whenever a possibly-written prompt lacks a
// verified terminal outcome.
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
	if w.sending || w.uncertainFence {
		w.mu.Unlock()
		return notWritten, driver.ErrBusy
	}
	if err := ctx.Err(); err != nil {
		w.mu.Unlock()
		return notWritten, err
	}
	trimmed := strings.TrimSpace(in.Text)
	if in.OperationID == "" || trimmed == "" {
		w.mu.Unlock()
		return notWritten, errors.New("prompt requires operation ID and non-empty text")
	}
	if in.Intent != "" && in.Intent != "next" {
		w.mu.Unlock()
		return notWritten, driver.ErrUnavailable
	}
	if in.Speed != "" || len(in.Images) > 0 {
		w.mu.Unlock()
		return notWritten, driver.ErrUnavailable
	}
	if strings.HasPrefix(trimmed, "/") {
		w.mu.Unlock()
		return notWritten, driver.ErrUnavailable
	}

	preCtx, preCancel := context.WithCancel(ctx)
	wireCtx, wireCancel := context.WithCancel(ctx)
	w.sending = true
	w.activeOp = in.OperationID
	w.promptWritten = false
	w.preWriteCancel = preCancel
	w.wireCancel = wireCancel
	w.mu.Unlock()

	keepFence := false
	defer func() {
		preCancel()
		wireCancel()
		w.mu.Lock()
		w.sending = false
		w.preWriteCancel = nil
		w.wireCancel = nil
		if keepFence {
			w.uncertainFence = true
		} else {
			w.activeOp = ""
			w.promptWritten = false
		}
		w.mu.Unlock()
	}()

	ticket, err := w.cfg.ApplySelection(preCtx, w.client, w.src.Key.ID, Selection{
		Provider: in.Provider,
		Model:    in.Model,
		Thinking: in.Thinking,
	}, w.drainThrough, in.ConfirmSettings)
	if err != nil {
		return notWritten, err
	}
	if err := preCtx.Err(); err != nil {
		w.cfg.RevokeConfirmed()
		return notWritten, err
	}

	var res struct {
		StopReason string `json:"stopReason"`
	}
	params := map[string]any{
		"sessionId": w.src.Key.ID,
		"prompt": []map[string]string{
			{"type": "text", "text": in.Text},
		},
	}

	var status WriteStatus
	var callErr error
	for spins := 0; ; spins++ {
		if err := w.drainThrough(preCtx, w.client.Received()); err != nil {
			w.cfg.RevokeConfirmed()
			return notWritten, driver.ErrSettingsUnconfirmed
		}
		promptBarrier := written
		status, callErr = w.client.CallStreamStatusChecked(wireCtx, "session/prompt", params, &res, promptBarrier, func() error {
			if err := preCtx.Err(); err != nil {
				w.cfg.RevokeConfirmed()
				return err
			}
			if w.processedCount() < w.client.Received() && spins < 16 {
				return errNeedDrain
			}
			if err := w.cfg.VerifyConfirmed(ticket); err != nil {
				return err
			}
			w.mu.Lock()
			if w.closed {
				w.mu.Unlock()
				w.cfg.RevokeConfirmed()
				return driver.ErrClosed
			}
			w.promptWritten = true
			w.mu.Unlock()
			w.proj.ResetTurnDisplay()
			return nil
		})
		if errors.Is(callErr, errNeedDrain) && status == WriteNone {
			continue
		}
		written = nil
		break
	}

	if callErr != nil {
		if status == WriteNone && !errors.Is(callErr, ErrUnknown) {
			return notWritten, callErr
		}
		var rerr *RemoteError
		if status == WriteComplete && !errors.Is(callErr, ErrUnknown) && errors.As(callErr, &rerr) && (rerr.InvalidParams || rerr.SessionNotFound || rerr.AuthRequired) {
			return PromptOutcome{State: driver.Rejected, Reason: "rejected"}, callErr
		}
		keepFence = true
		return PromptOutcome{State: driver.Unknown, Reason: "delivery_unknown"}, errors.Join(driver.ErrDeliveryUnknown, callErr)
	}

	outcome, reason := ClassifyStopReason(res.StopReason)
	if outcome == driver.NoTurnEvidence {
		keepFence = true
		return PromptOutcome{
			State:      driver.Unknown,
			StopReason: res.StopReason,
			Outcome:    driver.NoTurnEvidence,
			Reason:     reason,
		}, errors.Join(driver.ErrDeliveryUnknown, ErrProtocol)
	}
	return PromptOutcome{
		State:      driver.Accepted,
		StopReason: res.StopReason,
		Outcome:    outcome,
		Reason:     reason,
	}, nil
}

// Stop cancels any currently in-flight prompt and pending permission requests
// on this session without releasing writer ownership.
func (w *SessionWriter) Stop(ctx context.Context) error {
	return w.StopOperation(ctx, "", "")
}

// StopOperation interrupts a specific operation without ever retargeting a
// subsequent operation or turn when a stale stop arrives late.
func (w *SessionWriter) StopOperation(ctx context.Context, operation, turn string) error {
	if turn != "" {
		return driver.ErrBusy
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return driver.ErrClosed
	}
	if operation != "" && w.activeOp != operation {
		w.mu.Unlock()
		return driver.ErrBusy
	}
	if !w.sending && !w.uncertainFence {
		w.mu.Unlock()
		return nil
	}
	if w.sending && !w.promptWritten {
		cancelPre := w.preWriteCancel
		w.mu.Unlock()
		if cancelPre != nil {
			cancelPre()
		}
		return nil
	}
	w.mu.Unlock()

	for _, ev := range w.proj.CancelAllPermissions(ctx) {
		w.emit(ev)
	}
	_, err := w.client.CancelSessionChecked(ctx, w.src.Key.ID, func() error {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.closed {
			return driver.ErrClosed
		}
		if operation != "" && w.activeOp != operation {
			return driver.ErrBusy
		}
		if !w.promptWritten {
			return driver.ErrBusy
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, driver.ErrBusy) {
			if operation == "" {
				return nil
			}
			return driver.ErrBusy
		}
		if errors.Is(err, ErrClosed) || errors.Is(err, driver.ErrClosed) {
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
// and retains a storage-scoped native-key fence if process-group cleanup fails.
func (w *SessionWriter) Close() error {
	w.closeMu.Lock()
	defer w.closeMu.Unlock()

	w.mu.Lock()
	firstClose := !w.closed
	w.closed = true
	cancelPre := w.preWriteCancel
	cancelWire := w.wireCancel
	w.mu.Unlock()

	if firstClose {
		if cancelPre != nil {
			cancelPre()
		}
		if cancelWire != nil {
			cancelWire()
		}
		if w.proj != nil {
			_ = w.proj.CancelAllPermissions(context.Background())
		}
		if w.src.Key.ID != "" && w.client.Capabilities().SessionClose && w.client.Err() == nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = w.client.Call(closeCtx, "session/close", map[string]string{"sessionId": w.src.Key.ID}, nil)
			cancel()
		}
		close(w.done)
	}

	cleanupErr := w.client.Close()
	<-w.pumpDone

	releaseOrFenceSession(w.slotKey, w, cleanupErr != nil)
	return cleanupErr
}
