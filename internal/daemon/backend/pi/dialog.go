package pi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// The native id may appear in the public display, but only a fresh
// occurrence token can answer a request, even when Pi reuses an id.
func dialogRequest(d *proto.Dialog, turn string) driver.Event {
	return driver.Event{Kind: driver.ApprovalRequested, TurnID: turn, ItemID: d.ID, Dialog: &driver.Dialog{
		ID: rand.Text(), Method: d.Method, Title: d.Title, Message: d.Message,
		Placeholder: d.Placeholder, Prefill: d.Prefill, Options: d.Options,
		TimeoutMS: d.TimeoutMS, Display: dialogDisplay(d.Raw),
	}}
}

// DecodeUI already checked the method and field types. Keep only its public
// request fields, including explicit empty values, never extension-private data.
func dialogDisplay(raw json.RawMessage) json.RawMessage {
	var display struct {
		Type        json.RawMessage `json:"type,omitempty"`
		ID          json.RawMessage `json:"id,omitempty"`
		Method      json.RawMessage `json:"method,omitempty"`
		Title       json.RawMessage `json:"title,omitempty"`
		Message     json.RawMessage `json:"message,omitempty"`
		Options     json.RawMessage `json:"options,omitempty"`
		Placeholder json.RawMessage `json:"placeholder,omitempty"`
		Prefill     json.RawMessage `json:"prefill,omitempty"`
		Timeout     json.RawMessage `json:"timeout,omitempty"`
	}
	if json.Unmarshal(raw, &display) != nil {
		return nil
	}
	data, _ := json.Marshal(display)
	return data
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
type dialogSet struct {
	sync.Mutex
	pending map[string]*pendingDialog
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
func (b *binding) track(e driver.Event, settled bool) bool {
	s := &b.dialogs
	s.Lock()
	defer s.Unlock()
	d := e.Dialog
	for id, p := range s.pending {
		if p.native.ID == e.ItemID {
			s.remove(id)
			return false
		}
	}
	if len(s.pending) >= 32 {
		return false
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
	return true
}
func (b *binding) Answer(ctx context.Context, a driver.Answer) error {
	if a.Source != b.src || a.ID == "" {
		return driver.ErrClosed
	}
	if err := b.check(ctx); err != nil {
		return err
	}
	if err := b.verify(ctx); err != nil {
		return safeBindingError(err)
	}
	s := &b.dialogs
	s.Lock()
	p := s.pending[a.ID]
	if p == nil || p.settled || p.cancelOnly && !a.Cancelled || p.end.TurnID != a.TurnID || p.native.ID != a.ItemID || !p.deadline.IsZero() && !time.Now().Before(p.deadline) {
		s.Unlock()
		return driver.ErrClosed
	}
	reply, err := pirpc.Answer(p.native, proto.DialogResponse{Confirmed: a.Confirmed, Value: a.Value, Cancelled: a.Cancelled})
	if err != nil {
		s.Unlock()
		return errors.Join(driver.ErrAnswerNotWritten, err)
	}
	s.remove(a.ID)
	err = b.check(ctx)
	if err == nil {
		if !p.deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, p.deadline)
			defer cancel()
		}
		err = reply.Send(ctx, b.c)
	}
	s.Unlock()
	b.endedDialog(p.end)
	return safeBindingError(err)
}

var _ driver.Responder = (*liveBinding)(nil)
