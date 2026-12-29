package session

import (
	"bytes"
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// DeferredItem describes an item whose large external attachment payload is
// omitted from the in-memory snapshot and hydrated on demand when requested.
// ExtraBytes is the exact byte delta that Load adds to the marshaled JSON of
// the base Item (allowing exact DeferredBytes sizing before loading).
type DeferredItem struct {
	ExtraBytes int
	Load       func(context.Context, Item) (Item, error)
}

// SnapshotPreparation requests a read-only projection. Its zero value
// requires every interval to succeed and grants no prior branch access.
type SnapshotPreparation struct {
	wholeRoute      *RouteContext // explicit single-route grant, never inferred from a span
	IntervalGaps    bool          // only an explicitly read-only, multi-segment projection may omit a failed interval
	DeferLargeItems int           // when > 0, backends may defer external payloads whose encoded item exceeds this size
}

// WithDeferLargeItems enables backend-neutral on-demand hydration for items
// whose external attachments would exceed threshold bytes once encoded.
func (p SnapshotPreparation) WithDeferLargeItems(threshold int) SnapshotPreparation {
	p.DeferLargeItems = threshold
	return p
}

// TimelinePreparation requests per-interval errors. Identity, input scanning,
// duplicate IDs, cancellation and file-version failures still reject the batch.
func TimelinePreparation() SnapshotPreparation { return SnapshotPreparation{IntervalGaps: true} }

// RouteContext is an immutable continuation of one verified display branch.
// The backend owns the opaque continuation. Never retain live projections.
type RouteContext struct {
	key          driver.NativeKey
	through      string
	fingerprint  string
	recorded     *driver.ContextBreakdown
	continuation any
}

// WithoutRecorded hides a stale estimate while keeping the immutable prefix
// available for a bounded retry. The backend rechecks its fingerprint.
func (r *RouteContext) WithoutRecorded() *RouteContext {
	if r == nil || r.recorded == nil {
		return r
	}
	prefix := *r
	prefix.recorded = nil
	return &prefix
}

// WholeRoutePreparation is only for a single, unsegmented native owner.
// After alone does not grant access to any preceding message.
func WholeRoutePreparation(key driver.NativeKey, previous *RouteContext) SnapshotPreparation {
	p := TimelinePreparation()
	if key.Kind == "" || key.ID == "" {
		return p
	}
	if previous == nil {
		previous = &RouteContext{key: key}
	}
	if previous.key == key {
		p.wholeRoute = previous
	}
	return p
}

// RecordedContext borrows the immutable result only for its displayed owner.
func (r *RouteContext) RecordedContext(key driver.NativeKey, through string) *driver.ContextBreakdown {
	if r == nil || r.key != key || r.through != through {
		return nil
	}
	return r.recorded
}

// WholeRoute returns the requested owner and prefix, or nil for a timeline.
func (p SnapshotPreparation) WholeRoute() *RouteContext { return p.wholeRoute }

// Prefix is borrowed by the owning backend. It must authenticate the owner,
// cursor and fingerprint again before reusing any measurements.
func (r *RouteContext) Prefix() (driver.NativeKey, string, string, any) {
	if r == nil {
		return driver.NativeKey{}, "", "", nil
	}
	return r.key, r.through, r.fingerprint, r.continuation
}

// Bind attaches a verified result to this exact prefix. When replay cannot
// continue, retain only the authenticated cursor for display reconciliation.
func (r *RouteContext) Bind(row *ProjectedSpan, recorded *driver.ContextBreakdown, continuation any, nonMessage bool) {
	next := &RouteContext{key: r.key, through: row.History.Through, fingerprint: row.History.Fingerprint}
	if continuation != nil {
		next.recorded, next.continuation = recorded, continuation
		row.RouteContext = next
	} else if next.through != "" {
		row.proofOnly = next
	}
	if nonMessage {
		row.nonMessageBase = r
	}
}

// ProjectedSpan keeps display data separate from plaintext handoff records.
// ItemEntries gives the stable native owner at each display index; a merged
// tool is owned by its last result in this interval, not by its array offset.
type ProjectedSpan struct {
	// Display metadata for a verified branch tip. Never use as transfer evidence.
	Name          string
	Model         ModelInfo
	Thinking      string
	Stats         Stats // Only for a full, unbounded read of the native owner.
	Err           error // non-nil only for an unavailable interval of a TimelinePreparation
	History       driver.History
	Items         []Item
	ItemEntries   []string
	UserEchoes    map[string]string // display ID -> unique native echo in this span
	UpdatedItems  []Item            // tools owned by the prefix, possibly first seen after Span.After
	MessageCount  int
	RouteContext  *RouteContext           `json:"-"`
	DeferredItems map[string]DeferredItem `json:"-"`

	// AfterFingerprint identifies a suffix's actual predecessor, not just
	// its entry ID. A mismatched append must never authorize a fork.
	AfterFingerprint string

	// Only a verified whole-route projection can attest a native leaf
	// beyond the last public record. Never carry this grant in History.
	nonMessageBase *RouteContext
	proofOnly      *RouteContext
}

// ApplyToolUpdate merges another observation of the same call in place.
// A replayed declaration must not erase a result; a newer result may correct it.
func ApplyToolUpdate(prev *Item, next Item) bool {
	if prev.HasResult && !next.HasResult {
		return false
	}
	args := bytes.TrimSpace(next.Arguments)
	emptyObject := len(args) >= 2 && args[0] == '{' && args[len(args)-1] == '}' &&
		len(bytes.TrimSpace(args[1:len(args)-1])) == 0
	if len(args) == 0 || bytes.Equal(args, []byte("null")) || emptyObject {
		next.Arguments = prev.Arguments
	}
	next.MessageIndex = prev.MessageIndex
	*prev = next
	return true
}

// RoutePrefix preserves the authenticated cursor even when the optional
// replay could not retain measurements for the whole branch.
func (s ProjectedSpan) RoutePrefix() *RouteContext {
	if s.RouteContext != nil {
		return s.RouteContext
	}
	return s.proofOnly
}

// VerifiedNonMessageLeaf binds a display-only cursor to this exact read's
// prefix and branch. A missing public record alone is not proof of a leaf.
func (p SnapshotPreparation) VerifiedNonMessageLeaf(key driver.NativeKey, row ProjectedSpan) bool {
	r := row.RoutePrefix()
	return row.Err == nil && row.nonMessageBase != nil && row.nonMessageBase == p.wholeRoute &&
		r != nil && r.key == key && r.through == row.History.Through && r.fingerprint == row.History.Fingerprint
}
