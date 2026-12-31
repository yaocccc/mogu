package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

type binding struct {
	d                            *Driver
	c                            *rpc.Client
	src                          driver.Source
	cwd, sessionID, defaultModel string
	events                       chan driver.Event
	outbox                       []driver.Event // pump-owned, after the channel's single slot
	outHead                      int
	deltaTail                    bool
	done, pumpDone               chan struct{}
	mu                           sync.Mutex
	closeMu                      sync.Mutex
	closed, sending, unknown     bool
	threadError                  bool // unresolved systemError, independent of any provisional completion
	startConflict                bool // multiple native starts before the same reply
	compact                      *compactTurn
	unconfirmedCompact           string // pump only: control already answered without terminal proof
	active, ended, model, effort string
	candidate                    string             // observed start or steer target, retained through the ACK
	startSeen                    bool               // only turn/started, never inferred from a steer
	early                        map[string]turnEnd // unclaimed terminals for the pending start only
	pendingEnd                   *turnEnd           // correlated by SendWritten, settled only by the pump
	settled                      map[string]string  // completed or pre-existing turns cannot identify a new start
	replayOverflow               bool               // excess prior IDs fence writes, not terminal delivery or release
	excluded                     startExclusions    // overflow IDs needed only until this send finishes
	operation, endedBeforeSend   string             // scope a targeted stop before the native ACK
	wake                         chan struct{}
	userTurn                     string
	userCursors                  []string // native user slots for userTurn, guarded by mu
	processed                    uint64
	commands                     map[[3]string]bool // (thread, turn, item) outlives turn completion; guarded by mu
	commandsOverflow             bool               // fail-closed latch when active commands exceed maxTrackedCommands
	seq                          uint64
	mcp                          writerMCP
	files                        map[string]*fileScope // immutable occurrence, guarded by mu
	ackWait                      time.Duration
	ackCtx                       context.Context // non-nil only while waiting for a receipt
	ackBase                      time.Time
	items                        map[string]streamItem // confined to notification pump
	retired                      map[string]bool       // completed cursors without their preview payloads
	usage                        runUsage              // confined to notification pump
	streamBytes                  int
	dialogs                      map[string]*pendingDialog
	dialogQueue                  []driver.Event // pump-published dialog transitions, guarded by mu
	pumpWake                     chan struct{}
	name                         string
}

func (d *Driver) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if r.Epoch == 0 || !filepath.IsAbs(r.CWD) || filepath.Clean(r.CWD) != r.CWD || r.CreatePath != "" {
		return nil, native.ErrOwnership
	}
	b := &binding{d: d, src: driver.Source{Epoch: r.Epoch}, cwd: r.CWD, events: make(chan driver.Event, 1), done: make(chan struct{}), wake: make(chan struct{}), items: map[string]streamItem{}, files: map[string]*fileScope{}, ackWait: 30 * time.Second, dialogs: map[string]*pendingDialog{}, pumpWake: make(chan struct{}, 1)}
	failed := func(e error) (driver.Binding, error) {
		close(b.events) // Only a successful Open starts the pump that normally closes it.
		if cleanup := b.Close(); cleanup != nil {
			return b, errors.Join(e, cleanup)
		}
		return nil, e
	}
	var e error
	if r.Resume != nil {
		if e = d.scope.Check(*r.Resume); e != nil {
			return nil, e
		}
	}
	b.c, e = d.start(ctx, r.CWD)
	if e != nil {
		if r.Resume == nil {
			// Initialization has no thread side effects, even if its reply was lost.
			e = errors.Join(driver.ErrCreateNotWritten, e)
		}
		return failed(e)
	}
	p := map[string]any{"cwd": r.CWD}
	config := make(map[string]any)
	requestUserInputDisabled := false
	for _, name := range r.DisabledTools {
		if override, ok := toolOverrides[name]; ok {
			config[override.key] = override.value
			if name == "request_user_input" {
				requestUserInputDisabled = true
			}
		}
	}
	if !requestUserInputDisabled {
		config["features.default_mode_request_user_input"] = true
	}
	method := "thread/start"
	var expectedSession string
	if r.Resume != nil {
		ok, e := listed(ctx, b.c, r.Resume.ID, r.CWD, false)
		if e != nil {
			return failed(e)
		}
		if !ok {
			return failed(driver.ErrNotFound)
		}
		method = "thread/resume"
		p["threadId"] = r.Resume.ID
		_, h, e := readThread(ctx, b.c, r.Resume.ID, r.CWD, false)
		if e != nil {
			return failed(e)
		}
		if !h.available() {
			return failed(driver.ErrBusy)
		}
		expectedSession = h.SessionID
		if e = d.scope.Check(*r.Resume); e != nil {
			return failed(e)
		}
	}
	if r.IssueMCP != nil {
		if err := b.installMCP(r, config); err != nil {
			if r.Resume == nil {
				err = errors.Join(driver.ErrCreateNotWritten, err)
			}
			return failed(err)
		}
	}
	if len(config) > 0 {
		p["config"] = config
	}
	var result struct {
		Thread struct {
			thread
			Turns []struct{ ID string }
		}
		Cwd, Model string
	}
	w, e := callUnique(ctx, b.c, method, p, &result)
	if e != nil {
		if w || errors.Is(e, rpc.ErrUnknown) {
			e = errors.Join(driver.ErrDeliveryUnknown, e)
		} else if r.Resume == nil {
			e = errors.Join(driver.ErrCreateNotWritten, e)
		}
		return failed(e)
	}
	h := result.Thread.thread
	k, e := d.scope.Key(h.ID)
	if e != nil || h.check(h.ID, r.CWD) != nil || result.Cwd != r.CWD || r.Resume != nil && (k != *r.Resume || h.SessionID != expectedSession) {
		return failed(native.ErrOwnership)
	}
	b.src.Key = k
	if !h.available() {
		return failed(driver.ErrBusy)
	}
	// Resume requests include the native turns. Seed the replay guard from
	// this same authenticated reply, without a second history read.
	if r.Resume != nil {
		if result.Thread.Turns == nil || len(result.Thread.Turns) > maxTurnIDs {
			return failed(driver.ErrHistory)
		}
		b.settled = make(map[string]string, len(result.Thread.Turns))
		for _, turn := range result.Thread.Turns {
			if !valid(turn.ID) || b.settled[turn.ID] != "" {
				return failed(driver.ErrHistory)
			}
			b.settled[turn.ID] = "prior"
		}
	}
	b.sessionID, b.defaultModel = h.SessionID, result.Model
	b.name = driver.DisplayTitle(h.Name, "").Name
	b.events <- driver.Event{Source: b.src, Kind: driver.IdentityReady, Seq: 1, Text: b.name}
	b.seq = 1
	b.pumpDone = make(chan struct{})
	go b.pump()
	return b, nil
}

// UserCursors snapshots one turn's user item IDs in native order. These are
// presentation anchors only, not evidence of submission or delivery.
func (b *binding) UserCursors(turn string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if turn != b.userTurn {
		return nil
	}
	return slices.Clone(b.userCursors)
}

func (b *binding) Source() driver.Source       { return b.src }
func (b *binding) Events() <-chan driver.Event { return b.events }
func (b *binding) signal()                     { close(b.wake); b.wake = make(chan struct{}) }
func (b *binding) Close() error {
	b.closeMu.Lock()
	defer b.closeMu.Unlock()
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		close(b.done)
		b.signal()
	}
	b.mu.Unlock()
	if b.mcp.revoke != nil {
		b.mcp.revoke()
	}
	var err error
	if b.c != nil {
		err = b.c.Close()
	}
	if b.pumpDone != nil {
		<-b.pumpDone
	}
	return err
}
func (b *binding) LiveModels(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	return models(ctx, b.c)
}
func (b *binding) owned(ctx context.Context) (hdr thread, err error) {
	defer func() {
		if errors.Is(err, native.ErrOwnership) {
			b.mu.Lock()
			b.unknown = true
			b.signal()
			b.mu.Unlock()
		}
	}()
	if e := b.d.scope.Check(b.src.Key); e != nil {
		return thread{}, e
	}
	_, h, e := readThread(ctx, b.c, b.src.Key.ID, b.cwd, false)
	if e != nil {
		return h, e
	}
	if h.SessionID != b.sessionID {
		return h, native.ErrOwnership
	}
	return h, nil
}
func (b *binding) drain(ctx context.Context) error {
	return b.drainThrough(ctx, b.c.Received())
}
func (b *binding) drainThrough(ctx context.Context, target uint64) error {
	for {
		b.mu.Lock()
		done := b.processed >= target
		stopped := b.closed || b.unknown
		w := b.wake
		b.mu.Unlock()
		if done {
			return nil
		}
		// Natural process exit can precede delivery of queued notifications.
		// The binding pump signals when it has finished or rejected them.
		if stopped {
			return driver.ErrClosed
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w:
		}
	}
}
func (b *binding) localIdle() bool {
	return !b.closed && !b.unknown && !b.sending && b.active == "" && b.pendingEnd == nil && len(b.dialogs) == 0 && b.c.Drained(b.processed)
}

// Under mu, reserve one replay slot by admitting only a single new turn.
// Capacity is not evidence about the native thread's idle state.
func (b *binding) canStartTurn() bool {
	return !b.replayOverflow && len(b.settled) < maxTurnIDs && b.localIdle()
}

func (b *binding) ConfirmIdle(ctx context.Context) (bool, error) {
	h, e := b.owned(ctx)
	if e != nil {
		return false, e
	}
	if e := b.drain(ctx); e != nil {
		return false, e
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return h.Status.Type == "idle" && b.localIdle(), nil
}

// BackgroundIdle runs only before releasing the dedicated app server, never
// as part of settling a turn. A loaded subagent need not share the parent's
// cwd or history source; read only its identity and native runtime status.
func (b *binding) BackgroundIdle(ctx context.Context) (bool, error) {
	// The listing and status reads are not atomic. Reject a sample crossed
	// by native notifications, even those not projected to the owner.
	b.mu.Lock()
	before := b.processed
	b.mu.Unlock()
	seenOwner := false
	err := verifiedPages[string](ctx, b.c, "thread/loaded/list", map[string]any{"limit": 100}, func(id string) error {
		if !valid(id) {
			return rpc.ErrProtocol
		}
		if id == b.src.Key.ID {
			seenOwner = true
			return nil
		}
		var r struct{ Thread thread }
		if _, err := callUnique(ctx, b.c, "thread/read", map[string]any{"threadId": id, "includeTurns": false}, &r); err != nil {
			if errors.Is(err, driver.ErrHistory) {
				return rpc.ErrProtocol
			}
			return err
		}
		if r.Thread.ID != id {
			return rpc.ErrProtocol
		}
		if r.Thread.Status.Type != "idle" {
			return driver.ErrBusy
		}
		return nil
	})
	if err != nil || !seenOwner {
		return false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.processed == before && b.localIdle() && !b.commandsOverflow && len(b.commands) == 0, nil
}

func (b *binding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	if e := b.d.scope.Check(b.src.Key); e != nil {
		return driver.History{}, e
	}
	s, e := b.d.load(ctx, b.c, b.src.Key, b.cwd)
	if e != nil {
		return driver.History{}, e
	}
	if s.header.SessionID != b.sessionID {
		return driver.History{}, native.ErrOwnership
	}
	p, e := s.projection.Project(driver.Span{After: after})
	p.History.CWD = s.header.Cwd
	return p.History, e
}
func (b *binding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, in, nil)
}
func (b *binding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	pre := func(e error) (driver.Receipt, error) {
		if written != nil {
			close(written)
		}
		return driver.Receipt{State: driver.NotWritten}, e
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return pre(driver.ErrClosed)
	}
	// A direct Driver caller may ask for the native default. Never repair a
	// partially specified route or substitute a missing catalog model.
	if in.Intent == "" && in.Model == "" && in.Thinking == "" && in.Provider == "" {
		in.Intent, in.Provider, in.Model = "next", provider, b.defaultModel
	}
	if in.Intent != "next" && in.Intent != "steer" || in.Provider != provider {
		return pre(driver.ErrUnavailable)
	}
	ms, e := b.LiveModels(ctx, nil)
	if e != nil {
		return pre(e)
	}
	i := slices.IndexFunc(ms, func(m driver.RouteModel) bool { return m.ID == in.Model })
	if i < 0 || in.Thinking != "" && !slices.Contains(ms[i].Thinking, in.Thinking) || len(in.Images) > 0 && !ms[i].Images {
		return pre(driver.ErrUnavailable)
	}
	tier := ms[i].SpeedTiers[in.Speed]
	if in.Speed != "" && (in.Intent != "next" || tier == "") {
		return pre(driver.ErrUnavailable)
	}
	parts := []map[string]any{{"type": "text", "text": in.Text}}
	for _, im := range in.Images {
		if !native.ValidImage(im.MIMEType, im.Data) {
			return pre(driver.ErrUnavailable)
		}
		parts = append(parts, map[string]any{"type": "image", "url": "data:" + im.MIMEType + ";base64," + im.Data})
	}
	h, e := b.owned(ctx)
	if e != nil {
		return pre(e)
	}
	if e := b.drain(ctx); e != nil {
		return pre(e)
	}
	p := map[string]any{"threadId": b.src.Key.ID, "input": parts}
	method := "turn/start"
	b.mu.Lock()
	active := b.active
	canStart := h.Status.Type == "idle" && b.canStartTurn()
	canSteer := !b.replayOverflow && h.Status.Type == "active" && active != "" && b.pendingEnd == nil && b.effort == in.Thinking && len(b.dialogs) == 0
	if b.closed || b.unknown || b.sending || in.Intent == "next" && !canStart || in.Intent == "steer" && !canSteer {
		b.mu.Unlock()
		return pre(driver.ErrBusy)
	}
	if in.Intent == "steer" {
		method = "turn/steer"
		p["expectedTurnId"] = active
	} else {
		b.startSeen = false
		p["model"] = in.Model
		if tier != "" {
			p["serviceTierForTurn"] = tier
		}
		if in.Thinking != "" {
			p["effort"] = in.Thinking
		}
		b.model, b.effort = in.Model, in.Thinking
	}
	b.operation, b.endedBeforeSend = in.OperationID, b.ended
	b.sending, b.candidate, b.threadError, b.startConflict = true, active, false, false
	ackCtx, stopAck := context.WithCancel(ctx)
	b.ackCtx = ackCtx
	b.ackBase = time.Now().Add(b.ackWait)
	b.mu.Unlock()
	var res struct {
		ThreadID, TurnID string
		Turn             turnHeader
	}
	var raw json.RawMessage
	go b.watchACK(ackCtx, stopAck)
	w, before, e := b.c.CallTurnWritten(ackCtx, method, p, &raw, written)
	if e == nil {
		e = native.DecodeUnique(ctx, raw, &res)
	}
	r := driver.Receipt{State: driver.Unknown}
	if e != nil {
		var re *rpc.RemoteError
		switch {
		case errors.As(e, &re) && (re.Code == -32602 || re.Code == -32601 ||
			method == "turn/steer" && re.NoActiveTurnToSteer):
			r.State = driver.Rejected
		case !w && !errors.Is(e, rpc.ErrUnknown):
			r.State = driver.NotWritten
		default:
			e = errors.Join(driver.ErrDeliveryUnknown, e)
		}
	} else {
		if method == "turn/start" {
			r.TurnID = res.Turn.ID
			if !valid(r.TurnID) || res.TurnID != "" && res.TurnID != r.TurnID ||
				res.Turn.Status != "inProgress" && !terminalStatus(res.Turn.Status) {
				e = driver.ErrDeliveryUnknown
			}
		} else {
			r.TurnID = res.TurnID
			if r.TurnID != active || res.Turn.ID != "" && res.Turn.ID != active {
				e = driver.ErrDeliveryUnknown
			}
		}
		if res.ThreadID != "" && res.ThreadID != b.src.Key.ID || res.Turn.ThreadID != "" && res.Turn.ThreadID != b.src.Key.ID {
			e = driver.ErrDeliveryUnknown
		}
		if e == nil {
			r.State, r.Disposition = driver.Accepted, driver.Started
		}
	}
	if method == "turn/start" && (r.State == driver.Accepted || r.State == driver.Rejected) {
		if err := b.drainThrough(ackCtx, before); err != nil {
			r.State, e = driver.Unknown, errors.Join(driver.ErrDeliveryUnknown, err, e)
		}
	}
	b.mu.Lock()
	end, notified := b.early[r.TurnID]
	if method == "turn/start" && !b.matchesStart(r, res.Turn, notified) {
		r.State, e = driver.Unknown, errors.Join(driver.ErrDeliveryUnknown, e)
	}
	if r.State == driver.Unknown {
		r = driver.Receipt{State: driver.Unknown}
		b.unknown = true
	} else if r.State == driver.Accepted && b.ended != r.TurnID {
		b.active = r.TurnID
		if method == "turn/start" {
			switch {
			case notified:
				// Even an observed start can have been delayed past the
				// only completion. Check the native turn before retiring
				// the key or discarding that evidence.
				end.beforeStart = res.Turn.Status == "inProgress"
				b.pendingEnd = &end
			case terminalStatus(res.Turn.Status):
				end = res.Turn.end()
				end.needProof = true
				b.pendingEnd = &end
			case b.threadError:
				b.pendingEnd = &turnEnd{turn: r.TurnID, needProof: true}
			}
		}
	}
	if b.pendingEnd != nil {
		b.wakePumpLocked()
	}
	b.sending = false
	b.excluded = startExclusions{}
	b.retireEarlyLocked()
	b.ackCtx = nil
	stopAck()
	b.signal()
	b.mu.Unlock()
	return r, e
}

// Called under mu after draining the start reply's notification fence.
func (b *binding) matchesStart(r driver.Receipt, ack turnHeader, notified bool) bool {
	if b.startConflict {
		return false
	}
	switch r.State {
	case driver.Rejected:
		return b.candidate == "" && len(b.early) == 0
	case driver.Accepted:
		if notified && terminalStatus(ack.Status) && (b.early[r.TurnID].status != ack.Status || ack.end().conflict) {
			return false
		}
		if b.candidate != "" {
			ended := b.settled[r.TurnID]
			return b.candidate == r.TurnID && (ended == "" || !terminalStatus(ack.Status) || ended == ack.Status && !ack.end().conflict)
		}
		// An unrelated terminal cannot identify the active turn. A terminal
		// reply can still be reconciled independently against native history.
		return b.settled[r.TurnID] == "" && (len(b.early) == 0 || notified || terminalStatus(ack.Status))
	}
	return true
}

func (b *binding) Stop(ctx context.Context) error { return b.StopOperation(ctx, "", "") }
func (b *binding) StopOperation(ctx context.Context, operation, turn string) error {
	for {
		b.mu.Lock()
		id, wait, sending, closed := b.active, b.wake, b.sending, b.closed
		stale := operation != "" && turn == "" && (b.operation != operation || b.ended != b.endedBeforeSend)
		b.mu.Unlock()
		if stale {
			return driver.ErrBusy
		}
		if closed {
			return driver.ErrClosed
		}
		if turn != "" && id != turn {
			return driver.ErrBusy
		}
		if id != "" {
			if e := b.d.scope.Check(b.src.Key); e != nil {
				return e
			}
			b.mu.Lock()
			if b.active == id {
				b.mcp.stop(id)
			}
			b.mu.Unlock()
			_, e := b.c.Call(ctx, "turn/interrupt", map[string]any{"threadId": b.src.Key.ID, "turnId": id}, &struct{}{})
			if errors.Is(e, rpc.ErrUnknown) {
				return errors.Join(driver.ErrDeliveryUnknown, e)
			}
			var rejected *rpc.RemoteError
			if operation != "" && errors.As(e, &rejected) && rejected.Code == -32602 {
				return driver.ErrBusy
			}
			return e
		}
		if !sending {
			return driver.ErrBusy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
}
func ioctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}
