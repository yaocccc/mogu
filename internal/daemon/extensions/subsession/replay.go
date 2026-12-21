package subsession

// Ported from pi-goui internal/extensions/worker/replay.go. Mogu reports
// facts (Incomplete, Detail, Status) instead of display strings, so every
// client can explain them in its own language.

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

// Replay owns polling outcomes and the last successfully projected recording.
// Copies can prepare independent reads without mutating the published view.
type Replay struct {
	projection driver.RecordingProjection
	// awaitingHeader records a reset whose replacement header has not arrived
	// (an empty or half-written first line). The readable recording is kept
	// until the replacement starts with a validated header.
	awaitingHeader bool
	// Status is the terminal status of the end record; Stopped is set once no
	// further records are expected.
	Status  string
	Stopped bool
	// Incomplete reports a recording that ended without a complete terminal
	// record, or whose reading failed; Detail is the backend's explanation.
	Incomplete bool
	Detail     string
	// A malformed recording needs a validated reset. A transport error
	// leaves the last valid cursor and recording available for another read.
	Err error
}

func NewReplay(decoder driver.RecordingReplay) Replay {
	return Replay{projection: driver.RecordingProjection{Next: decoder}}
}

// ReplayRead contains facts from a read and the caller's polling policy.
// TaskEnded means the caller's grace period for a terminal record has elapsed.
type ReplayRead struct {
	Batch      Batch
	Descriptor Transcript
	Err        error
	Partial    bool
	TaskEnded  bool
}

// Apply validates a read transactionally. A malformed replacement keeps the
// previous readable recording and cannot be hidden by a subsequent end record.
// A single streaming update can replace just the final record and item.
// Other batches detach the mutable containers before replay.
func (r *Replay) Apply(read ReplayRead) bool {
	replacing := read.Batch.Reset || r.awaitingHeader
	if r.Err != nil && r.Stopped && !replacing {
		return false
	}
	if read.Err != nil {
		r.fail(read.Err)
		return true
	}
	recovered := r.Err != nil && !r.Stopped
	if recovered {
		r.Err, r.Incomplete, r.Detail = nil, false, ""
	}
	wasBusy := r.Busy()
	if len(read.Batch.Records) == 0 {
		r.awaitingHeader = replacing
		r.finish(read)
		return recovered || wasBusy != r.Busy()
	}
	if r.projection.Next == nil {
		r.fail(driver.ErrRecordingUnsupported)
		return true
	}
	projected, err := r.projection.Next.ReplayRecording(read.Batch.Records, replacing)
	if err != nil {
		r.fail(err)
		return true
	}
	if replacing {
		*r = Replay{}
	}
	r.projection = projected
	if projected.Stopped {
		r.Status, r.Stopped = projected.Status, true
	}
	if projected.Incomplete {
		r.Incomplete, r.Detail = true, projected.Detail
	}
	r.finish(read)
	return true
}

func (r *Replay) fail(err error) {
	r.Err = err
	r.Incomplete, r.Detail = true, err.Error()
	if Reason(err) != ReasonFailed {
		r.Stopped = true
	}
}

func (r *Replay) finish(read ReplayRead) {
	if read.Descriptor.Incomplete {
		r.Incomplete = true
		r.Detail = cmp.Or(r.Detail, read.Descriptor.Error)
		if !read.Batch.More {
			r.Stopped = true
		}
	} else if !r.Stopped && read.TaskEnded && !read.Batch.More {
		r.Incomplete = true
		r.Detail = cmp.Or(r.Detail, "task ended without a terminal record")
		r.Stopped = true
	}
	if r.Stopped && read.Partial {
		r.Incomplete = true
		r.Detail = cmp.Or(r.Detail, "incomplete trailing record")
	}
}

// ItemParts lets a bounded reader trim the immutable base before copying
// the retained suffix. A non-nil tail replaces the last item of the base.
func (r *Replay) ItemParts() ([]view.Item, driver.RecordingTail) {
	return r.projection.Items, r.projection.Tail
}

// View materializes the entire task for unbounded consumers. The actor uses
// ItemParts to avoid cloning the full prefix on each streaming delta.
func (r *Replay) View() driver.RecordingProjection {
	v := r.projection
	v.Next = nil
	v.Busy, v.Stopped, v.Status = r.Busy(), r.Stopped, r.Status
	v.Incomplete, v.Detail = r.Incomplete, r.Detail
	if v.Tail != nil {
		v.Items = slices.Clone(v.Items)
		v.Items[len(v.Items)-1] = v.Tail.Item()
		v.Tail = nil
	}
	return v
}

func (r *Replay) TailOnly() bool { return r.projection.Tail != nil }

func (r *Replay) Busy() bool { return r.projection.Busy && !r.Stopped }

func (r *Replay) Model() string { return r.projection.Model }
