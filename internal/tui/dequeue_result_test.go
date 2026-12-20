package tui

import (
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDequeueResultAfterEmptyPatch(t *testing.T) {
	for _, change := range []string{"same owner", "tab", "connection", "logical session", "binding", "read only", "regrant", "error"} {
		t.Run(change, func(t *testing.T) {
			m, d, x := ownerFixture(t)
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
				s.Actions.Dequeue = true
				// A consumed head is not part of the returned text.
				s.Steering, s.FollowUp = []string{"consumed", "first", "second"}, []string{"later\nline", "last"}
			})
			// The daemon publishes the empty queue before replying to the clear.
			patched := make(chan struct{})
			release := sync.OnceFunc(func() { close(patched) })
			t.Cleanup(release)
			d.on(proto.MethodSessionDequeue, func(proto.Frame) (any, *proto.Error) {
				<-patched
				if change == "error" {
					return nil, &proto.Error{Code: proto.CodeNotFound}
				}
				return proto.DequeueResult{Steering: []string{"first", "second"}, FollowUp: []string{"later\nline", "last"}}, nil
			})
			cmd := m.key(dequeueKey(m))
			require.That(t, cmd != nil)
			done := make(chan tea.Msg, 1)
			go func() { done <- cmd() }()
			onlyOwnerAction(t, d, x, proto.MethodSessionDequeue)
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
				s.Actions.Dequeue = false
				s.Steering, s.FollowUp = nil, nil
			})
			require.That(t, !x.snapshot.Meta.Actions.Dequeue && x.editor.Value() == "")
			typeText(t, m, "new draft")
			release()
			select {
			case msg := <-done:
				require.That(t, msg == nil, msg)
			case <-time.After(2 * time.Second):
				t.Fatal("dequeue did not finish")
			}
			reply := wireMsg{gen: m.generation, Message: <-m.conn.Events()}
			require.That(t, (reply.Error != nil) == (change == "error") && reply.Tag.(request).method == proto.MethodSessionDequeue)
			press(t, m, dequeueKey(m))
			noQueuedRequest(t, d)

			want := "new draft"
			switch change {
			case "same owner":
				want = "first\n\nsecond\n\nlater\nline\n\nlast\n\nnew draft"
			case "tab":
				m.cur = m.addTab(x.cwd)
				drain(t, m, m.closeTab(x))
				require.That(t, req(t, d).Method == proto.MethodSessionUnsubscribe)
				m.cur.session, m.cur.logicalID, m.cur.epoch = x.session, x.logicalID, x.epoch
				m.cur.snapshot, m.cur.ready = x.snapshot, true
				m.cur.editor.SetValue("replacement")
			case "connection":
				c, _, err := m.dial(m.ctx)
				require.NoError(t, err)
				t.Cleanup(c.Close)
				m.conn, m.generation = c, m.generation+1
			case "logical session":
				patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.LogicalID = "replacement" })
				require.That(t, x.logicalID == "replacement")
			case "binding":
				patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.BindingEpoch++ })
				require.That(t, x.epoch == 5 && req(t, d).Method == proto.MethodSessionModels)
				require.That(t, req(t, d).Method == proto.MethodModelsPreview)
			case "read only":
				patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.ReadOnly = true })
			case "regrant":
				patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
					s.Actions.Dequeue = true
					s.Steering = []string{"new queue"}
				})
			}
			drain(t, m, m.update(reply))
			require.Thatf(t, x.editor.Value() == want, "want %q, got %q", want, x.editor.Value())
			switch change {
			case "same owner":
				mustContain(t, m, "last", "new draft")
			case "tab":
				require.That(t, m.cur.editor.Value() == "replacement")
			case "error":
				require.That(t, x.ready && x.session == "h")
			}
			noQueuedRequest(t, d)
		})
	}
}
