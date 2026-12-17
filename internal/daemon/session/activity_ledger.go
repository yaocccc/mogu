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
	Stamp          time.Time       `json:"t"`
	Session        string          `json:"s"`
	Project        string          `json:"p,omitempty"`
	Prompt         bool            `json:"q,omitempty"`
	Assistant      bool            `json:"a,omitempty"`
	Model          string          `json:"m,omitempty"`
	Calls          int             `json:"c,omitempty"`
	DelegatedTurns *int            `json:"dt,omitempty"`
	Usage          *dashboardUsage `json:"u,omitempty"`
	ParentTurn     string          `json:"parentTurn,omitempty"` // hashed Codex parent + turn
}
type activityShard struct {
	Events   map[string]observedEvent `json:"events"`
	Aliases  map[string]string        `json:"aliases,omitempty"`
	Awaiting map[string]string        `json:"awaiting,omitempty"` // potential v1 parents discovered after their forks
	// Further migrated copies waiting for the same parent. Optional: a reader
	// that drops it only loses the late merge of those copies.
	AwaitingMore map[string][]string `json:"awaitingMore,omitempty"`
	// Minimum prompt count from a legacy heatmap, on its original local date.
	Legacy int `json:"legacy,omitempty"`
	// Turn ownership survives source receipts, removal and further forks.
	CodexTurns map[string]bool `json:"codexTurns,omitempty"`
}

const activityShardLimit = 16 << 20

func activityFingerprint(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
func activityIdentity(k activityKey, kind string) string {
	if k.legacy {
		kind += "-legacy"
	}
	return activityFingerprint(kind + "/" + k.stamp.Format(time.RFC3339Nano) + "/" + string(k.digest[:]))
}

// Read both shards and receipts with the same bounded, regular-file checks.
// A missing file is normal. Invalid receipts trigger a replay, while damaged
// shards must stop the refresh.
func readLedgerJSON(path string, value any) (bool, error) {
	st, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !st.Mode().IsRegular() || st.Size() > activityShardLimit {
		return false, fmt.Errorf("invalid activity shard")
	}
	f, e := os.Open(path)
	if e != nil {
		return false, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, activityShardLimit+1))
	if e != nil {
		return false, e
	}
	if len(raw) > activityShardLimit || json.Unmarshal(raw, value) != nil {
		return false, fmt.Errorf("invalid activity shard")
	}
	return true, nil
}

func loadShard(path string) (activityShard, bool, error) {
	var s activityShard
	ok, err := readLedgerJSON(path, &s)
	if ok && (s.Events == nil || s.Legacy < 0) {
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
	codexTurn               string
}

func (c ActivityCache) observations(ctx context.Context, codex bool) (map[int][]observation, error) {
	days := map[int][]observation{}
	for _, path := range dashboardFileOrder(c.files) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := c.files[path]
		sid := activityFingerprint(cmp.Or(f.id, path))
		add := func(m activitySample, kind string, e observedEvent) {
			e.Stamp, e.Session, e.Project = m.key.stamp, sid, f.cwd
			o := observation{key: activityIdentity(m.key, kind), e: e}
			if codex {
				o.key = activityFingerprint(sid + o.key)
				if m.content != [sha256.Size]byte{} {
					o.codexTurn = activityFingerprint(f.id + string(m.content[:]))
					if f.parent != "" {
						o.e.ParentTurn = activityFingerprint(f.parent + string(m.content[:]))
					}
				}
			} else if e.DelegatedTurns == nil && (m.key.legacy || f.parent != "") {
				// Remember migrated v1 aliases even after the parent disappears.
				digest := activityIdentity(activityKey{stamp: m.key.stamp, digest: m.content}, kind+"-content")
				if m.key.legacy {
					o.alias = activityFingerprint(path + digest)
				}
				if f.parent != "" {
					o.parentAlias = activityFingerprint(f.parent + digest)
				}
			}
			day := activityDay(e.Stamp)
			days[day] = append(days[day], o)
		}
		for _, p := range f.prompts {
			add(p, "prompt", observedEvent{Prompt: true})
		}
		for _, m := range f.messages {
			add(m.activitySample, "message", observedEvent{Assistant: m.assistant, Model: m.model, Calls: m.calls, Usage: m.usage, DelegatedTurns: m.delegatedTurns})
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
	var u dashboardUsage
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

// DashboardSource owns one ledger and any pre-ledger snapshot. Exactly one
// of AgentDir (Pi) or CodexHome (a checked native store) selects the reader.
type DashboardSource struct {
	AgentDir  string
	CodexHome func(context.Context) (string, error)
	Ledger    string
	Legacy    *ActivityWindow
}

type dashboardScan struct {
	source   DashboardSource
	manifest string
	receipts *activityReceipts
	obs      map[int][]observation
}

func (c ActivityCache) RefreshDashboard(ctx context.Context, root, dir string, now time.Time, legacy *ActivityWindow, publish func(ActivityWindow) error) (ActivityWindow, ActivityCache, error) {
	source := DashboardSource{AgentDir: root, Ledger: dir, Legacy: legacy}
	return c.RefreshSources(ctx, []DashboardSource{source}, now, publish)
}

// RefreshSources scans outside the ledger locks, then merges into the latest
// shards and publishes under all locks, in stable order even across overlapping
// configurations. Only event identities are store-local; projects, time
// windows and token denominators are shared across the whole dashboard.
func (c ActivityCache) RefreshSources(ctx context.Context, sources []DashboardSource, now time.Time, publish func(ActivityWindow) error) (ActivityWindow, ActivityCache, error) {
	fail := func(e error) (ActivityWindow, ActivityCache, error) { return ActivityWindow{}, c, e }
	w := NewActivityWindow(now)
	stats := newDashboardCounts(now, activityDay(w.Start), &w)
	var scans []dashboardScan
	var next ActivityCache
	for _, source := range sources {
		// Replay unchanged sources once: the 26-week ledger pruned older shards.
		version := "sources-v4.json"
		if source.CodexHome != nil {
			version = "rollouts-v2.json"
		} else if c.ToolActivity != nil {
			version = "sources-v5.json"
		}
		manifest := filepath.Join(source.Ledger, version)
		receipts := loadReceipts(manifest)
		var err error
		next, err = c.scan(ctx, source, now, w, receipts)
		if err != nil {
			return fail(err)
		}
		obs, err := next.observations(ctx, source.CodexHome != nil)
		if err != nil {
			return fail(err)
		}
		scans = append(scans, dashboardScan{source, manifest, receipts, obs})
	}
	slices.SortFunc(scans, func(a, b dashboardScan) int { return cmp.Compare(a.source.Ledger, b.source.Ledger) })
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
		if err := scan.merge(ctx, &stats, now.Location()); err != nil {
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
	return w, next, nil
}

func (scan dashboardScan) merge(ctx context.Context, stats *dashboardCounts, zone *time.Location) error {
	dir, legacy := scan.source.Ledger, scan.source.Legacy
	obs, receipts := scan.obs, scan.receipts
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	// Historical floors describe one store only, never the aggregate.
	w := stats.window
	before := w.Counts
	scope := activityFingerprint(dir) + ":"
	// Include one extra UTC day at each boundary for timezone offsets. Legacy
	// floors use local calendar ordinal filenames in the same retained interval.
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
	floors := map[int]int{}
	if legacy != nil {
		for i, n := range legacy.Counts {
			day := activityDay(legacy.Start) + i
			if day >= stats.firstDay && day <= stats.today && n > 0 {
				days[day] = true
				floors[day] = n
			}
		}
	}
	// Legacy snapshots held counts but not identities. Seed the unattributed
	// excess only on first migration, not on every restart or late replay.
	marker := filepath.Join(dir, "seeded")
	_, err := os.Lstat(marker)
	seed := errors.Is(err, os.ErrNotExist)
	if err != nil && !seed {
		return err
	}
	var minimum [ActivityDays]int
	turns := map[string]bool{}
	for _, day := range slices.Sorted(maps.Keys(days)) {
		if e = ctx.Err(); e != nil {
			return e
		}
		path := filepath.Join(dir, strconv.Itoa(day)+".json")
		s, _, e := loadShard(path)
		if e != nil {
			return e
		}
		dirty := false
		for _, o := range obs[day] {
			if o.codexTurn != "" && !s.CodexTurns[o.codexTurn] {
				maputil.Put(&s.CodexTurns, o.codexTurn, true)
				dirty = true
			}
			dirty = s.merge(o) || dirty
		}
		// A copied Codex turn is rewritten at fork time, possibly days later.
		// Visit shards oldest first, including all of this day's owners before
		// resolving copies. No second history scan or parent file is needed.
		if scan.source.CodexHome != nil {
			maps.Copy(turns, s.CodexTurns)
		}
		for key, o := range s.Events {
			if len(key) != sha256.Size*2 || len(o.Session) != sha256.Size*2 || o.Stamp.IsZero() || activityDay(o.Stamp) != day || o.Calls < 0 || o.Prompt && o.Assistant || o.DelegatedTurns != nil && (!o.Assistant || *o.DelegatedTurns < 0) {
				return fmt.Errorf("invalid event in activity shard %d", day)
			}
			if u := o.Usage; u != nil && (u.Known & ^AllTokenFields != 0 || u.Values[0] < 0 || u.Values[1] < 0 || u.Values[2] < 0 || u.Values[3] < 0) {
				return fmt.Errorf("invalid token data in activity shard %d", day)
			}
			if o.ParentTurn != "" && turns[o.ParentTurn] {
				delete(s.Events, key)
				dirty = true
				continue
			}
			local := activityDay(o.Stamp.In(zone))
			if local < stats.firstDay || local > stats.today {
				continue
			}
			f := activityFile{id: scope + o.Session, cwd: o.Project}
			if o.Prompt {
				stats.turns(f, "", local, 1)
				continue
			}
			m := dashboardMessage{activitySample: activitySample{day: local}, assistant: o.Assistant, model: o.Model, calls: o.Calls, usage: o.Usage, delegatedTurns: o.DelegatedTurns}
			if m.keep(stats.firstDay, stats.today) {
				stats.addMessage(f, "", m)
			}
		}
		if day >= stats.firstDay && day <= stats.today {
			minimum[day-stats.firstDay] = s.Legacy
		}
		if dirty {
			if e = saveLedgerJSON(path, s); e != nil {
				return e
			}
		}
	}
	for i, n := range minimum {
		w.Counts[i] = max(w.Counts[i], before[i]+n)
	}
	if seed {
		for day, n := range floors {
			i := day - stats.firstDay
			if w.Counts[i]-before[i] >= n {
				continue
			}
			path := filepath.Join(dir, strconv.Itoa(day)+".json")
			s, _, e := loadShard(path)
			if e != nil {
				return e
			}
			s.Legacy = n
			if e = saveLedgerJSON(path, s); e != nil {
				return e
			}
			w.Counts[i] = before[i] + n
		}
		if e = os.WriteFile(marker, nil, 0600); e != nil {
			return e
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
	for _, off := range []int64{0, max(0, st.Size()-sample)} {
		if _, e := io.Copy(hash, io.NewSectionReader(f, off, min(sample, st.Size()-off))); e != nil {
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
