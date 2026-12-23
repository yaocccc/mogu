package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func ownerFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d, x := boundFixture(t)
	x.epoch, x.snapshot.Meta.BindingEpoch = 4, 4
	x.snapshot.Meta.Phase, x.snapshot.Meta.ActiveRoute = proto.PhaseLive, "A"
	x.localRoute = "different-next-model"
	return m, d, x
}

func onlyOwnerAction(t *testing.T, d *fakeDaemon, x *tab, method string) proto.Frame {
	t.Helper()
	f := req(t, d)
	require.Thatf(t, f.Method == method, "expected %s, got %s", method, f.Method)
	noQueuedRequest(t, d)
	ref, err := decode[proto.SessionRef](f.Params)
	s := x.snapshot.Meta
	want := proto.ActionTarget{BindingEpoch: s.BindingEpoch, Phase: s.Phase, SelectionVersion: s.SelectionVersion}
	require.Thatf(t, err == nil && ref.Session == x.session && ref.Target != nil && *ref.Target == want, "want %v on %s, got %s", want, method, f.Params)
	return f
}

func TestOwnerCommandsTransition(t *testing.T) {
	m, d, x := ownerFixture(t)
	has := func(label string) bool {
		return slices.ContainsFunc(x.comp.items, func(c compItem) bool { return c.label == label })
	}
	typeText(t, m, "/")
	require.That(t, has("/help") && !has("/compact") && !has("/fork"))
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionCommands, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "owner-only"}, {Name: "compact"}, {Name: "fork"}}}, nil))
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Commands = true })
	onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
	require.That(t, has("/owner-only") && !has("/compact") && !has("/fork"))
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.ReadOnly = true })
	require.That(t, !has("/owner-only") && has("/help") && !x.commandsLoading && !x.commandsLoaded && len(x.commands) == 0)
	noQueuedRequest(t, d)
}

func TestColdCommandRevalidation(t *testing.T) {
	for _, outcome := range []string{"present", "gone", "edited", "restored", "error", "revoked", "cold-epoch", "other-route"} {
		t.Run(outcome, func(t *testing.T) {
			m, d, x := ownerFixture(t)
			x.localRoute = ""
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{{RouteID: "A", BackendID: "local", Available: true}}}
			catalog := proto.CommandsResult{Commands: []proto.Command{{Name: "owner-only"}}}
			d.on(proto.MethodSessionCommands, fixedReply(catalog, nil))
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
				s.Actions.Commands, s.Source, s.Intents = true, "local", []string{"next"}
			})
			onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Phase = proto.PhaseCold })
			if outcome == "other-route" {
				x.localRoute = "B"
				m.previews[x.cwd].Routes = append(m.previews[x.cwd].Routes, proto.ModelRoute{RouteID: "B", BackendID: "other", Available: true})
			}
			draft := "/owner-only private arguments"
			typeText(t, m, draft)
			noQueuedRequest(t, d)
			var failure *proto.Error
			if outcome == "gone" {
				catalog.Commands = nil
			} else if outcome == "error" {
				failure = &proto.Error{Code: proto.CodeNotFound}
			}
			d.on(proto.MethodSessionCommands, fixedReply(catalog, failure))
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", ""))
			cmd := m.update(key(tea.KeyEnter))
			require.That(t, cmd != nil && cmd() == nil, "Enter did not request a fresh catalog")
			onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
			require.That(t, x.editor.Value() == draft)
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
				if outcome == "cold-epoch" {
					s.BindingEpoch++
					s.Actions.Commands = false
				} else {
					s.Phase, s.Actions.Commands = proto.PhaseStarting, false
				}
			})
			if outcome == "edited" || outcome == "restored" {
				typeText(t, m, "!")
				if outcome == "restored" {
					press(t, m, key(tea.KeyBackspace))
				} else {
					draft += "!"
				}
			}
			s := &x.snapshot.Meta
			if outcome != "cold-epoch" {
				s.BindingEpoch++
			}
			s.Phase, s.Actions.Commands = proto.PhaseLive, outcome != "revoked"
			drain(t, m, m.snapshotChanged(x, true))
			noQueuedRequest(t, d)
			drain(t, m, nextToolReply(t, m))
			if outcome == "other-route" {
				press(t, m, key(tea.KeyEnter))
			}
			if outcome == "present" || outcome == "cold-epoch" {
				f := req(t, d)
				p, err := decode[proto.SubmitParams](f.Params)
				require.That(t, err == nil && f.Method == proto.MethodSessionSubmit && p.Session == x.session && p.Text == draft && p.RouteID == "A", f)
			} else {
				require.That(t, x.editor.Value() == draft, "lost draft")
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestRevokedCommandIsNotAPrompt(t *testing.T) {
	m, d, x := ownerFixture(t)
	d.on(proto.MethodSessionCommands, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "owner-only"}}}, nil))
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Commands = true })
	onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
	require.That(t, len(x.commands) == 1 && x.commands[0].Name == "owner-only")
	const draft = "/owner-only private arguments"
	typeText(t, m, draft)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Commands = false })
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == draft, x.editor.Value())
}

func TestHelpRespectsNativeGrants(t *testing.T) {
	m, _, x := ownerFixture(t)
	m.setLanguage("en")
	check := func(fork, compact, instructions bool) {
		t.Helper()
		help := m.helpText()
		require.That(t, strings.Contains(help, "/fork") == fork && strings.Contains(help, "/compact") == compact &&
			strings.Contains(help, "/compact [instructions]") == instructions, fork, compact, instructions)
	}
	check(false, false, false)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact = true })
	check(false, true, false)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.CompactInstructions, s.Actions.Fork = true, true })
	check(true, true, true)
}

func TestOwnerStaleCommandReply(t *testing.T) {
	m, d, x := ownerFixture(t)
	set := func(allow bool) tea.Cmd {
		s := x.snapshot.Meta
		s.Actions.Commands = allow
		return event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &s})
	}
	name := "retired"
	d.on(proto.MethodSessionCommands, func(proto.Frame) (any, *proto.Error) {
		result := proto.CommandsResult{Commands: []proto.Command{{Name: name}}}
		name = "fresh"
		return result, nil
	})
	for i := range 2 {
		cmd := set(true)
		require.That(t, cmd != nil && cmd() == nil)
		onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
		if i == 0 {
			drain(t, m, set(false))
		}
	}
	drain(t, m, nextToolReply(t, m))
	require.That(t, x.commandsLoading && !x.commandsLoaded && len(x.commands) == 0)
	drain(t, m, nextToolReply(t, m))
	require.That(t, !x.commandsLoading && x.commandsLoaded && len(x.commands) == 1 && x.commands[0].Name == "fresh")
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.SelectionVersion++ })
	require.That(t, !x.commandsLoaded && len(x.commands) == 0)
	typeText(t, m, "/fre")
	onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
}

func TestOwnerReadOnlyAndResubscribe(t *testing.T) {
	m, d := modelFixture(t)
	x := focusCommands(t, m, d, "a")
	s := snapshot(x.session)
	s.Meta.LogicalID, s.Meta.ReadOnly = x.logicalID, true
	s.Meta.Actions = proto.SessionActions{Commands: true, Fork: true, Compact: true, CompactInstructions: true, Dequeue: true}
	s.Meta.Steering = []string{"preview"}
	s.Items = []view.Item{{ID: "past", Role: "user"}, {ID: "current", Role: "user"}}
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	cmd := m.subscribe(x)
	require.That(t, !x.commandsLoaded && !x.ready)
	drain(t, m, cmd)
	frames := queued(d)
	require.That(t, len(frames) == 1 && frames[0].Method == proto.MethodSessionSubscribe, frames)
	typeText(t, m, "/compact keep")
	press(t, m, key(tea.KeyEnter), dequeueKey(m))
	drain(t, m, m.openForkPicker())
	require.That(t, m.top() == nil && x.editor.Value() == "/compact keep")
	rows := strings.Join(m.queueLines(x, 80), "\n")
	require.That(t, strings.Contains(rows, "preview") && !strings.Contains(rows, m.keyLabel("app.message.dequeue")))
	noQueuedRequest(t, d)
	// A live, writable, file-backed session and history are not grants.
	patchMeta(t, m, x.session, func(meta *proto.SessionMeta) { meta.ReadOnly, meta.Actions = false, proto.SessionActions{} })
	x.setDraft("")
	typeText(t, m, "/fork")
	press(t, m, key(tea.KeyEnter), dequeueKey(m))
	require.That(t, m.top() == nil && x.editor.Value() == "/fork")
	noQueuedRequest(t, d)
}

func TestOwnerCompactKey(t *testing.T) {
	for _, tc := range []struct {
		actions proto.SessionActions
		arg     string
		allowed bool
	}{
		{proto.SessionActions{}, "", false},
		{proto.SessionActions{Compact: true}, "", true},
		{proto.SessionActions{Compact: true}, "keep names", false},
		{proto.SessionActions{CompactInstructions: true}, "keep names", false},
		{proto.SessionActions{Compact: true, CompactInstructions: true}, "keep names", true},
	} {
		m, d, x := ownerFixture(t)
		x.snapshot.Meta.Actions = tc.actions
		draft := strings.TrimSpace("/compact " + tc.arg)
		typeText(t, m, draft)
		press(t, m, key(tea.KeyEnter))
		if !tc.allowed {
			noQueuedRequest(t, d)
			require.That(t, x.editor.Value() == draft)
			continue
		}
		f := onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
		p, err := decode[proto.CompactParams](f.Params)
		require.That(t, err == nil && p.Instructions == tc.arg && x.editor.Value() == "")
	}
}

func TestOwnerRetiredCompactFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		retire func(t *testing.T, m *Model, x *tab)
	}{
		{
			name: "writer_replaced",
			retire: func(t *testing.T, m *Model, x *tab) {
				s := x.snapshot.Meta
				s.BindingEpoch++
				event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &s})
			},
		},
		{
			name: "selection_changed",
			retire: func(t *testing.T, m *Model, x *tab) {
				s := x.snapshot.Meta
				s.SelectionVersion++
				event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &s})
			},
		},
		{
			name: "read_only_roundtrip",
			retire: func(t *testing.T, m *Model, x *tab) {
				s := x.snapshot.Meta
				s.ReadOnly = true
				event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &s})
				s.ReadOnly = false
				event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &s})
			},
		},
		{
			name: "session_rebound",
			retire: func(t *testing.T, m *Model, x *tab) {
				s := x.snapshot.Meta
				s.LogicalID = "other-logical"
				event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &s})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d, x := ownerFixture(t)
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
			x.editor.SetValue("/compact keep names")
			d.on(proto.MethodSessionCompact, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound}))
			cmd := m.key(key(tea.KeyEnter))
			require.That(t, cmd != nil && cmd() == nil)
			onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
			tc.retire(t, m, x)
			require.That(t, x.owner.compactReq == nil, "owner retirement did not clear compactReq")
			x.editor.SetValue("new draft")
			select {
			case msg := <-m.conn.Events():
				r := msg.Tag.(request)
				drain(t, m, m.receive(msg))
				// A stale local timeout must not disconnect the replacement owner either.
				m.update(localFailure{gen: m.generation, req: r, err: context.DeadlineExceeded})
			case <-time.After(2 * time.Second):
				t.Fatal("no compact reply")
			}
			require.That(t, m.conn != nil && x.ready && x.editor.Value() == "new draft")
			noQueuedRequest(t, d)
		})
	}
}

func TestOwnerCompactSingleInFlightAndBusyWarning(t *testing.T) {
	m, d, x := ownerFixture(t)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
	d.on(proto.MethodSessionCompact, fixedReply(nil, &proto.Error{Code: proto.CodeBusy, Message: "writer busy"}))

	// First /compact sends once; a duplicate before the reply is kept locally without sending.
	x.editor.SetValue("/compact")
	cmd := m.key(key(tea.KeyEnter))
	require.That(t, cmd != nil && cmd() == nil)
	onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
	x.editor.SetValue("/compact second")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "/compact second", "duplicate compact consumed draft:", x.editor.Value())
	require.That(t, strings.Contains(m.toast.text, "Compaction already in progress") || strings.Contains(m.toast.text, "压缩正在进行中"), m.toast.text)
	noQueuedRequest(t, d)

	// Busy error releases local in-flight guard and warns cleanly.
	select {
	case msg := <-m.conn.Events():
		drain(t, m, m.receive(msg))
	case <-time.After(2 * time.Second):
		t.Fatal("no compact busy reply")
	}
	require.That(t, x.owner.compactReq == nil, "busy reply left compacting flag set")
	require.That(t, strings.Contains(m.toast.text, "Session busy") || strings.Contains(m.toast.text, "会话正忙"), m.toast.text)

	// After release, a new /compact succeeds; while daemon reports Meta.Compacting, /compact is blocked locally.
	d.on(proto.MethodSessionCompact, fixedReply(map[string]any{}, nil))
	x.editor.SetValue("/compact next")
	press(t, m, key(tea.KeyEnter))
	onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
	require.That(t, x.owner.compactReq == nil && x.editor.Value() == "")
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.Compacting = true
		s.Actions.Compact, s.Actions.CompactInstructions = false, false
	})
	x.editor.SetValue("/compact blocked")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "/compact blocked", x.editor.Value())
	require.That(t, strings.Contains(m.toast.text, "Compaction already in progress") || strings.Contains(m.toast.text, "压缩正在进行中"), m.toast.text)
	noQueuedRequest(t, d)
}

func TestOwnerCompactLifecycleIndependentOfCapabilityChanges(t *testing.T) {
	m, d, x := ownerFixture(t)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
	d.on(proto.MethodSessionCompact, fixedReply(map[string]any{}, nil))

	// Start one compact request; capability toggles must NOT release the in-flight guard.
	x.editor.SetValue("/compact keep")
	cmd := m.key(key(tea.KeyEnter))
	require.That(t, cmd != nil && cmd() == nil)
	onlyOwnerAction(t, d, x, proto.MethodSessionCompact)

	// Revoking CompactInstructions while Compact stays true must not permit a second /compact.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.CompactInstructions = false })
	x.editor.SetValue("/compact")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "/compact", "revoking CompactInstructions released in-flight compact:", x.editor.Value())
	require.That(t, strings.Contains(m.toast.text, "Compaction already in progress") || strings.Contains(m.toast.text, "压缩正在进行中"), m.toast.text)
	noQueuedRequest(t, d)

	// Revoking and restoring both capabilities before the RPC replies must still block overlap.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = false, false })
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
	x.editor.SetValue("/compact overlap")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "/compact overlap", "regranting compact released in-flight guard early:", x.editor.Value())
	require.That(t, strings.Contains(m.toast.text, "Compaction already in progress") || strings.Contains(m.toast.text, "压缩正在进行中"), m.toast.text)
	noQueuedRequest(t, d)

	// Once the RPC reply arrives, the notice is preserved AND the in-flight guard releases.
	select {
	case msg := <-m.conn.Events():
		drain(t, m, m.receive(msg))
	case <-time.After(2 * time.Second):
		t.Fatal("no compact reply")
	}
	require.That(t, m.conn != nil && x.ready && x.owner.compactReq == nil)
	require.That(t, strings.Contains(m.toast.text, "Context compacted") || strings.Contains(m.toast.text, "上下文已压缩"), m.toast.text)

	// Now a new /compact succeeds cleanly.
	d.on(proto.MethodSessionCompact, fixedReply(map[string]any{}, nil))
	x.editor.SetValue("/compact after-reply")
	press(t, m, key(tea.KeyEnter))
	onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
	require.That(t, x.editor.Value() == "")

	// Disconnect must also clear any in-flight compact request so reconnect is never stuck.
	x.editor.SetValue("/compact before-drop")
	cmd = m.key(key(tea.KeyEnter))
	require.That(t, cmd != nil && cmd() == nil)
	onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
	m.dropConnection()
	x.ready = true
	m.syncOwner(x)
	require.That(t, x.owner.compactReq == nil)
}

func TestOwnerCompactBusyFeedbackAfterCompactingPatchAndStaleFilter(t *testing.T) {
	applyPatch := func(t *testing.T, m *Model, x *tab, edit func(*proto.SessionMeta)) {
		t.Helper()
		meta := x.snapshot.Meta
		edit(&meta)
		event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &meta})
	}
	cases := []struct {
		name      string
		cold      bool
		cmd       string
		replyErr  *proto.Error
		patches   func(t *testing.T, m *Model, x *tab)
		wantToast bool
	}{
		{
			name:     "patch_before_busy_plain",
			cmd:      "/compact",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Compacting, s.Busy = true, true
					s.Actions.Compact, s.Actions.CompactInstructions = false, false
				})
			},
			wantToast: true,
		},
		{
			name:     "patch_before_busy_instructions",
			cmd:      "/compact keep",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Compacting, s.Busy = true, true
					s.Actions.Compact, s.Actions.CompactInstructions = false, false
				})
			},
			wantToast: true,
		},
		{
			name:     "cold_resume_patch_before_busy",
			cold:     true,
			cmd:      "/compact",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Phase = proto.PhaseStarting
					s.Compacting, s.Busy = true, true
					s.Actions.Compact, s.Actions.CompactInstructions = false, false
				})
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Phase = proto.PhaseLive
					s.BindingEpoch++
					s.Compacting, s.Busy = true, true
					s.Actions.Compact, s.Actions.CompactInstructions = false, false
				})
			},
			wantToast: true,
		},
		{
			name:     "stale_busy_filtered_after_writer_replacement",
			cmd:      "/compact",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.BindingEpoch++
					s.Compacting, s.Busy = true, true
					s.Actions.Compact, s.Actions.CompactInstructions = false, false
				})
			},
			wantToast: false,
		},
		{
			name:     "stale_busy_filtered_after_selection_change",
			cmd:      "/compact",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.SelectionVersion++
					s.Compacting, s.Busy = true, true
					s.Actions.Compact, s.Actions.CompactInstructions = false, false
				})
			},
			wantToast: false,
		},
		{
			name:     "stale_busy_filtered_after_read_only",
			cmd:      "/compact",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.ReadOnly = true
					s.Actions = proto.SessionActions{}
				})
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.ReadOnly = false
					s.Actions.Compact, s.Actions.CompactInstructions = true, true
				})
			},
			wantToast: false,
		},
		{
			name:     "stale_busy_filtered_after_cold_writer_exit",
			cold:     true,
			cmd:      "/compact",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: func(t *testing.T, m *Model, x *tab) {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Phase = proto.PhaseLive
					s.BindingEpoch++
					s.Compacting, s.Busy = true, true
					s.Actions = proto.SessionActions{}
				})
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Phase = proto.PhaseCold
					s.Compacting, s.Busy = false, false
					s.Actions.Compact = true
				})
			},
			wantToast: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, d, x := ownerFixture(t)
			if tc.cold {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Phase = proto.PhaseCold
					s.Actions.Compact, s.Actions.CompactInstructions = true, true
				})
			} else {
				applyPatch(t, m, x, func(s *proto.SessionMeta) {
					s.Actions.Compact, s.Actions.CompactInstructions = true, true
				})
			}
			d.on(proto.MethodSessionCompact, fixedReply(nil, tc.replyErr))
			x.editor.SetValue(tc.cmd)
			cmd := m.key(key(tea.KeyEnter))
			require.That(t, cmd != nil && cmd() == nil)
			onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
			require.That(t, x.editor.Value() == "", "command was not consumed")

			tc.patches(t, m, x)
			m.toast = toast{}
			select {
			case msg := <-m.conn.Events():
				drain(t, m, m.receive(msg))
			case <-time.After(2 * time.Second):
				t.Fatal("no compact reply")
			}
			require.That(t, x.owner.compactReq == nil, "compactReq not cleared after reply")
			require.That(t, m.conn != nil && x.ready)
			if tc.wantToast {
				require.That(t, strings.Contains(m.toast.text, "Session busy") || strings.Contains(m.toast.text, "会话正忙"), "missing busy warning toast:", m.toast.text)
			} else {
				require.That(t, m.toast.text == "", "stale error produced unexpected toast:", m.toast.text)
			}
		})
	}
}

func TestOwnerCompactReplySurvivesGetCommandsBusyAndCompletionPatch(t *testing.T) {
	applyPatch := func(t *testing.T, m *Model, x *tab, edit func(*proto.SessionMeta)) {
		t.Helper()
		meta := x.snapshot.Meta
		edit(&meta)
		event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &meta})
	}

	t.Run("R6_get_commands_busy_with_idle_meta_flags", func(t *testing.T) {
		m, d, x := ownerFixture(t)
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Actions.Compact, s.Actions.CompactInstructions = true, true
		})
		d.on(proto.MethodSessionCompact, fixedReply(nil, &proto.Error{Code: proto.CodeBusy, Message: "writer busy"}))
		x.editor.SetValue("/compact")
		cmd := m.key(key(tea.KeyEnter))
		require.That(t, cmd != nil && cmd() == nil)
		onlyOwnerAction(t, d, x, proto.MethodSessionCompact)

		// During cold get_commands opening, Meta.Busy and Compacting are both false while Actions are cleared.
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Busy, s.Compacting = false, false
			s.Actions = proto.SessionActions{}
		})
		m.toast = toast{}
		select {
		case msg := <-m.conn.Events():
			drain(t, m, m.receive(msg))
		case <-time.After(2 * time.Second):
			t.Fatal("no compact busy reply")
		}
		require.That(t, x.owner.compactReq == nil)
		require.That(t, strings.Contains(m.toast.text, "Session busy") || strings.Contains(m.toast.text, "会话正忙"), "missing busy warning during get_commands:", m.toast.text)
	})

	t.Run("R8_completion_patch_before_success_reply", func(t *testing.T) {
		m, d, x := ownerFixture(t)
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Actions.Compact, s.Actions.CompactInstructions = true, true
		})
		d.on(proto.MethodSessionCompact, fixedReply(map[string]any{}, nil))
		x.editor.SetValue("/compact keep")
		cmd := m.key(key(tea.KeyEnter))
		require.That(t, cmd != nil && cmd() == nil)
		onlyOwnerAction(t, d, x, proto.MethodSessionCompact)

		// Daemon publishes start (Actions cleared) and completion (Actions restored) BEFORE replying to RPC.
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Compacting, s.Busy = true, true
			s.Actions = proto.SessionActions{}
		})
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Compacting, s.Busy = false, false
			s.Actions.Compact, s.Actions.CompactInstructions = true, true
		})
		m.toast = toast{}
		select {
		case msg := <-m.conn.Events():
			drain(t, m, m.receive(msg))
		case <-time.After(2 * time.Second):
			t.Fatal("no compact success reply")
		}
		require.That(t, x.owner.compactReq == nil)
		require.That(t, strings.Contains(m.toast.text, "Context compacted") || strings.Contains(m.toast.text, "上下文已压缩"), "success notice lost after completion patch:", m.toast.text)
	})

	t.Run("R8_completion_patch_before_failure_reply", func(t *testing.T) {
		m, d, x := ownerFixture(t)
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Actions.Compact, s.Actions.CompactInstructions = true, true
		})
		d.on(proto.MethodSessionCompact, fixedReply(nil, &proto.Error{Code: proto.CodeBackend, Message: "compact boom"}))
		x.editor.SetValue("/compact")
		cmd := m.key(key(tea.KeyEnter))
		require.That(t, cmd != nil && cmd() == nil)
		onlyOwnerAction(t, d, x, proto.MethodSessionCompact)

		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Compacting, s.Busy = true, true
			s.Actions = proto.SessionActions{}
		})
		applyPatch(t, m, x, func(s *proto.SessionMeta) {
			s.Compacting, s.Busy = false, false
			s.Actions.Compact, s.Actions.CompactInstructions = true, true
		})
		m.toast = toast{}
		select {
		case msg := <-m.conn.Events():
			drain(t, m, m.receive(msg))
		case <-time.After(2 * time.Second):
			t.Fatal("no compact failure reply")
		}
		require.That(t, x.owner.compactReq == nil)
		require.That(t, strings.Contains(m.toast.text, "compact boom"), "failure feedback lost after completion patch:", m.toast.text)
	})
}

func TestOwnerForkShortcut(t *testing.T) {
	m, d, x := forkFixture(t, false, i18n.English)
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"app.session.fork":"alt+j"}}`), 0600))
	_, keys, err := config.ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = keys
	x.editor.SetValue("keep")
	press(t, m, key('j', tea.ModAlt))
	require.That(t, m.top() != nil && m.top().tag == "fork")
	d.on(proto.MethodSessionFork, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	press(t, m, key(tea.KeyEnter))
	onlyOwnerAction(t, d, x, proto.MethodSessionFork)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Fork = false })
	press(t, m, key('j', tea.ModAlt))
	require.That(t, m.top() == nil && x.editor.Value() == "keep")
	noQueuedRequest(t, d)
}

func TestOwnerForkMouseAndPicker(t *testing.T) {
	m, d, x := forkFixture(t, false, i18n.English)
	x.localRoute = "next"
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Busy, s.Actions.Fork = true, true })
	mx, my := userHeader(t, m, "first question")
	_, rect, ok := m.forkTarget(mx, my+1)
	require.That(t, ok)
	d.on(proto.MethodSessionFork, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, m.update(tea.MouseClickMsg{X: rect.x, Y: rect.y, Button: tea.MouseLeft}))
	f := onlyOwnerAction(t, d, x, proto.MethodSessionFork)
	p, err := decode[proto.SessionForkParams](f.Params)
	require.That(t, err == nil && p.Entry == "u1/0")
	typeText(t, m, "/fork")
	press(t, m, key(tea.KeyEnter))
	picker := m.top()
	require.That(t, picker != nil && len(picker.options) == 1 && picker.options[0].value == "u1/0")
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Fork = false })
	_, _, ok = m.forkTarget(mx, my+1)
	require.That(t, !ok && m.top() == nil)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Fork = true })
	drain(t, m, picker.choose(m, picker.options[0]))
	drain(t, m, m.requestFork(x, "absent"))
	noQueuedRequest(t, d)
}

func TestOwnerForkPickerAfterReturn(t *testing.T) {
	m, d, x := forkFixture(t, false, i18n.English)
	drain(t, m, m.openForkPicker())
	picker := m.top()
	require.That(t, picker != nil && len(picker.options) == 2)
	// A rejected handoff can return the same tab to the original handle,
	// epoch and selection. A choice made before that is no longer current.
	for _, id := range []string{"b", "a"} {
		drain(t, m, m.switchNative(x, id))
		var methods []string
		for i, f := range queued(d) {
			methods = append(methods, f.Method)
			if i == 4 { // history arrived before the tab had its live title
				p, err := decode[proto.SessionsListParams](f.Params)
				require.That(t, err == nil && p.Indexed && slices.Equal(p.LogicalIDs, []string{id}), p)
			}
		}
		want := []string{proto.MethodSessionOpen, proto.MethodSessionsList, proto.MethodSessionsDirs, proto.MethodSessionSubscribe,
			proto.MethodSessionsList, proto.MethodSessionUnsubscribe, proto.MethodSessionModels}
		require.That(t, slices.Equal(methods, want) && x.ready && x.session == id, methods)
	}
	drain(t, m, picker.choose(m, picker.options[0]))
	noQueuedRequest(t, d)
}

func TestOwnerDequeue(t *testing.T) {
	m, d, x := ownerFixture(t)
	x.snapshot.Meta.Steering = []string{"old"}
	x.editor.SetValue("draft")
	d.on(proto.MethodSessionDequeue, fixedReply(proto.DequeueResult{Steering: []string{"old"}}, nil))
	press(t, m, dequeueKey(m))
	noQueuedRequest(t, d)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Dequeue = true })
	cmd := m.key(dequeueKey(m))
	require.That(t, cmd != nil && cmd() == nil)
	onlyOwnerAction(t, d, x, proto.MethodSessionDequeue)
	x.editor.SetValue("changed")
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Dequeue = false })
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Dequeue = true })
	drain(t, m, nextToolReply(t, m))
	require.That(t, x.editor.Value() == "changed")
	noQueuedRequest(t, d)
	press(t, m, dequeueKey(m))
	onlyOwnerAction(t, d, x, proto.MethodSessionDequeue)
	require.That(t, strings.Contains(x.editor.Value(), "changed") && strings.Contains(x.editor.Value(), "old"))
}

func TestOwnerDequeueTabAndDraft(t *testing.T) {
	for _, rebound := range []bool{false, true} {
		m, d, x := ownerFixture(t)
		x.snapshot.Meta.Actions.Dequeue = true
		x.editor.SetValue("initial")
		// An unfinished terminal command in the result must not consume the
		// newer local draft when the server text is cleaned.
		d.on(proto.MethodSessionDequeue, fixedReply(proto.DequeueResult{Steering: []string{"steer"}, FollowUp: []string{"later\x1b]0;"}}, nil))
		cmd := m.key(dequeueKey(m))
		require.That(t, cmd != nil && cmd() == nil)
		onlyOwnerAction(t, d, x, proto.MethodSessionDequeue)
		other := m.addTab(x.cwd)
		other.editor.SetValue("other")
		m.cur = other
		if rebound {
			other.session, other.snapshot, other.epoch, other.ready = x.session, x.snapshot, x.epoch, true
			x.session = "rebound"
		}
		x.editor.SetValue("edited [image1]")
		x.images = []view.Image{imgA}
		drain(t, m, nextToolReply(t, m))
		want := "edited [image1]"
		if !rebound {
			want = "steer\n\nlater\n\n" + want
		}
		require.That(t, x.editor.Value() == want && slices.Equal(x.images, []view.Image{imgA}) && other.editor.Value() == "other")
		noQueuedRequest(t, d)
	}
}

func TestOwnerDraftEffortWithdrawn(t *testing.T) {
	m, d := modelFixture(t)
	seedDraft(m)
	x := m.cur
	m.chooseRoute(x, "fixture", "medium")
	m.previews[x.cwd].Routes[0].Thinking = []string{"low"}
	x.editor.SetValue("my draft")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == "my draft" && !x.creating && x.draftThinking == "medium")
}

func TestOwnerFirstSubmitCapabilities(t *testing.T) {
	m, d := modelFixture(t)
	m.newDraft()
	x := m.cur
	x.draftRoute = "fixture"
	r := fixtureRoute()
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{r}}
	x.images = []view.Image{imgA}
	x.editor.SetValue("keep [image1]")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, x.creating && cmd != nil)
	// The directory can change between session.new and the first submit.
	m.previews[x.cwd].Routes[0].Images = false
	drain(t, m, cmd)
	var methods []string
	for _, f := range queued(d) {
		methods = append(methods, f.Method)
	}
	// Creation also schedules the normal history refresh, driven by drain.
	want := []string{proto.MethodSessionNew, proto.MethodSessionsList, proto.MethodSessionsDirs, proto.MethodSessionSubscribe}
	require.That(t, slices.Equal(methods, want), methods)
	require.That(t, !x.sending && x.echo == nil && x.editor.Value() == "keep [image1]" && slices.Equal(x.images, []view.Image{imgA}))
}

func TestOwnerUnsupportedInput(t *testing.T) {
	for _, image := range []bool{true, false} {
		m, d, x := thinkingFixture(t)
		r := &m.previews[x.cwd].Routes[0]
		r.Images = false
		x.localRoute, x.localThinking = "A", "unsupported"
		draft := "keep"
		if image {
			x.localThinking = "high"
			x.images = []view.Image{imgA}
			draft += " [image1]"
		}
		x.editor.SetValue(draft)
		press(t, m, key(tea.KeyEnter))
		noQueuedRequest(t, d)
		require.That(t, !x.sending && x.echo == nil && x.editor.Value() == draft && (!image || slices.Equal(x.images, []view.Image{imgA})))
	}
}
