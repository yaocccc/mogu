package session

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Each UTC day owns its observed event identities and original attribution.
// UTC shards keep identities stable when the local calendar or timezone changes.
// Values are immutable after insertion. No paths to transcripts, raw entry IDs,
// prompt bodies, tool names or arguments are persisted.
type observedEvent struct {
	Stamp          time.Time      `json:"t"`
	Session        string         `json:"s"`
	Project        string         `json:"p,omitempty"`
	Prompt         bool           `json:"q,omitempty"`
	Assistant      bool           `json:"a,omitempty"`
	Model          string         `json:"m,omitempty"`
	Calls          int            `json:"c,omitempty"`
	DelegatedTurns *int           `json:"dt,omitempty"`
	Usage          *ActivityUsage `json:"u,omitempty"`
	ParentTurn     string         `json:"parentTurn,omitempty"` // hashed parent + turn
}
type activityShard struct {
	Events   map[string]observedEvent `json:"events"`
	Aliases  map[string]string        `json:"aliases,omitempty"`
	Awaiting map[string]string        `json:"awaiting,omitempty"` // potential ID-less parents discovered after their forks
	// Further migrated copies waiting for the same parent. Optional: a reader
	// that drops it only loses the late merge of those copies.
	AwaitingMore map[string][]string `json:"awaitingMore,omitempty"`
	// Turn ownership survives source receipts, removal and further forks.
	Turns map[string]bool `json:"turns,omitempty"`
}

const activityShardLimit = 16 << 20

func activityFingerprint(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
func activityIdentity(k ActivityKey, kind string) string {
	if k.Legacy {
		kind += "-legacy"
	}
	return activityFingerprint(kind + "/" + k.Stamp.Format(time.RFC3339Nano) + "/" + string(k.Digest[:]))
}

// Read both shards and receipts with the same bounded, regular-file checks.
// A missing file is normal. Invalid receipts trigger a replay, while damaged
// shards must stop the refresh.
func readLedgerJSON(path string, value any) (bool, error) {
	err := statefile.ReadJSON(path, activityShardLimit, nil, value)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("invalid activity shard")
	}
	return true, nil
}

type cachedShard struct {
	info  os.FileInfo
	shard activityShard // immutable once cached; cloned before mutation
}

func cloneShard(s activityShard) activityShard {
	out := activityShard{
		Events: make(map[string]observedEvent, len(s.Events)),
	}
	for k, v := range s.Events {
		if v.DelegatedTurns != nil {
			dt := *v.DelegatedTurns
			v.DelegatedTurns = &dt
		}
		if v.Usage != nil {
			u := *v.Usage
			v.Usage = &u
		}
		out.Events[k] = v
	}
	if len(s.Aliases) > 0 {
		out.Aliases = maps.Clone(s.Aliases)
	}
	if len(s.Awaiting) > 0 {
		out.Awaiting = maps.Clone(s.Awaiting)
	}
	if len(s.AwaitingMore) > 0 {
		out.AwaitingMore = make(map[string][]string, len(s.AwaitingMore))
		for k, v := range s.AwaitingMore {
			out.AwaitingMore[k] = slices.Clone(v)
		}
	}
	if len(s.Turns) > 0 {
		out.Turns = maps.Clone(s.Turns)
	}
	return out
}

func loadShard(path string) (activityShard, bool, error) {
	var s activityShard
	ok, err := readLedgerJSON(path, &s)
	if ok && s.Events == nil {
		ok, err = false, fmt.Errorf("invalid activity shard")
	}
	if !ok {
		s = activityShard{Events: map[string]observedEvent{}}
	}
	return s, ok, err
}
func saveLedgerJSON(path string, value any) error {
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	if len(b) > activityShardLimit {
		return fmt.Errorf("activity day exceeds size limit")
	}
	return statefile.WriteOptions{Pattern: ".day-*", Sync: true}.Write(path, b)
}

type observation struct {
	key, alias, parentAlias string
	e                       observedEvent
	turn                    string
}

func (c ActivityCache) observations(ctx context.Context) (map[int][]observation, error) {
	days := map[int][]observation{}
	for _, path := range dashboardFileOrder(c.files) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := c.files[path]
		sid := activityFingerprint(cmp.Or(f.ID, path))
		var scope string
		if f.LedgerScope != "" {
			scope = activityFingerprint(f.LedgerScope)
		}
		add := func(m ActivitySample, kind string, e observedEvent) {
			e.Stamp, e.Session, e.Project = m.Key.Stamp, sid, f.CWD
			o := observation{key: activityIdentity(m.Key, kind), e: e}
			if scope != "" {
				o.key = activityFingerprint(scope + o.key)
			}
			if m.Turn != [sha256.Size]byte{} {
				o.turn = activityFingerprint(f.ID + string(m.Turn[:]))
				if f.ParentID != "" {
					o.e.ParentTurn = activityFingerprint(f.ParentID + string(m.Turn[:]))
				}
			}
			if e.DelegatedTurns == nil && (m.Key.Legacy || f.ParentPath != "") {
				// Remember content aliases even after the parent disappears.
				digest := activityIdentity(ActivityKey{Stamp: m.Key.Stamp, Digest: m.Content}, kind+"-content")
				if m.Key.Legacy {
					o.alias = activityFingerprint(path + digest)
				}
				if f.ParentPath != "" {
					o.parentAlias = activityFingerprint(f.ParentPath + digest)
				}
			}
			day := ActivityDay(e.Stamp)
			days[day] = append(days[day], o)
		}
		for _, p := range f.Prompts {
			add(p, "prompt", observedEvent{Prompt: true})
		}
		for _, m := range f.Messages {
			add(m.ActivitySample, "message", observedEvent{Assistant: m.Assistant, Model: m.Model, Calls: m.Calls, Usage: m.Usage, DelegatedTurns: m.DelegatedTurns})
		}
	}
	return days, nil
}

// A previous scan can miss calls (on another local day) or token fields.
// Fill only missing measurements. Never charge the same response twice.
func (e *observedEvent) fill(other observedEvent) bool {
	if !e.Assistant {
		return false
	}
	calls := e.Calls == 0 && other.Calls > 0
	if calls {
		e.Calls = other.Calls
	}
	incoming := other.Usage
	if incoming == nil {
		return calls
	}
	var u ActivityUsage
	if e.Usage != nil {
		u = *e.Usage
	}
	missing := incoming.Known &^ u.Known
	if missing == 0 {
		return calls
	}
	for i := range u.Values {
		if missing&(1<<i) != 0 {
			u.Values[i] = incoming.Values[i]
		}
	}
	u.Known |= missing
	e.Usage = &u
	return true
}

func (s *activityShard) merge(o observation) bool {
	key := o.key
	dirty := false
	bind := func(alias, target string) {
		if alias == "" || alias == target {
			return
		}
		if bound := s.Aliases[alias]; bound == "" {
			maputil.Put(&s.Aliases, alias, target)
			dirty = true
		} else if bound != target {
			return
		}
		// A copy stored before its parent was identified is the same event as
		// the target. Keep one: the target's attribution, plus anything only
		// the copy had measured.
		copied, stored := s.Events[alias]
		if !stored {
			return
		}
		delete(s.Events, alias)
		if kept, exists := s.Events[target]; exists {
			kept.fill(copied)
			copied = kept
		}
		s.Events[target] = copied
		dirty = true
	}
	if inherited := s.Aliases[o.parentAlias]; inherited != "" {
		bind(key, inherited)
	} else if first := s.Awaiting[o.parentAlias]; o.parentAlias != "" && first == "" {
		// Don't merge independent native IDs just because their text and time
		// coincide. Only a subsequently observed ID-less parent can resolve it.
		maputil.Put(&s.Awaiting, o.parentAlias, key)
		dirty = true
	} else if o.parentAlias != "" && first != key && s.Aliases[key] == "" && !slices.Contains(s.AwaitingMore[o.parentAlias], key) {
		maputil.Put(&s.AwaitingMore, o.parentAlias, append(s.AwaitingMore[o.parentAlias], key))
		dirty = true
	}
	if prior := s.Awaiting[o.alias]; prior != "" {
		bind(key, prior)
		for _, copied := range s.AwaitingMore[o.alias] {
			bind(copied, prior)
		}
		delete(s.Awaiting, o.alias)
		delete(s.AwaitingMore, o.alias)
		dirty = true
	}
	key = cmp.Or(s.Aliases[key], key)
	bind(o.alias, key)
	stored, exists := s.Events[key]
	if !exists {
		s.Events[key] = o.e
		return true
	}
	if stored.fill(o.e) {
		s.Events[key] = stored
		dirty = true
	}
	return dirty
}

// DashboardSource pairs one backend reader with its own private ledger.
type DashboardSource struct {
	Reader ActivitySource
	Ledger string
}

type dashboardScan struct {
	source   DashboardSource
	manifest string
	receipts *activityReceipts
	obs      map[int][]observation
}

func (c ActivityCache) RefreshDashboard(ctx context.Context, reader ActivitySource, dir string, now time.Time, publish func(ActivityWindow) error) (ActivityWindow, ActivityCache, error) {
	source := DashboardSource{Reader: reader, Ledger: dir}
	return c.RefreshSources(ctx, []DashboardSource{source}, now, publish)
}

// RefreshSources scans outside the ledger locks, then merges into the latest
// shards and publishes under all locks, in stable order even across overlapping
// configurations. Only event identities are store-local; projects, time
// windows and token denominators are shared across the whole dashboard.
func (c ActivityCache) RefreshSources(ctx context.Context, sources []DashboardSource, now time.Time, publish func(ActivityWindow) error) (ActivityWindow, ActivityCache, error) {
	fail := func(e error) (ActivityWindow, ActivityCache, error) { return ActivityWindow{}, c, e }
	w := NewActivityWindow(now)
	stats := newDashboardCounts(now, ActivityDay(w.Start), &w)
	var scans []dashboardScan
	var next ActivityCache
	for _, source := range sources {
		if source.Reader == nil {
			return fail(fmt.Errorf("missing activity source"))
		}
		projection := c.projection(source.Reader)
		version := "sources-v4.json"
		if projection.Read != nil {
			version = "sources-v5.json"
		}
		manifest := filepath.Join(source.Ledger, version)
		receipts := loadReceipts(manifest)
		var err error
		next, err = c.scan(ctx, source.Reader, now, w, projection, receipts)
		if err != nil {
			return fail(err)
		}
		obs, err := next.observations(ctx)
		if err != nil {
			return fail(err)
		}
		scans = append(scans, dashboardScan{source, manifest, receipts, obs})
	}
	slices.SortFunc(scans, func(a, b dashboardScan) int { return cmp.Compare(a.source.Ledger, b.source.Ledger) })
	nextShards := make(map[string]cachedShard, len(c.shards))
	for i, scan := range scans {
		dir := scan.source.Ledger
		if i > 0 && dir == scans[i-1].source.Ledger {
			return fail(fmt.Errorf("duplicate dashboard ledger"))
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fail(err)
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return fail(fmt.Errorf("invalid activity ledger directory"))
		}
		unlock, err := activityLock(ctx, filepath.Join(dir, "ledger.lock"))
		if err != nil {
			return fail(err)
		}
		defer unlock()
		if err := scan.merge(ctx, &stats, now.Location(), c.shards, nextShards); err != nil {
			return fail(err)
		}
	}
	w.Stats = stats.finish()
	w.AsOf = now
	if publish != nil {
		if err := publish(w); err != nil {
			return fail(err)
		}
	}
	if len(scans) > 1 {
		next.files = nil // Ledger receipts, not one store's files, govern reuse.
	}
	if len(nextShards) > 0 {
		next.shards = nextShards
	}
	return w, next, nil
}

func (scan dashboardScan) merge(ctx context.Context, stats *dashboardCounts, zone *time.Location, prevShards, nextShards map[string]cachedShard) error {
	dir := scan.source.Ledger
	obs, receipts := scan.obs, scan.receipts
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	scope := activityFingerprint(dir) + ":"
	// Include one extra UTC day at each boundary for timezone offsets.
	days := map[int]bool{}
	for day := range obs {
		days[day] = true
	}
	var expired []string
	for _, entry := range entries {
		var day int
		if _, err := fmt.Sscanf(entry.Name(), "%d.json", &day); err != nil || entry.Name() != strconv.Itoa(day)+".json" {
			continue
		}
		if day < stats.firstDay-1 {
			expired = append(expired, filepath.Join(dir, entry.Name()))
			continue
		}
		if day <= stats.today+1 {
			days[day] = true
		}
	}
	turns := map[string]bool{}
	for _, day := range slices.Sorted(maps.Keys(days)) {
		if e = ctx.Err(); e != nil {
			return e
		}
		path := filepath.Join(dir, strconv.Itoa(day)+".json")
		var s activityShard
		var st os.FileInfo
		var fromCache, cloned bool
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
			if prev, ok := prevShards[path]; ok && SameFileVersion(prev.info, info) {
				s, st, fromCache = prev.shard, info, true
			}
		}
		if !fromCache {
			var loaded bool
			s, loaded, e = loadShard(path)
			if e != nil {
				return e
			}
			if loaded {
				if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
					st = info
				}
			}
		}
		ensureWritable := func() {
			if fromCache && !cloned {
				s = cloneShard(s)
				cloned = true
			}
		}
		dirty := false
		if dayObs := obs[day]; len(dayObs) > 0 {
			ensureWritable()
			for _, o := range dayObs {
				if o.turn != "" && !s.Turns[o.turn] {
					maputil.Put(&s.Turns, o.turn, true)
					dirty = true
				}
				dirty = s.merge(o) || dirty
			}
		}
		// A copied turn may be rewritten at fork time, possibly days later.
		// Visit shards oldest first, including all of this day's owners before
		// resolving copies. No second history scan or parent file is needed.
		maps.Copy(turns, s.Turns)
		iterEvents := s.Events
		for key, o := range iterEvents {
			if !fromCache || cloned {
				if len(key) != sha256.Size*2 || len(o.Session) != sha256.Size*2 || o.Stamp.IsZero() || ActivityDay(o.Stamp) != day || o.Calls < 0 || o.Prompt && o.Assistant || o.DelegatedTurns != nil && (!o.Assistant || *o.DelegatedTurns < 0) {
					return fmt.Errorf("invalid event in activity shard %d", day)
				}
				if u := o.Usage; u != nil && (u.Known & ^AllTokenFields != 0 || u.Values[0] < 0 || u.Values[1] < 0 || u.Values[2] < 0 || u.Values[3] < 0) {
					return fmt.Errorf("invalid token data in activity shard %d", day)
				}
			}
			if o.ParentTurn != "" && turns[o.ParentTurn] {
				ensureWritable()
				delete(s.Events, key)
				dirty = true
				continue
			}
			local := ActivityDay(o.Stamp.In(zone))
			if local < stats.firstDay || local > stats.today {
				continue
			}
			f := ActivityFile{ID: scope + o.Session, CWD: o.Project}
			if o.Prompt {
				stats.turns(f, "", local, 1)
				continue
			}
			m := ActivityMessage{ActivitySample: ActivitySample{Day: local}, Assistant: o.Assistant, Model: o.Model, Calls: o.Calls, Usage: o.Usage, DelegatedTurns: o.DelegatedTurns}
			if m.Keep(stats.firstDay, stats.today) {
				stats.addMessage(f, "", m)
			}
		}
		if dirty {
			if e = saveLedgerJSON(path, s); e != nil {
				return e
			}
			if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
				nextShards[path] = cachedShard{info: info, shard: s}
			}
		} else if st != nil {
			nextShards[path] = cachedShard{info: st, shard: s}
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// Commit receipts only after ALL affected shards. A crash before this point
	// makes the next scan replay the files; it never loses or duplicates events.
	if !maps.Equal(receipts.previous, receipts.current) {
		// Best-effort optimization (including very large roots). Never substitute
		// a receipt for a successful ledger write.
		_ = saveLedgerJSON(scan.manifest, receipts.current)
	}
	for _, p := range expired {
		if e = os.Remove(p); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	return nil
}

// Receipts are an optimization, never the source of statistics. A missing
// receipt only causes a replay; the durable event keys decide what is new.
type sourceReceipt struct {
	Sig         sourceVersion
	Zone        string
	Day, Future int
}
type sourceVersion struct {
	Size, Modified int64
	Sample         string
}
type activityReceipts struct{ previous, current map[string]sourceReceipt }

func sourceSignature(f *os.File, st os.FileInfo, revision string) (sourceVersion, error) {
	hash := sha256.New()
	io.WriteString(hash, revision)
	const sample = 256
	var buf [sample]byte
	for _, off := range []int64{0, max(0, st.Size()-sample)} {
		if _, e := io.CopyBuffer(hash, io.NewSectionReader(f, off, min(sample, st.Size()-off)), buf[:]); e != nil {
			return sourceVersion{}, e
		}
	}
	return sourceVersion{st.Size(), st.ModTime().UnixNano(), hex.EncodeToString(hash.Sum(nil))}, nil
}
func loadReceipts(path string) *activityReceipts {
	r := &activityReceipts{current: map[string]sourceReceipt{}}
	if ok, _ := readLedgerJSON(path, &r.previous); !ok {
		r.previous = nil // json.Unmarshal may have populated a partial map.
	}
	return r
}

func activityLock(ctx context.Context, path string) (func(), error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	st, se := f.Stat()
	ls, le := os.Lstat(path)
	if se != nil || le != nil || !ls.Mode().IsRegular() || !os.SameFile(st, ls) {
		f.Close()
		return nil, fmt.Errorf("invalid ledger lock")
	}
	// Project locks also support Solaris and illumos. Sharing the file
	// primitive must not enable ledger writes on either platform.
	if runtime.GOOS == "solaris" || runtime.GOOS == "illumos" {
		f.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("activity ledger locking unsupported")
	}
	if err := statefile.Lock(ctx, f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
