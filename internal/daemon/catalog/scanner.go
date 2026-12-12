package catalog

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Observer is deliberately metadata-only. A scan cannot acquire a writer or
// request a history to decide whether a session is still present.
type Observer interface {
	Observe(context.Context, string, driver.Metadata) (Logical, bool, error)
}
type scanJournal interface {
	BeginScan(context.Context, string, string) (ScanToken, error)
	ObserveScan(context.Context, ScanToken, driver.Metadata) (Logical, bool, error)
	FinishScan(context.Context, ScanToken, bool) error
}

// Local adapters may walk a snapshot of directory entries once instead of
// re-enumerating directories for every page. The closure and its incremental
// header cache belong to ONE scanner worker. It must not retain the callback.
type metadataWalker = func(context.Context, func(driver.Metadata, int64, *driver.NativeKey) error) error
type incrementalDriver interface{ NewMetadataWalk() metadataWalker }
type metadataProbe interface {
	ProbeMetadata(context.Context, driver.NativeKey) error
}

type identifiedRoot interface {
	DiscoveryNamespace() string
	DiscoveryFingerprint(context.Context) (string, error)
}

type rootedProbe struct {
	meta     metadataProbe
	root     identifiedRoot
	expected string
}

func (p rootedProbe) ProbeMetadata(ctx context.Context, k driver.NativeKey) error {
	id, e := p.root.DiscoveryFingerprint(ctx)
	if e != nil {
		return e
	}
	if id == "" || id != p.expected {
		return driver.ErrHistory
	}
	err := p.meta.ProbeMetadata(ctx, k)
	// A successful probe can certify a replacement at an old locator.
	// Guard positive as well as negative evidence against a remount.
	if err == nil || errors.Is(err, driver.ErrNotFound) {
		id, e = p.root.DiscoveryFingerprint(ctx)
		if e != nil {
			return e
		}
		if id != p.expected {
			return driver.ErrHistory
		}
	}
	return err
}

const scanConcurrency = 4
const scanInterval = 60 * time.Second

var errCursorCycle = errors.New("discovery continuation did not advance")

// DiscoveryStatus is safe for display. Never expose adapter errors (which may contain
// paths, subprocess output or request contents) as a failure reason.
type DiscoveryStatus struct {
	Instance string `json:"instance"`
	State    string `json:"state"`
	Scanning bool   `json:"scanning"`
	Complete bool   `json:"complete"`
}
type Scanner struct {
	models   modelDirectory
	registry *driver.Registry
	store    Observer
	onChange func()
	changed  chan struct{}
	slots    chan struct{}
	mu       sync.Mutex
	states   []DiscoveryStatus
	wake     []chan struct{}
	cancel   context.CancelFunc
	closed   bool
	wg       sync.WaitGroup
}

func NewScanner(registry *driver.Registry, store Observer, onChange func()) *Scanner {
	s := &Scanner{registry: registry, store: store, onChange: onChange, changed: make(chan struct{}, 1), slots: make(chan struct{}, scanConcurrency)}
	for _, i := range registry.Instances() {
		s.states = append(s.states, DiscoveryStatus{Instance: i.ID, State: "pending"})
		s.wake = append(s.wake, make(chan struct{}, 1))
	}
	return s
}
func (s *Scanner) Status() []DiscoveryStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DiscoveryStatus{}, s.states...)
}
func (s *Scanner) Start(parent context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	if s.onChange != nil {
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.notifyLoop(ctx) }()
	}
	for n, i := range s.registry.Instances() {
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.worker(ctx, n, i) }()
	}
}

// Coalesce all triggers during a pass into at most one follow-up pass. An
// event can concern an already scanned page, so dropping that replay is unsafe.
func (s *Scanner) Refresh() {
	for _, wake := range s.wake {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
func (s *Scanner) Close() {
	s.mu.Lock()
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
}
func (s *Scanner) notify() {
	if s.onChange != nil {
		select {
		case s.changed <- struct{}{}:
		default:
		}
	}
}
func (s *Scanner) notifyLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.changed:
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		select {
		case <-s.changed:
		default:
		}
		if ctx.Err() == nil {
			s.onChange()
		}
	}
}
func scanResult(err error) string {
	switch {
	case err == nil:
		return "available"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, fs.ErrPermission):
		return "permission_denied"
	case errors.Is(err, driver.ErrHistory):
		return "storage_changed"
	case errors.Is(err, driver.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, errCursorCycle):
		return "cursor_cycle"
	default:
		return "incomplete"
	}
}
func (s *Scanner) worker(ctx context.Context, n int, i driver.Instance) {
	var walk metadataWalker
	if w, ok := i.Driver.(incrementalDriver); ok {
		walk = w.NewMetadataWalk()
	}
	last := "pending"
	var backoff time.Duration
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case s.slots <- struct{}{}:
		}
		if ctx.Err() != nil {
			<-s.slots
			return
		}
		s.mu.Lock()
		s.states[n].Scanning = true
		s.states[n].Complete = false
		s.states[n].State = "scanning"
		s.mu.Unlock()
		changed := false
		err := s.scan(ctx, i, walk, func() { changed = true; s.notify() })
		<-s.slots
		state := scanResult(err)
		s.mu.Lock()
		s.states[n] = DiscoveryStatus{Instance: i.ID, State: state, Complete: err == nil}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		// Subscribers may have fetched a partial list during this pass.
		if state != last || changed {
			s.notify()
		}
		last = state
		delay := scanInterval
		if err == nil {
			backoff = 0
		} else {
			if backoff == 0 {
				backoff = time.Second
			} else {
				backoff = min(2*backoff, 5*time.Minute)
			}
			delay = backoff
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.wake[n]:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *Scanner) scan(ctx context.Context, i driver.Instance, walk metadataWalker, change func()) (res error) {
	j, _ := s.store.(scanJournal)
	st, _ := s.store.(*Store)
	root, _ := i.Driver.(identifiedRoot)
	var rootID string
	tokens := map[string]ScanToken{}
	begin := func(ns string) error {
		if j == nil {
			return nil
		}
		if _, ok := tokens[ns]; ok {
			return nil
		}
		var t ScanToken
		var e error
		if root != nil && st != nil {
			if ns != root.DiscoveryNamespace() {
				return driver.ErrHistory
			}
			t, e = st.beginRootScan(ctx, i.ID, ns, rootID)
		} else {
			t, e = j.BeginScan(ctx, i.ID, ns)
		}
		if e == nil {
			tokens[ns] = t
		}
		return e
	}
	// Even an empty pass must finish the namespaces already in the index. Treat
	// an adapter failure as incomplete, never as an empty successful page.
	defer func() {
		if j == nil {
			return
		}
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if res == nil && root != nil {
			id, e := root.DiscoveryFingerprint(ctx)
			if e != nil {
				res = e
			} else if id != rootID {
				res = driver.ErrHistory
			}
		}
		complete := res == nil && ctx.Err() == nil
		for _, t := range tokens {
			if e := j.FinishScan(end, t, complete); e != nil {
				res = errors.Join(res, e)
			}
		}
		if res == nil && complete {
			if p, ok := i.Driver.(metadataProbe); ok {
				if root != nil {
					p = rootedProbe{p, root, rootID}
				}
				if st != nil {
					for _, t := range tokens {
						if e := st.checkAbsent(ctx, t, p, change); e != nil {
							res = errors.Join(res, e)
						}
					}
				}
			}
		}
	}()
	if root != nil {
		var e error
		rootID, e = root.DiscoveryFingerprint(ctx)
		if e != nil {
			return e
		}
	} else if st != nil {
		ns, e := st.scanNamespaces(ctx, i.ID)
		if e != nil {
			return e
		}
		for _, v := range ns {
			if e := begin(v); e != nil {
				return e
			}
		}
	}
	if v, ok := i.Driver.(interface{ DiscoveryNamespace() string }); ok {
		if e := begin(v.DiscoveryNamespace()); e != nil {
			return e
		}
	}
	if i.Driver == nil {
		return driver.ErrUnavailable
	}
	parents := map[driver.NativeKey]driver.NativeKey{}
	observe := func(m driver.Metadata, at int64, parent *driver.NativeKey) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		var l Logical
		var ch bool
		var e error
		if m.Key.Kind != i.Kind {
			return errors.New("discovered key has wrong driver kind")
		}
		if j == nil {
			l, ch, e = s.store.Observe(ctx, i.ID, m)
		} else {
			if e = begin(m.Key.Namespace); e == nil {
				l, ch, e = j.ObserveScan(ctx, tokens[m.Key.Namespace], m)
			}
		}
		if e != nil {
			return e
		}
		if ch {
			change()
		}
		if st != nil && l.ID != "" {
			if at > l.Activity {
				ch, e = st.NoteActivity(ctx, m.Key, at)
				if e != nil {
					return e
				}
				if ch {
					change()
				}
			}
			if parent != nil {
				parents[m.Key] = *parent
			}
		}
		return nil
	}
	if walk != nil {
		if e := walk(ctx, observe); e != nil {
			return e
		}
	} else if err := discoverPages(ctx, i.Driver, func(m driver.Metadata) error { return observe(m, 0, nil) }); err != nil {
		return err
	}
	for child, parent := range parents {
		ch, e := st.NoteParent(ctx, child, parent)
		if errors.Is(e, sql.ErrNoRows) {
			continue
		}
		if e != nil {
			return e
		}
		if ch {
			change()
		}
	}
	return ctx.Err()
}

func discoverPages(ctx context.Context, d driver.Driver, visit func(driver.Metadata) error) error {
	cursor := ""
	seen := map[string]bool{}
	bytes := 0
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		pageCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		p, e := d.Discover(pageCtx, cursor)
		if e == nil {
			e = pageCtx.Err()
		}
		cancel()
		if e != nil {
			return e
		}
		for _, m := range p.Entries {
			if e := visit(m); e != nil {
				return e
			}
		}
		if p.Next == "" {
			return nil
		}
		if seen[p.Next] {
			return errCursorCycle
		}
		// A broken adapter may continually invent new continuations. Bound
		// retained memory; report incomplete rather than truncating a list.
		bytes += len(p.Next)
		if bytes > 4<<20 || len(seen) >= 1<<16 {
			return errors.New("discovery continuation budget exceeded")
		}
		seen[p.Next] = true
		cursor = p.Next
	}
}
