package daemon

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// A binding error interrupts activity but need not end the writer. Fence
// unfinished or private frames until discarded. A published, settled tail
// survives for history reconciliation and must not fence the next turn.
func (h *handle) stopLiveDisplay(exited bool) {
	r := &h.routes
	if exited {
		h.statuses, h.widgets = nil, nil
	}
	if pending := r.stream.live; pending != nil {
		if exited || !r.stream.ended() || !pending.shown {
			pending.owner = liveDetached
		}
		pending.clearWriterActivity()
	}
	r.live.clearWriterActivity()
	h.stopLiveFrames(false) // publish together with the binding transition
}

// Stop both the frame awaiting acceptance and the visible (possibly joined) tail.
func (h *handle) stopLiveFrames(publish bool) {
	r := &h.routes
	old := r.live.frame
	r.live.frame = stoppedLiveFrame(old)
	if pending := r.stream.live; pending != nil {
		if pending.frame == old {
			pending.frame = r.live.frame
		} else {
			pending.frame = stoppedLiveFrame(pending.frame)
		}
	}
	if old != r.live.frame {
		h.replaceLiveTail(publish)
	} else if publish && r.stream.live != nil && r.stream.live.owner == liveObserved {
		// No receipt settlement follows an unsolicited end to publish idle.
		h.publish()
	}
}

func stoppedLiveFrame(f *driver.LiveFrame) *driver.LiveFrame {
	if f == nil {
		return nil
	}
	for i := range f.Items {
		if !f.Items[i].Running {
			continue
		}
		out := *f
		out.Items = slices.Clone(f.Items)
		for j := i; j < len(out.Items); j++ {
			out.Items[j].Running = false
		}
		return &out
	}
	return f
}

func (l *routeLive) clearWriterActivity() {
	l.pausePreview = false
	l.state.Queue = nil
	l.state.Compacting = nil
	l.stopWorking()
}

func (l *routeLive) stopWorking() {
	if w := l.state.Working; w != nil && w.Active {
		stopped := *w
		stopped.Active = false
		l.state.Working = &stopped
	}
}
