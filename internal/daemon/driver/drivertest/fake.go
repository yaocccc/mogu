package drivertest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strconv"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

type Config struct {
	IdleProofError  error // simulate an idle-proof failure
	Kind, Namespace string
	IDs             []string // reserved creation IDs, in order
	Models          []driver.Model
	RouteModels     []driver.RouteModel // exact optional per-model input capabilities
	PageSize        int
	// Synthetic disclosure whitelist, opt-in per fixture.
	PublicHistory []string
	// Optional aggregate for one test's independent backend instances. It
	// observes even transient overlap when a switch opens B before closing A.
	Gauge *WriterGauge
}

// WriterGauge is an observation point, not a lock that enforces single-writer
// behavior. A broken caller opening two writers must remain detectable.
type WriterGauge struct {
	mu            sync.Mutex
	current, peak int
}

func (g *WriterGauge) observe(delta int) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.current += delta
	g.peak = max(g.peak, g.current)
}
func (g *WriterGauge) Counts() (current, peak int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.current, g.peak
}

type Counters struct {
	Created, Opened, NativeSends, AcceptedTurns, HistoryReads, DiscoveryPages int
	Writers, MaxWriters, Stops                                                int
}

// Gate signals entry, waits for Release (nil means immediate), then returns
// Err. Both channel operations also select on context cancellation and Close.
type Gate struct {
	Entered chan<- struct{}
	Release <-chan struct{}
	Err     error
}
type Script struct {
	BeforeWrite, AfterWrite, AfterAccept Gate
	Reject                               error // definitive negative native reply, after write and before acceptance
}
type nativeSession struct {
	cwd, leaf                 string
	provider, model, thinking string
	reads                     int
	records                   []driver.Record
	outcomes                  map[string]driver.TurnOutcome
	writer                    *binding
	idle                      *idleProof
}
type Fake struct {
	mu               sync.Mutex
	cfg              Config
	sessions         map[driver.NativeKey]*nativeSession
	scripts          map[string]Script
	nextID, nextTurn uint64
	counts           Counters
	dispatches       []driver.Input
}

var (
	_ driver.Driver             = (*Fake)(nil)
	_ driver.PublicHistory      = (*Fake)(nil)
	_ driver.SpanReader         = (*Fake)(nil)
	_ driver.TurnEvidenceReader = (*Fake)(nil)
	_ driver.IdleProver         = (*Fake)(nil)

	_ driver.Binding           = (*binding)(nil)
	_ driver.WriteBarrier      = (*binding)(nil)
	_ driver.IdleChecker       = (*binding)(nil)
	_ driver.LiveHistoryReader = (*binding)(nil)
	_ driver.LiveCatalog       = (*binding)(nil)
)

func New(c Config) *Fake {
	c.IDs = slices.Clone(c.IDs)
	c.PublicHistory = slices.Clone(c.PublicHistory)
	c.Models = slices.Clone(c.Models)
	c.RouteModels = cloneRows(c.RouteModels)
	if len(c.RouteModels) == 0 && len(c.Models) > 0 {
		for _, m := range c.Models {
			c.RouteModels = append(c.RouteModels, driver.RouteModel{Model: m})
		}
	}
	if c.Kind == "" {
		c.Kind = "fake"
	}
	if c.Namespace == "" {
		c.Namespace = "test"
	}
	if c.PageSize <= 0 {
		c.PageSize = 100
	}
	return &Fake{cfg: c, sessions: make(map[driver.NativeKey]*nativeSession), scripts: make(map[string]Script)}
}
func (f *Fake) key(id string) driver.NativeKey {
	return driver.NativeKey{Kind: f.cfg.Kind, Namespace: f.cfg.Namespace, ID: id}
}

// Seed replaces the native tree, even while its writer is open (external tail
// drift). Malformed trees are intentional fixtures and fail at read time.
func (f *Fake) Seed(id, cwd, leaf string, records []driver.Record) driver.NativeKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := f.key(id)
	s := f.sessions[key]
	if s == nil {
		s = &nativeSession{}
		f.sessions[key] = s
	}
	s.cwd, s.leaf, s.records = cwd, leaf, slices.Clone(records)
	return key
}
func (f *Fake) Plan(operationID string, s Script) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts[operationID] = s
}
func (f *Fake) Counts() Counters { f.mu.Lock(); defer f.mu.Unlock(); return f.counts }
func (f *Fake) Models(ctx context.Context, _ string) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return cloneRows(f.cfg.RouteModels), nil
}
func (f *Fake) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return driver.Page{}, err
	}
	f.counts.DiscoveryPages++
	// Last emitted native ID rather than an index into a changing map.
	ids := make([]string, 0, len(f.sessions))
	for k := range f.sessions {
		if k.ID > cursor {
			ids = append(ids, k.ID)
		}
	}
	sort.Strings(ids)
	p := driver.Page{}
	if len(ids) > f.cfg.PageSize {
		ids = ids[:f.cfg.PageSize]
		p.Next = ids[len(ids)-1]
	}
	for _, id := range ids {
		k := f.key(id)
		p.Entries = append(p.Entries, driver.Metadata{Key: k, CWD: f.sessions[k].cwd})
	}
	return p, nil
}
func (f *Fake) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var key driver.NativeKey
	var s *nativeSession
	if r.Resume != nil {
		key = *r.Resume
		s = f.sessions[key]
		if s == nil {
			return nil, driver.ErrNotFound
		}
		if s.cwd != r.CWD {
			return nil, errors.New("native cwd mismatch")
		}
		if s.writer != nil || s.idle != nil {
			return nil, driver.ErrBusy
		}
	} else {
		if len(f.cfg.IDs) > 0 {
			key = f.key(f.cfg.IDs[0])
			f.cfg.IDs = f.cfg.IDs[1:]
			if key.ID == "" || f.sessions[key] != nil {
				return nil, errors.New("invalid reserved creation ID")
			}
		} else {
			for {
				f.nextID++
				key = f.key(strconv.FormatUint(f.nextID, 10))
				if f.sessions[key] == nil {
					break
				}
			}
		}
		s = &nativeSession{cwd: r.CWD}
		f.sessions[key] = s
		f.counts.Created++
	}
	b := &binding{f: f, s: s, source: driver.Source{Key: key, Epoch: r.Epoch}, events: make(chan driver.Event, 64), done: make(chan struct{}), active: make(map[string]bool), approvals: make(map[string]bool)}
	s.writer = b
	f.cfg.Gauge.observe(1)
	f.counts.Opened++
	f.counts.Writers++
	f.counts.MaxWriters = max(f.counts.MaxWriters, f.counts.Writers)
	b.emit(driver.Event{Kind: driver.IdentityReady})
	return b, nil
}

type binding struct {
	f         *Fake
	s         *nativeSession
	source    driver.Source
	events    chan driver.Event
	done      chan struct{}
	seq       uint64
	active    map[string]bool
	approvals map[string]bool
	sending   int
	uncertain bool
}

func (b *binding) Source() driver.Source       { return b.source }
func (b *binding) Events() <-chan driver.Event { return b.events }
func (b *binding) Close() error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if b.s.writer != b {
		return nil
	}
	b.s.writer = nil
	b.f.cfg.Gauge.observe(-1)
	b.f.counts.Writers--
	close(b.done)
	close(b.events)
	return nil
}

// emit requires f.mu. The scripted event stream is bounded and never silently
// drops events: Emit reports overflow, Send reserves capacity before acceptance.
func (b *binding) emit(e driver.Event) error {
	if len(b.events) == cap(b.events) {
		return errors.New("fake event stream full")
	}
	b.seq++
	e.Source, e.Seq = b.source, b.seq
	b.events <- e
	return nil
}

// Emit lets a test drive deltas, approvals, terminal and other asynchronous
// events independently of the Send reply. Buffered events retain their source
// even after Close and reopening the same native key with another epoch.
func (f *Fake) Emit(b driver.Binding, e driver.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := b.(*binding)
	if !ok || n.f != f || n.s.writer != n {
		return driver.ErrClosed
	}
	if err := n.emit(e); err != nil {
		return err
	}
	switch e.Kind {
	case driver.TurnStarted:
		n.active[e.TurnID] = true
	case driver.TurnEnded:
		delete(n.active, e.TurnID)
	case driver.ApprovalRequested:
		n.approvals[e.ItemID] = true
	case driver.ApprovalEnded:
		delete(n.approvals, e.ItemID)
	case driver.BindingError, driver.BindingExited:
		n.uncertain = true
	}
	return nil
}
func (b *binding) Stop(ctx context.Context) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.s.writer != b {
		return driver.ErrClosed
	}
	if cap(b.events)-len(b.events) < len(b.active) {
		return errors.New("fake event stream full")
	}
	b.f.counts.Stops++
	for _, turn := range slices.Sorted(maps.Keys(b.active)) {
		b.emit(driver.Event{Kind: driver.TurnEnded, TurnID: turn, Outcome: driver.TurnInterrupted})
		delete(b.active, turn)
	}
	return nil
}
func (b *binding) wait(ctx context.Context, g Gate) error {
	if g.Entered != nil {
		select {
		case g.Entered <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		case <-b.done:
			return driver.ErrClosed
		}
	}
	if g.Release != nil {
		select {
		case <-g.Release:
		case <-ctx.Done():
			return ctx.Err()
		case <-b.done:
			return driver.ErrClosed
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-b.done:
		return driver.ErrClosed
	default:
		return g.Err
	}
}
func unknown(err error) (driver.Receipt, error) {
	return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, err)
}
func (b *binding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, in, nil)
}

func (b *binding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	signal := func() {
		if written != nil {
			close(written)
			written = nil
		}
	}
	defer signal() // no native write on preflight failure
	f := b.f
	f.mu.Lock()
	plan := f.scripts[in.OperationID]
	b.sending++
	defer func() { f.mu.Lock(); b.sending--; f.mu.Unlock() }()
	f.mu.Unlock()
	noWrite := driver.Receipt{State: driver.NotWritten}
	if err := b.wait(ctx, plan.BeforeWrite); err != nil {
		return noWrite, err
	}
	f.mu.Lock()
	if b.s.writer != b {
		f.mu.Unlock()
		return noWrite, driver.ErrClosed
	}
	if err := b.validateRoute(in); err != nil {
		f.mu.Unlock()
		return noWrite, err
	}
	var target string
	if in.Intent == "steer" {
		if len(b.active) != 1 || b.active[""] {
			f.mu.Unlock()
			return noWrite, driver.ErrBusy
		}
		for target = range b.active {
		}
	}
	f.dispatches = append(f.dispatches, cloneInput(in))
	f.counts.NativeSends++
	signal()
	f.mu.Unlock()
	if err := b.wait(ctx, plan.AfterWrite); err != nil {
		f.mu.Lock()
		b.uncertain = true
		f.mu.Unlock()
		return unknown(err)
	}
	if plan.Reject != nil {
		return driver.Receipt{State: driver.Rejected}, plan.Reject
	}
	f.mu.Lock()
	if b.s.writer != b {
		f.mu.Unlock()
		return unknown(driver.ErrClosed)
	}
	if cap(b.events) == len(b.events) {
		f.mu.Unlock()
		return driver.Receipt{State: driver.Rejected}, errors.New("fake event stream full")
	}
	var turn, id string
	for {
		f.nextTurn++
		turn = "turn-" + strconv.FormatUint(f.nextTurn, 10)
		id = "user-" + turn
		if !slices.ContainsFunc(b.s.records, func(r driver.Record) bool { return r.ID == id }) {
			break
		}
	}
	b.s.records = append(b.s.records, driver.Record{ID: id, Parent: b.s.leaf, Role: "user", Text: in.Text})
	b.s.leaf = id
	if target != "" {
		turn = target
	} else {
		b.active[turn] = true
		f.counts.AcceptedTurns++
		b.emit(driver.Event{Kind: driver.TurnStarted, TurnID: turn, ItemID: id})
	}
	f.mu.Unlock()
	if err := b.wait(ctx, plan.AfterAccept); err != nil {
		return unknown(err)
	}
	return driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: turn, MessageID: id}, nil
}
