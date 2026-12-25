package pi

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// A native reply key is private to the binding. Publish a fresh occurrence.
func dialogRequest(d *proto.Dialog, turn string) driver.Event {
	return driver.Event{Kind: driver.ApprovalRequested, TurnID: turn, ItemID: d.ID, Dialog: &driver.Dialog{
		ID: rand.Text(), Method: d.Method, Form: d.Method != "confirm", Title: d.Title, Internal: pirpc.InternalDialog(d.Title), Message: d.Message,
		Placeholder: d.Placeholder, Prefill: d.Prefill, Options: d.Options,
		TimeoutMS: d.TimeoutMS, Display: pirpc.DialogDisplay(d.Raw),
	}}
}

const maxDialogTimeoutMS = int64(30 * 24 * time.Hour / time.Millisecond)

type pendingDialog struct {
	native     proto.Dialog
	end        driver.Event
	deadline   time.Time
	cancelOnly bool
	settled    bool
	timer      *time.Timer
}

func (p *pendingDialog) expired() bool {
	return !p.deadline.IsZero() && !time.Now().Before(p.deadline)
}

type dialogSet struct {
	isolateConflicts bool
	sync.Mutex
	interrupted bool // ignore buffered requests until settlement or a fresh prompt
	pending     map[string]*pendingDialog
	ambiguous   map[string]string // native ID -> revoked occurrence
}

func (s *dialogSet) remove(id string) *pendingDialog {
	p := s.pending[id]
	delete(s.pending, id)
	if p != nil && p.timer != nil {
		p.timer.Stop()
	}
	return p
}
func (s *dialogSet) clear() []driver.Event {
	s.Lock()
	defer s.Unlock()
	s.interrupted = false
	s.ambiguous = nil
	return s.removeAllLocked()
}

// A binding error or attempted abort withdraws all grants without proving
// that any of their native requests ended.
func (s *dialogSet) revokeLocked() []driver.Event {
	for id, p := range s.pending {
		maputil.Put(&s.ambiguous, p.native.ID, id)
	}
	return s.removeAllLocked()
}

func (s *dialogSet) removeAllLocked() []driver.Event {
	var ends []driver.Event
	for id := range s.pending {
		ends = append(ends, s.remove(id).end)
	}
	return ends
}
func (b *binding) endedDialog(end driver.Event) {
	select {
	case b.ended <- end:
	case <-b.done:
	case <-b.joined:
	}
}
func (b *binding) track(e driver.Event, received time.Time, settled bool) (driver.Event, bool) {
	s := &b.dialogs
	s.Lock()
	defer s.Unlock()
	if s.interrupted || s.ambiguous[e.ItemID] != "" {
		return driver.Event{}, false
	}
	identityError := func() (driver.Event, bool) {
		s.revokeLocked()
		return driver.Event{Kind: driver.BindingError, Text: "Pi dialog identity unavailable"}, true
	}
	for id, p := range s.pending {
		if p.native.ID == e.ItemID {
			if !s.isolateConflicts {
				return identityError()
			}
			// Neither occurrence can be answered safely by this native ID.
			// Preserve unrelated occurrences on this writer.
			s.remove(id)
			maputil.Put(&s.ambiguous, e.ItemID, id)
			return p.end, true
		}
	}
	d := e.Dialog
	if d.TimeoutMS > 0 && int64(d.TimeoutMS) <= maxDialogTimeoutMS {
		// Account for time spent in the bounded unauthenticated startup buffer.
		remaining := time.Until(received.Add(time.Duration(d.TimeoutMS) * time.Millisecond)).Milliseconds()
		if remaining <= 0 {
			return driver.Event{}, false
		}
		d.TimeoutMS = int(remaining)
	}
	if len(s.pending) >= 32 {
		return identityError()
	}
	p := &pendingDialog{native: proto.Dialog{ID: e.ItemID, Method: d.Method, Options: slices.Clone(d.Options)}, end: driver.Event{Kind: driver.ApprovalEnded, TurnID: e.TurnID, ItemID: e.ItemID, Dialog: &driver.Dialog{ID: d.ID}}}
	p.settled = settled
	p.cancelOnly = d.TimeoutMS < 0 || int64(d.TimeoutMS) > maxDialogTimeoutMS
	maputil.Put(&s.pending, d.ID, p)
	if !settled && d.TimeoutMS > 0 && !p.cancelOnly {
		dur := time.Duration(d.TimeoutMS) * time.Millisecond
		p.deadline = time.Now().Add(dur)
		p.timer = time.AfterFunc(dur, func() {
			s.Lock()
			old := s.remove(d.ID)
			s.Unlock()
			if old != nil {
				b.endedDialog(old.end)
			}
		})
	}
	return e, true
}
func (b *binding) Answer(ctx context.Context, a driver.Answer) error {
	if a.Source != b.src || a.ID == "" {
		return driver.ErrClosed
	}
	err := b.check(ctx)
	if err == nil {
		err = safeBindingError(b.verify(ctx))
	}
	if strings.HasPrefix(a.ID, "mcp:") {
		if b.questions == nil || errors.Is(err, driver.ErrClosed) {
			return driver.ErrClosed
		}
		if errors.Is(err, driver.ErrHistory) || errors.Is(err, driver.ErrNotFound) {
			// Identity drift permanently disqualifies this acquisition.
			b.releaseMCP()
			return driver.ErrClosed
		}
		return b.questions.Send(ctx, questionnaire.Command{Answer: &a, Retry: err != nil}, b.done, b.joined)
	}
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	s := &b.dialogs
	s.Lock()
	p := s.pending[a.ID]
	if p == nil || p.settled || p.cancelOnly && !a.Cancelled || p.end.TurnID != a.TurnID || p.native.ID != a.ItemID || p.expired() {
		s.Unlock()
		return driver.ErrClosed
	}
	if err != nil {
		s.Unlock()
		if b.check(context.Background()) != nil {
			return driver.ErrClosed
		}
		return errors.Join(driver.ErrAnswerNotWritten, err)
	}
	reply, err := pirpc.Answer(p.native, proto.DialogResponse{Confirmed: a.Confirmed, Value: a.Value, Cancelled: a.Cancelled})
	if err != nil {
		s.Unlock()
		return errors.Join(driver.ErrAnswerNotWritten, err)
	}
	if err = b.check(ctx); err != nil {
		s.Unlock()
		if errors.Is(err, driver.ErrClosed) || b.check(context.Background()) != nil {
			return driver.ErrClosed
		}
		return errors.Join(driver.ErrAnswerNotWritten, err)
	}
	s.Unlock()
	if !p.deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, p.deadline)
		defer cancel()
	}
	// Until the sole writer claims this occurrence, Stop and native withdrawal
	// can still revoke it. Once claimed, an abort cannot overtake this write.
	admitted := false
	err = reply.Send(ctx, b.c, func() error {
		s.Lock()
		defer s.Unlock()
		if s.pending[a.ID] != p || p.expired() {
			return driver.ErrClosed
		}
		if err := b.check(ctx); err != nil {
			return err
		}
		s.remove(a.ID)
		admitted = true
		return nil
	})
	s.Lock()
	claimed, pending := admitted, s.pending[a.ID] == p && !p.expired()
	s.Unlock()
	if claimed {
		b.endedDialog(p.end)
	} else if !pending || b.check(context.Background()) != nil || b.c.Err() != nil {
		return driver.ErrClosed
	} else if err != nil && err == ctx.Err() {
		return errors.Join(driver.ErrAnswerNotWritten, err)
	}
	return safeBindingError(err)
}

var _ driver.Responder = (*binding)(nil)
