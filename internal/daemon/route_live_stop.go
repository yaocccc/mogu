package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Stop both the frame awaiting acceptance and the visible (possibly joined)
// tail. Only a departed writer invalidates its queue and other live metadata.
func (h *handle) stopLiveDisplay(exited bool) {
	r := &h.routes
	old := r.live.frame
	r.live.frame = stoppedLiveFrame(old)
	if pending := r.stream.live; pending != nil {
		if pending.frame == old {
			pending.frame = r.live.frame
		} else {
			pending.frame = stoppedLiveFrame(pending.frame)
		}
		if exited {
			pending.clearWriterActivity()
		}
	}
	if exited {
		r.stream.observed = false
		r.live.clearWriterActivity()
	}
	if old != r.live.frame {
		// Exit callers publish the change together with their phase transition.
		h.replaceLiveTail(!exited)
	} else if r.stream.observed {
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
		// WriterStopped detaches shared items before clearing Running.
		s := session.State{Items: f.Items}
		s.WriterStopped()
		out := *f
		out.Items = s.Items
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
