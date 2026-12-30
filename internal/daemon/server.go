// Package daemon owns backend processes, projected sessions and WS transport.
package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/secure"
	"github.com/yaocccc/mogu/internal/version"
	"github.com/yaocccc/mogu/internal/view"
)

const Version = version.Version

type Config struct {
	notificationTransport http.RoundTripper // nil uses the plugin host default
	Token, Cwd            string
	// An explicit registry or instance list is never augmented.
	Backends         *driver.Registry
	BackendConfigs   []BackendConfig
	Delegates        map[string]DelegateProfile
	BackendOverrides map[string]BackendOverride // explicit CLI options by enabled instance ID
	AutoBackends     bool                       // detect optional adapters when BackendConfigs is nil
	fileRoot         string                     // first native file store
	HandoffBytes     int                        // explicit byte cap, zero selects the adaptive default
	autoHandoff      bool
	IdleTimeout      time.Duration
	MaxIdleInstances int
	MinIdleDuration  time.Duration
	// ColdGrace is how long a handle without a backend instance and without
	// subscribers survives (zero means DefaultColdGrace). It covers the gap
	// between session.open and session.subscribe and a brief reconnect.
	ColdGrace time.Duration
	// NoPlanUsage disables quota reads and requests for all instances;
	// usage.plans stays empty. Explicit account subscriptions are independent.
	NoPlanUsage bool
	// WebBundle provides the immutable embedded client, if built with Web.
	WebBundle func() (proto.WebBundle, error)
	// StateDir is Mogu's private state directory. Plan usage keeps its
	// fallback cache in StateDir/cache; when empty it has no disk cache.
	// The project list is StateDir/projects.json; when empty it lives in a
	// temporary directory removed on Close.
	StateDir string
	Plugins  []string // explicitly enabled IDs in StateDir/plugins
	// PluginHTTPProxy is mogud.json's pluginHttpProxy (notify.ParseProxy):
	// the host's explicit proxy for plugin HTTP. Empty connects directly.
	PluginHTTPProxy string
	pluginProxy     *url.URL // PluginHTTPProxy, parsed by New
}

// DefaultColdGrace keeps an unsubscribed read-only handle long enough for a
// client to subscribe after opening it or to reconnect after a network blip.
const DefaultColdGrace = 30 * time.Second

type Server struct {
	idle            idleQueue
	contexts        contextCache
	routeCleanup    map[*execution.Session]string
	cfg             Config
	treeReads       chan struct{}
	treeWrite       chan struct{} // serialize worktree preflight and checkout
	fileSlots       chan struct{} // concurrent directory walks and rankings
	previewSlots    chan struct{} // bounded through the final socket write
	handoffSlots    chan struct{} // bounded read-only cold/live handoff preparations
	deferredSlots   chan struct{} // bounded concurrent on-demand deferred item hydrations
	backends        *driver.Registry
	delegateStops   map[string]int64 // last explicit stop by logical ID, under mu
	delegating      map[string]int   // child launches per parent, -1 during deletion, under mu
	mcp             writerMCP
	index           *catalog.Store // always open before serving, even without a persistent state directory
	ledger          routeLedger
	scanner         *catalog.Scanner
	titles          titleQueue
	byLogical       map[string]*handle
	opening         map[string]chan struct{}
	info            proto.DaemonInfo
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex // serializes membership, published summaries and live broadcasts
	peers           map[*peer]bool
	rpcSlots        chan struct{} // bounded unauthenticated TCP handshakes
	pairSlots       chan struct{} // separate pool; a user may be waiting for approval
	handles         map[string]*handle
	files           map[string]*handle
	trustedSessions map[string]bool // logicalID -> in-memory session approval trust; guarded by mu
	live            []proto.SessionInfo
	disk            sync.Mutex // orders selection, closed-file mutations and creation
	wg              sync.WaitGroup
	cleanupErr      error
	gitMu           sync.Mutex
	gitFlights      map[string]*gitFlight
	projectsMu      sync.Mutex // orders this daemon's project list edits; the file lock orders other processes
	projectsTemp    string     // private project list directory when no StateDir is configured (under projectsMu)
	usage           *usageFeed[view.PlanQuota]
	usageGroups     []usageGroup     // registry order; items guarded by usage.mu
	savedUsage      []usageItem      // startup only, consumed by initUsage
	pluginUsage     pluginUsageState // last committed preferences and directory, under reloadMu
	accounts        *usageFeed[view.Account]
	plugins         pluginBridge
	pairing         *pairing   // paired devices and the host-opened pairing window
	reloadMu        sync.Mutex // serializes reloads, plugin settings snapshots/changes and shutdown
	settings        atomic.Pointer[hotSettings]

	backendToolsMu sync.Mutex // orders tool settings edits and writer snapshots
	delegatesMu    sync.Mutex // serializes settings requests, never taken by writers
	delegates      atomic.Pointer[delegateProfiles]

	quotaEnabled, quotaAvailable bool                 // under reloadMu
	quotaOff                     map[usageSource]bool // nil when inactive; guarded by usage.mu
	quotaFooter                  *view.PluginFooter   // immutable snapshots, guarded by usage.mu
}

func New(cfg Config) (*Server, error) {
	if cfg.Token == "" {
		return nil, errors.New("daemon authentication token is required")
	}
	if cfg.IdleTimeout < 0 || cfg.MaxIdleInstances < 0 || cfg.MinIdleDuration < 0 || cfg.ColdGrace < 0 {
		return nil, errors.New("negative idle limit, duration or cold grace")
	}
	if err := validatePlugins(cfg); err != nil {
		return nil, err
	}
	cfg.ColdGrace = cmp.Or(cfg.ColdGrace, DefaultColdGrace)
	var err error
	if cfg.pluginProxy, err = notify.ParseProxy(cfg.PluginHTTPProxy); err != nil {
		return nil, fmt.Errorf("pluginHttpProxy: %w", err)
	}
	if cfg.Cwd == "" {
		cfg.Cwd, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}
	cfg.Cwd, err = directory(cfg.Cwd)
	if err != nil {
		return nil, err
	}
	backends, err := configureBackends(&cfg)
	if err != nil {
		return nil, err
	}
	paired, err := newPairing(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	cfg.Delegates = maps.Clone(cfg.Delegates)
	s := &Server{
		cfg: cfg, backends: backends, ctx: ctx, cancel: cancel,
		info: proto.DaemonInfo{Version: Version, BuildRevision: version.Revision(), Protocol: proto.Version, PID: os.Getpid(), Hostname: host,
			Home: home, AgentDir: cfg.fileRoot, DefaultCwd: cfg.Cwd, StartedAt: time.Now().UnixMilli(),
			Backends: backendIdentities(backends)},
		peers: map[*peer]bool{}, handles: map[string]*handle{}, files: map[string]*handle{},
		live: []proto.SessionInfo{}, pairing: paired,
		treeReads: make(chan struct{}, 4), treeWrite: make(chan struct{}, 1),
		fileSlots: make(chan struct{}, 4), handoffSlots: make(chan struct{}, 4),
		deferredSlots: make(chan struct{}, maxDeferredHydrations),
		rpcSlots:      make(chan struct{}, 16), pairSlots: make(chan struct{}, pairMaxUnauth),
	}
	s.index, err = catalog.Open(cfg.StateDir, backend.IndexFormat())
	if err != nil {
		cancel()
		return nil, err
	}
	s.ledger = s.index
	s.contexts.load(cfg.StateDir)
	// mogud owns the state-directory lock at this point. Recover outstanding
	// creates before the first discovery publication, never by dispatching
	// them again or by treating a matching directory as a create receipt.
	if err := s.recoverCreates(ctx); err != nil {
		cancel()
		return nil, errors.Join(err, s.index.Close())
	}
	if err := s.index.RecoverOperations(ctx); err != nil {
		cancel()
		s.index.Close()
		return nil, err
	}
	s.info.Features = []string{}
	if previewSupported {
		s.previewSlots = make(chan struct{}, 4)
	}
	s.byLogical = make(map[string]*handle)
	s.opening = make(map[string]chan struct{})
	s.scanner = catalog.NewScanner(backends, s.index, s.notifyIndexedSessions)
	s.scanner.Start(ctx)
	s.startIndexedTitles()
	s.restorePluginUsage()
	s.initPlugins()
	s.applySettings(cfg.HandoffBytes, cfg.autoHandoff)
	s.initUsage()
	s.wg.Go(s.watchPluginCards)
	s.wg.Go(s.watchPluginSummaries)
	return s, nil
}
func (s *Server) Done() <-chan struct{} { return s.ctx.Done() }

// Close rejects new writers, waits for every owned process and reports a failed cleanup verdict.
func (s *Server) Close() error {
	s.pairing.shutdown() // fail any waiting pairing client; no new windows
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	mcpErr := s.mcp.close()
	s.wg.Wait()
	s.scanner.Close()
	var driversErr error
	if s.backends != nil {
		for _, i := range s.backends.Instances() {
			if c, ok := i.Driver.(io.Closer); ok {
				if e := c.Close(); e != nil {
					driversErr = errors.Join(driversErr, e)
				}
			}
		}
	}
	var writersErr error
	for w := range s.routeCleanup {
		if e := w.Close(); e != nil {
			writersErr = errors.Join(writersErr, e)
		}
	}
	s.reloadMu.Lock()
	s.plugins.manager.Close() // also stops notification delivery
	s.reloadMu.Unlock()
	s.contexts.save(s.cfg.StateDir)
	indexErr := s.index.Close()
	s.removeProjectsTemp()
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(indexErr, writersErr, driversErr, mcpErr, s.cleanupErr)
}

// ServeHTTP is the public (TCP) listener: health, paired-device WebSockets
// and the pairing socket. It never accepts the master token, URL query
// credentials or forwarded headers; see proto/pairing.go.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.serveTCP(w, r, "")
}

func (s *Server) serveTCP(w http.ResponseWriter, r *http.Request, webCredential string) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case proto.HealthPath:
		writeHealth(w)
	case proto.WSPath, proto.PairPath:
		// Never accept a credential in the upgrade, including alongside a
		// valid protocol offer. A single, exact match prevents downgrade.
		want := []string{proto.WSSubprotocol}
		if r.URL.Path == proto.WSPath {
			want = append(want, proto.RPCSubprotocol)
		}
		if !offersExactly(r, want...) ||
			len(r.Header.Values("Authorization")) != 0 || r.URL.RawQuery != "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.serveSocket(w, r, false, webCredential)
	default:
		http.NotFound(w, r)
	}
}

// Require one header with the ordered, case-sensitive protocol tokens.
func offersExactly(r *http.Request, want ...string) bool {
	values := r.Header.Values("Sec-WebSocket-Protocol")
	if len(values) != 1 {
		return false
	}
	offers := strings.SplitN(values[0], ",", len(want)+1)
	if len(offers) != len(want) {
		return false
	}
	for i, token := range offers {
		if strings.Trim(token, " \t") != want[i] {
			return false
		}
	}
	return true
}

func writeHealth(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"ok":true,"protocol":%d,"auth":%d}`, proto.Version, proto.AuthVersion)
}

// masterAuthorized checks the private master token (local socket only).
func (s *Server) masterAuthorized(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(s.cfg.Token))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

const rpcReadLimit = 16 << 20

// Track upgraded connections from before the first handshake read, so
// shutdown also interrupts and joins silent peers and pending pairings.
func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request, local bool, webCredential string) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	// LocalHandler checked the master token and refused browser origins.
	if local {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto.RPCSubprotocol}})
		if err != nil {
			return
		}
		c.SetReadLimit(rpcReadLimit)
		s.serveWS(c, c, "")
		return
	}

	slots := s.rpcSlots
	if r.URL.Path == proto.PairPath {
		slots = s.pairSlots
	}
	select {
	case slots <- struct{}{}:
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	// Noise authenticates explicit credentials, not ambient cookies.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, Subprotocols: []string{proto.WSSubprotocol},
	})
	if err != nil {
		<-slots
		return
	}
	if r.URL.Path == proto.PairPath {
		defer func() { <-slots }()
		defer c.CloseNow()
		s.servePair(c)
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, handshakeTimeout)
	hashes := s.pairing.hashes()
	if webCredential != "" {
		hashes = append(hashes, credentialHash(webCredential))
	}
	wire, credential, err := secure.Server(ctx, c, hashes, rpcReadLimit)
	cancel()
	<-slots
	if err != nil {
		c.CloseNow()
		return
	}
	if webCredential != "" && subtle.ConstantTimeCompare([]byte(credential), []byte(webCredential)) == 1 {
		s.serveWS(c, wire, "")
		return
	}
	device, ok := s.pairing.authenticate(credential)
	if !ok {
		c.CloseNow()
		return
	}
	s.serveWS(c, wire, device)
}

type messageConn interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
	Write(context.Context, websocket.MessageType, []byte) error
}

type peerConn interface {
	Ping(context.Context) error
	CloseNow() error
}

const (
	peerOutCap       = 512
	peerOutByteLimit = 32 << 20
	peerPingInterval = 25 * time.Second
	peerPingTimeout  = 10 * time.Second
)

// Only the Unix socket passes a raw WebSocket as the message stream.
// On TCP, c is for ping and close only; all application I/O uses wire.
func (s *Server) serveWS(c *websocket.Conn, wire messageConn, device string) {
	ctx, cancel := context.WithCancel(s.ctx)
	p := &peer{
		s: s, c: c, wire: wire, ctx: ctx, cancel: cancel,
		out: make(chan outgoing, peerOutCap), outLimit: peerOutByteLimit,
		pingInterval: peerPingInterval, pingTimeout: peerPingTimeout,
		device: device,
	}
	s.mu.Lock()
	// Re-check under mu: a revocation removes the device first and then
	// closes its peers under mu, so no connection survives it.
	if s.ctx.Err() != nil || (device != "" && !s.pairing.valid(device)) {
		s.mu.Unlock()
		cancel()
		c.CloseNow()
		return
	}
	s.peers[p] = true
	s.mu.Unlock()
	defer s.detach(p)
	// Only the writer touches Write. Keep reading even while a request (e.g.
	// compact) awaits a dialog response or another command from this client.
	q := make(chan proto.Frame, 32)
	var loops sync.WaitGroup
	loops.Go(p.writeLoop)
	loops.Go(p.pingLoop)
	loops.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case f := <-q:
				s.dispatch(p, f)
			}
		}
	})
	defer func() { cancel(); c.CloseNow(); loops.Wait() }()
	for {
		kind, data, err := wire.Read(ctx)
		if err != nil {
			return
		}
		var f proto.Frame
		if kind != websocket.MessageText || json.Unmarshal(data, &f) != nil || f.ID == 0 || f.Method == "" {
			p.reply(f.ID, nil, admissionError(f.Method, problem(proto.CodeBadRequest, "invalid request frame")))
			continue
		}
		select {
		case q <- f:
		case <-ctx.Done():
			return
		default:
			return
		}
	}
}

type outgoing struct {
	data  []byte
	after func()
}
type peer struct {
	local          chan localReply // in-process requester; never registered as a client
	delegateParent string          // verified delegation's parent ID, never read from the wire
	explicitReport bool            // child send_message, not an automatic completion
	usagePending   int             // native settings reads and writes, under s.mu

	fileMu       sync.Mutex
	fileQueries  map[string][]fileQuery // fuzzy requests sharing this connection and cwd
	s            *Server
	c            peerConn
	wire         messageConn
	ctx          context.Context
	cancel       context.CancelFunc
	out          chan outgoing
	outLimit     int64
	outBytes     atomic.Int64
	pingInterval time.Duration
	pingTimeout  time.Duration
	device       string // paired device ID; "" for local access
}

func (p *peer) writeLoop() {
	defer p.cancel()
	for {
		select {
		case <-p.ctx.Done():
			return
		case msg := <-p.out:
			if p.outLimit > 0 {
				p.outBytes.Add(-int64(len(msg.data)))
			}
			ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
			err := p.wire.Write(ctx, websocket.MessageText, msg.data)
			cancel()
			if msg.after != nil {
				msg.after()
			}
			if err != nil {
				return
			}
		}
	}
}

func (p *peer) pingLoop() {
	defer p.cancel()
	interval := p.pingInterval
	if interval <= 0 {
		interval = peerPingInterval
	}
	timeout := p.pingTimeout
	if timeout <= 0 {
		timeout = peerPingTimeout
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-tick.C:
			ctx, cancel := context.WithTimeout(p.ctx, timeout)
			err := p.c.Ping(ctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (p *peer) send(msg outgoing) {
	if msg.data == nil {
		p.cancel()
		return
	} // Never skip an unencodable revision silently.
	size := int64(len(msg.data))
	if p.outLimit > 0 && p.outBytes.Add(size) > p.outLimit {
		p.outBytes.Add(-size)
		p.cancel()
		return
	}
	select {
	case <-p.ctx.Done():
		if p.outLimit > 0 {
			p.outBytes.Add(-size)
		}
	case p.out <- msg:
	default:
		if p.outLimit > 0 {
			p.outBytes.Add(-size)
		}
		p.cancel()
	}
}
func marshal(v any) json.RawMessage {
	b, _ := json.Marshal(v) // nil on invalid/unrepresentable backend data
	return b
}

// eventFrame encodes the event fields of proto.Frame in one pass: wrapping a
// pre-encoded RawMessage would make json.Marshal rescan a large patch.
type eventFrame struct {
	Event string `json:"event,omitempty"`
	Data  any    `json:"data"` // never omitted, like a non-empty RawMessage
}

func event(name string, v any) outgoing {
	return outgoing{data: marshal(eventFrame{Event: name, Data: v})}
}
func problem(code, msg string) error { return &proto.Error{Code: code, Message: msg} }
func wireErr(err error) *proto.Error {
	if err == nil {
		return nil
	}
	if pe, ok := errors.AsType[*proto.Error](err); ok {
		return pe
	}
	if errors.Is(err, os.ErrNotExist) {
		return &proto.Error{Code: proto.CodeNotFound, Message: err.Error()}
	}
	return &proto.Error{Code: proto.CodeBackend, Message: err.Error()}
}

// admissionError is only for refusals before a submission is handed off.
// A missing receipt after registration is never proof of non-delivery.
func admissionError(method string, err error) error {
	if method != proto.MethodSessionSubmit || err == nil {
		return err
	}
	e := *wireErr(err)
	e.NotDelivered = true
	return &e
}

func (p *peer) reply(id uint64, v any, err error) {
	if p.local != nil {
		p.local <- localReply{v, err}
		return
	}
	p.send(replyMessage(id, v, err))
}

// Like eventFrame, encode successful replies without rescanning a large result.
type resultFrame struct {
	ID     uint64 `json:"id,omitempty"`
	Result any    `json:"result"`
}

func replyMessage(id uint64, v any, err error) outgoing {
	if err == nil {
		if v == nil {
			v = struct{}{}
		}
		if data := marshal(resultFrame{ID: id, Result: v}); data != nil {
			return outgoing{data: data}
		}
		err = problem(proto.CodeInternal, "cannot encode daemon result")
	}
	return outgoing{data: marshal(proto.Frame{ID: id, Error: wireErr(err)})}
}

func (s *Server) detach(p *peer) {
	s.usage.leave(p)
	s.accounts.leave(p)
	s.mu.Lock()
	delete(s.peers, p)
	hs := s.handlesLocked()
	s.mu.Unlock()
	for _, h := range hs {
		h.post(func() {
			if h.removeSubscriber(p) {
				h.touch()
			}
		})
	}
}
func (s *Server) broadcastLocked(msg outgoing) {
	for p := range s.peers {
		p.send(msg)
	}
}
func (s *Server) broadcast(name string, data any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcastLocked(event(name, data))
}

func (s *Server) changed() {
	if s.scanner != nil {
		s.scanner.Refresh()
	}
	s.broadcast(proto.EventSessionsChanged, struct{}{})
}

// running reports whether a phase has a writer. Only such handles are
// daemon state shared by all clients; the rest are private read-only views.
func running(p proto.Phase) bool {
	return p == proto.PhaseStarting || p == proto.PhaseLive || p == proto.PhaseStopping
}

// update keeps sessions.live equal to the running handles. It broadcasts only
// when the list changes, so opening or browsing history is silent.
func (s *Server) update(h *handle, i proto.SessionInfo, firstMessage string) {
	// Search the same preview whether the history is open or cold. The
	// display title may be a name or a shorter message with an ellipsis.
	preview := driver.DisplayTitle("", firstMessage).FirstMessage
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handles[h.id] != h {
		return
	}
	h.listed, h.listedFirstMessage = i, preview
	j := slices.IndexFunc(s.live, func(l proto.SessionInfo) bool { return l.Session == h.id })
	switch {
	case !running(i.Phase):
		if j < 0 {
			return
		}
		s.live = slices.Delete(s.live, j, j+1)
	case j < 0:
		s.live = append(s.live, i)
	case s.live[j] == i:
		return
	default:
		s.live[j] = i
	}
	s.broadcastLiveLocked()
}

// Caller holds mu.
func (s *Server) liveForLocked(p *peer) proto.SessionsLive {
	rows := make([]proto.SessionInfo, 0, len(s.live))
	for _, v := range s.live {
		if h := s.handles[v.Session]; h != nil && h.metaVisibility(p) == readOnlyDraft {
			v.ReadOnly = true
		}
		rows = append(rows, v)
	}
	return proto.SessionsLive{Sessions: rows}
}

func (s *Server) broadcastLiveLocked() {
	// Only draft creators see a different live list. Share the encoded
	// read-only version among the remaining peers.
	common := event(proto.EventSessionsLive, s.liveForLocked(nil))
	for p := range s.peers {
		msg := common
		for _, v := range s.live {
			if h := s.handles[v.Session]; h != nil && h.creation != nil && h.creation.creator == p {
				msg = event(proto.EventSessionsLive, s.liveForLocked(p))
				break
			}
		}
		p.send(msg)
	}
}
func directory(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	i, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !i.IsDir() {
		return "", problem(proto.CodeBadRequest, "not a directory")
	}
	return abs, nil
}
func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if raw[0] != '{' || json.Unmarshal(raw, v) != nil {
		return problem(proto.CodeBadRequest, "invalid request parameters")
	}
	return nil
}

// requestParams replies to malformed requests before the actor starts work.
func requestParams[T any](p *peer, f proto.Frame) (T, bool) {
	var v T
	err := decode(f.Params, &v)
	if err != nil {
		p.reply(f.ID, nil, err)
	}
	return v, err == nil
}

func (s *Server) dispatch(p *peer, f proto.Frame) {
	var result any
	var err error
	switch f.Method {
	case proto.MethodDaemonInfo:
		s.mu.Lock() // order the snapshot with command and sidebar changes
		info := s.info
		info.Now = time.Now().UnixMilli()
		p.reply(f.ID, info, nil)
		s.mu.Unlock()
		return
	case proto.MethodDaemonReload:
		if _, ok := requestParams[struct{}](p, f); ok {
			s.requestReload(p, f.ID)
		}
		return
	case proto.MethodPluginsList, proto.MethodPluginsReload, proto.MethodPluginsSetEnabled:
		s.requestPluginSettings(p, f)
		return
	case proto.MethodPluginsRun:
		if v, ok := requestParams[proto.PluginRunParams](p, f); ok {
			s.runPlugin(p, f.ID, func(ctx context.Context) (plugin.Result, error) {
				return s.plugins.manager.RunWithSnapshot(ctx, v.Name, v.Args, s.pluginReader(p, v))
			})
		}
		return
	case proto.MethodPluginsAct:
		if v, ok := requestParams[proto.PluginActParams](p, f); ok {
			s.runPlugin(p, f.ID, func(ctx context.Context) (plugin.Result, error) {
				return s.plugins.manager.Act(ctx, v.CardID, v.ActionID)
			})
		}
		return
	case proto.MethodWorktreesList, proto.MethodWorktreesCreate:
		s.requestWorktrees(p, f)
		return
	case proto.MethodFSGit:
		var v proto.FSGitParams
		var cwd string
		if err = decode(f.Params, &v); err == nil {
			cwd, err = s.existingDirectory(v.Cwd)
		}
		if err == nil {
			// Answer from the query goroutine; this connection keeps reading.
			s.gitStatusFor(cwd, v.WithLines, func(g *view.GitStatus) { p.reply(f.ID, proto.FSGitResult{Git: g}, nil) })
			return
		}
	case proto.MethodDaemonWebBundle:
		v, ok := requestParams[proto.WebBundleParams](p, f)
		if !ok {
			return
		}
		if s.cfg.WebBundle == nil {
			err = problem(proto.CodeNotFound, "no embedded Web client")
			break
		}
		bundle, loadErr := s.cfg.WebBundle()
		switch {
		case loadErr != nil:
			err = problem(proto.CodeInternal, "cannot package Web client")
		case v.SHA256 == "":
			bundle.Data = nil
		case v.SHA256 != bundle.SHA256:
			err = problem(proto.CodeConflict, "Web bundle changed")
		}
		result = bundle
	case proto.MethodDaemonShutdown: // attempt to flush the acknowledgement before cancellation
		p.send(outgoing{marshal(proto.Frame{ID: f.ID, Result: json.RawMessage(`{}`)}), s.cancel})
		time.AfterFunc(time.Second, s.cancel)
		return
	case proto.MethodSessionsLive:
		s.mu.Lock()
		p.reply(f.ID, s.liveForLocked(p), nil)
		s.mu.Unlock()
		return
	case proto.MethodClientEnableFeatures:
		if _, ok := requestParams[proto.ClientFeatures](p, f); ok {
			p.reply(f.ID, proto.ClientFeatures{Features: []string{}}, nil)
		}
		return
	case proto.MethodSessionsList, proto.MethodSessionsDirs:
		result, err = s.sessions(p, f)
		if errors.Is(err, sql.ErrNoRows) {
			err = problem(proto.CodeNotFound, "unknown logical session")
		}
	case proto.MethodSessionOpen, proto.MethodSessionsHide, proto.MethodSessionsRestore, proto.MethodSessionsRename, proto.MethodSessionsDelete, proto.MethodSessionsDeletePreview:
		s.changeSession(p, f)
		return
	case proto.MethodFSDirs:
		var v proto.FSDirsParams
		if err = decode(f.Params, &v); err == nil {
			result, err = s.directories(v)
		}
	case proto.MethodProjectsList, proto.MethodProjectsAdd, proto.MethodProjectsUse, proto.MethodProjectsRename, proto.MethodProjectsPin, proto.MethodProjectsDelete:
		result, err = s.projects(f)
	case proto.MethodModelsPreview:
		s.previewModels(p, f)
		return
	case proto.MethodDelegatesList, proto.MethodDelegatesUpdate:
		s.requestSettings(p, f.ID, f.Method, func() (any, error) {
			return s.delegateSettings(p.ctx, f)
		})
		return
	case proto.MethodBackendTools, proto.MethodBackendSetToolDisabled, proto.MethodBackendSetToolHook:
		s.requestBackendTools(p, f)
		return
	case proto.MethodUsageSettings, proto.MethodUsageSetEnabled, proto.MethodUsageSetSource:
		s.requestUsageSettings(p, f)
		return
	case proto.MethodUsagePlans:
		s.usage.subscribe(p, f.ID)
		return
	case proto.MethodUsageUnsubscribe:
		s.usage.leave(p)
	case proto.MethodAccountsList:
		s.accounts.subscribe(p, f.ID)
		return
	case proto.MethodAccountsUnsubscribe:
		s.accounts.leave(p)
	case proto.MethodSessionNew:
		v, ok := requestParams[proto.SessionNewParams](p, f)
		if !ok {
			return
		}
		err = routeError(s.startNew(p, f.ID, v))
		if err == nil {
			return
		}
	case proto.MethodOperationsGet, proto.MethodOperationsAcknowledge:
		v, ok := requestParams[proto.OperationRef](p, f)
		if !ok {
			return
		}
		var op catalog.Operation
		if f.Method == proto.MethodOperationsAcknowledge {
			op, err = s.acknowledge(p, v.OperationID)
		} else {
			op, err = s.index.SubmitOperation(p.ctx, v.OperationID)
		}
		result, err = statusOf(op), routeError(err)
	default:
		if err = s.dispatchSession(p, f); err == nil {
			return
		}
		err = admissionError(f.Method, err)
	}
	p.reply(f.ID, result, err)
}

// A session call carries the same decoded reference through actor dispatch
// and model lookup. Large submissions release the original JSON before
// they join the actor queue.
type sessionCall struct {
	proto.Frame
	ref         proto.SessionRef
	submit      *proto.SubmitParams
	gone        error // the reply if the session ends before the request is handled
	delegatedAt int64 // only set by a verified parent, never parsed from the wire
	wakeAfter   int64 // original child dispatch time for a parent wake
}

func parseSessionCall(f proto.Frame) (sessionCall, error) {
	c := sessionCall{Frame: f}
	if f.Method == proto.MethodSessionSubmit {
		// Keep Session on the outer reference. SubmitParams is the
		// durable body, whose fingerprint excludes this transient handle.
		type body struct{ proto.SubmitParams }
		var v struct {
			proto.SessionRef
			body
		}
		if decode(f.Params, &v) == nil {
			c.ref, c.submit, c.Params = v.SessionRef, &v.SubmitParams, nil
			return c, nil
		}
		// Preserve handle lookup before submit-specific parameter errors.
	}
	err := decode(f.Params, &c.ref)
	return c, err
}

// Resolve the method before decoding any session reference. A nil error
// transfers responsibility for the reply to the selected handler.
func (s *Server) dispatchSession(p *peer, f proto.Frame) error {
	var routed, checkTail bool
	switch f.Method {
	case proto.MethodFSPreview:
		return s.previewFile(p, f)
	case proto.MethodSessionToolView:
		return s.sessionToolView(p, f)
	case proto.MethodSessionSummary:
		return s.sessionSummary(p, f)
	case proto.MethodSessionSubmit,
		proto.MethodSessionModels, proto.MethodSessionAbort, proto.MethodSessionClose:
		routed = true
	case proto.MethodSessionCompact, proto.MethodSessionFork, proto.MethodSessionHandoff, proto.MethodSessionCommands:
		checkTail = true
	case proto.MethodSessionSubscribe, proto.MethodSessionHistory,
		proto.MethodSessionItemChunk, proto.MethodSessionUnsubscribe, proto.MethodFSFiles, proto.MethodSessionDialog:
	default:
		return problem(proto.CodeUnknownMethod, "unknown method")
	}

	call, err := parseSessionCall(f)
	// Even read-like native operations may call ensureLive. Do not open or
	// fork an uncertain writer on the strength of a human acknowledgement.
	if checkTail && err == nil {
		if id := s.handleLogicalID(call.ref.Session); id != "" {
			if e := s.index.CheckTail(p.ctx, id); e != nil {
				return routeError(e)
			}
		}
	}
	if f.Method == proto.MethodSessionFork {
		s.forkSession(p, f) // validates its own params and ignores subscription fields
		return nil
	}
	if f.Method == proto.MethodSessionHandoff {
		s.handoffSession(p, f)
		return nil
	}
	if err != nil {
		return err
	}
	if f.Method == proto.MethodFSFiles && call.ref.Session == "" {
		s.searchFiles(p, f, "")
		return nil
	}
	h := s.lookupHandle(call.ref.Session)
	gone := problem(proto.CodeNotFound, "unknown session")
	if routed {
		gone = problem(proto.CodeNotFound, "session closed")
	}
	call.gone = admissionError(f.Method, gone)
	if h != nil && h.deliver(p, call.Frame, call.gone, func() {
		if checkTail {
			if err := h.checkActionTarget(call.ref.Target); err != nil {
				p.reply(call.ID, nil, err)
				return
			}
		}
		switch {
		case routed, call.Method == proto.MethodSessionCompact, call.Method == proto.MethodSessionCommands:
			h.routeRequest(p, call)
		default:
			if err := s.handleAccess(p, h, call.Method); err != nil {
				p.reply(call.ID, nil, err)
				return
			}
			h.request(p, call)
		}
	}) {
		return nil
	}
	if routed && h == nil {
		return problem(proto.CodeNotFound, "no such session")
	}
	return gone
}
