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
	x.nextRouteID = "different-next-model"
	return m, d, x
}

func onlyOwnerAction(t *testing.T, d *fakeDaemon, x *tab, method string) proto.Frame {
	t.Helper()
	f := req(t, d)
	require.Thatf(t, f.Method == method, "expected %s, got %s", method, f.Method)
	noQueuedRequest(t, d)
	ref, err := decode[proto.SessionRef](f.Params)
	s := x.snapshot.Meta
	want := proto.ActionTarget{BindingEpoch: s.BindingEpoch, Phase: s.Phase}
	require.Thatf(t, err == nil && ref.Session == x.session && ref.Target != nil && *ref.Target == want, "want %v on %s, got %s", want, method, f.Params)
	return f
}

func TestDraftCommandPreview(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	rows := []proto.ModelRoute{
		{RouteID: "A", BackendID: "one", Available: true, CommandPreview: true},
		{RouteID: "B", BackendID: "two", Available: true, CommandPreview: true},
		{RouteID: "C", BackendID: "none", Available: true},
	}
	d.on(proto.MethodCommandsPreview, func(f proto.Frame) (any, *proto.Error) {
		v, err := decode[proto.CommandsPreviewParams](f.Params)
		require.That(t, err == nil && v.Cwd == "/project", v)
		return proto.CommandsResult{Commands: []proto.Command{{Name: "ext-" + v.BackendID}}}, nil
	})
	typeText(t, m, "/ext")
	noQueuedRequest(t, d)
	drain(t, m, m.previewReady(request{cwd: x.cwd}, proto.ModelsPreviewResult{Routes: rows}))
	require.That(t, strings.Contains(screen(m), "/ext-one"), x.comp.items)
	expect(t, d, proto.MethodCommandsPreview, nil)
	drain(t, m, m.chooseRoute(x, "B", ""))
	expect(t, d, proto.MethodCommandsPreview, nil)
	mustContain(t, m, "/ext-two")
	mustNotContain(t, m, "/ext-one")
	_, handled := m.slash("/ext-two args")
	require.That(t, !handled, "current draft command must follow first input")
	drain(t, m, m.chooseRoute(x, "C", ""))
	mustNotContain(t, m, "/ext-two")
	_, handled = m.slash("/ext-two args")
	require.That(t, handled, "old command became an ordinary prompt")
	noQueuedRequest(t, d)
}

func TestCommandPreviewRetry(t *testing.T) {
	m, d := modelFixture(t)
	seedDraft(m)
	m.previews[m.cur.cwd].Routes[0].CommandPreview = true
	d.on(proto.MethodCommandsPreview, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "ext-one"}}}, nil))
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeBusy}))
	typeText(t, m, "/ext")
	expect(t, d, proto.MethodCommandsPreview, nil)
	typeText(t, m, "-one arg")
	for range 2 {
		press(t, m, key(tea.KeyEnter))
		require.That(t, m.cur.editor.Value() == "/ext-one arg", m.cur.editor.Value())
		expect(t, d, proto.MethodSessionNew, nil)
		noQueuedRequest(t, d)
	}
}

func TestCommandRetryAfterFirstSubmitRefusal(t *testing.T) {
	m, d := modelFixture(t)
	seedDraft(m)
	m.previews[m.cur.cwd].Routes[0].CommandPreview = true
	commands := proto.CommandsResult{Commands: []proto.Command{{Name: "ext-one"}}}
	d.on(proto.MethodCommandsPreview, fixedReply(commands, nil))
	d.on(proto.MethodSessionCommands, fixedReply(commands, nil))
	s := snapshot("n")
	s.Meta.LogicalID, s.Meta.Busy, s.Meta.Status, s.Meta.Actions.Commands = "n", false, proto.StatusIdle, true
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeBadRequest, Reason: "unsupported_thinking", NotDelivered: true}))
	typeText(t, m, "/ext")
	expect(t, d, proto.MethodCommandsPreview, nil)
	typeText(t, m, "-one arg")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionNew, nil)
	first := firstSubscribedSubmit(t, d)
	require.That(t, first.Text == "/ext-one arg" && m.cur.editor.Value() == first.Text && m.cur.hasNativeCommand("ext-one"), first, m.cur.editor.Value())
	onlyReads := func() {
		t.Helper()
		for _, f := range queued(d) {
			require.That(t, f.Method == proto.MethodSessionModels || f.Method == proto.MethodSessionCommands, f.Method)
		}
	}
	onlyReads()
	press(t, m, key(tea.KeyEnter))
	retry, err := decode[proto.SubmitParams](nextOf(t, d, proto.MethodSessionSubmit).Params)
	require.That(t, err == nil && retry.Session == first.Session && retry.Text == first.Text && retry.OperationID != "" && retry.OperationID != first.OperationID, retry)
	onlyReads()
}

func TestBackgroundColdPreviewRevocation(t *testing.T) {
	m, d, x := boundFixture(t)
	s := &x.snapshot.Meta
	s.Phase, s.Cwd, s.Actions.Commands = proto.PhaseCold, x.cwd, true
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{RouteID: "A", BackendID: s.Source, Available: true, CommandPreview: true},
	}}
	m.syncOwner(x)
	d.on(proto.MethodCommandsPreview, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "old"}}}, nil))
	x.setDraft("/")
	cmd := m.updateCompletion(x)
	require.That(t, cmd != nil && cmd() == nil)
	expect(t, d, proto.MethodCommandsPreview, nil)
	m.cur = m.addTab(x.cwd)
	for _, grant := range []bool{false, true} {
		x.snapshot.Meta.Actions.Commands = grant
		require.That(t, m.syncOwner(x) == nil, "started preview in background")
		require.That(t, !x.commandsLoading, "background revoke kept old preview pending")
	}
	drain(t, m, nextToolReply(t, m))
	require.That(t, len(x.commands) == 0 && !x.commandsLoaded)
	noQueuedRequest(t, d)
	m.cur = x
	d.on(proto.MethodCommandsPreview, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "new"}}}, nil))
	drain(t, m, m.updateCompletion(x))
	expect(t, d, proto.MethodCommandsPreview, nil)
	require.That(t, x.hasNativeCommand("new") && !x.hasNativeCommand("old"))
}

func TestCommandPreviewScope(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{RouteID: "A", BackendID: "one", Available: true, CommandPreview: true},
		{RouteID: "B", BackendID: "two", Available: true, CommandPreview: true},
	}}
	d.on(proto.MethodCommandsPreview, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "old"}}}, nil))
	x.setDraft("/")
	cmd := m.updateCompletion(x)
	require.That(t, cmd != nil && cmd() == nil)
	expect(t, d, proto.MethodCommandsPreview, nil)
	d.on(proto.MethodCommandsPreview, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "new"}}}, nil))
	cmd = m.chooseRoute(x, "B", "")
	require.That(t, cmd != nil && cmd() == nil)
	expect(t, d, proto.MethodCommandsPreview, nil)
	drain(t, m, nextToolReply(t, m))
	require.That(t, x.commandsLoading && len(x.commands) == 0)
	drain(t, m, nextToolReply(t, m))
	require.That(t, !x.commandsLoading && len(x.commands) == 1 && x.commands[0].Name == "new")
	x.setDraftTarget("/other", "/other")
	require.That(t, len(x.commands) == 0)
	noQueuedRequest(t, d)
}

func TestColdPreviewDoesNotWake(t *testing.T) {
	m, d, x := boundFixture(t)
	s := &x.snapshot.Meta
	s.Phase, s.Cwd = proto.PhaseCold, x.cwd
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{RouteID: "A", BackendID: s.Source, Available: true, CommandPreview: true},
	}}
	d.on(proto.MethodCommandsPreview, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "ext-cold"}}}, nil))
	typeText(t, m, "/ext")
	noQueuedRequest(t, d)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Commands = true })
	expect(t, d, proto.MethodCommandsPreview, nil)
	mustContain(t, m, "/ext-cold")
	cmd, handled := m.slash("/ext-cold args")
	require.That(t, handled && cmd != nil && cmd() == nil)
	onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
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
			x.nextRouteID = ""
			x.snapshot.Meta.Source = "local"
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{{RouteID: "A", BackendID: "local", Available: true}}}
			catalog := proto.CommandsResult{Commands: []proto.Command{{Name: "owner-only"}}}
			d.on(proto.MethodSessionCommands, fixedReply(catalog, nil))
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
				s.Actions.Commands, s.Source = true, "local"
			})
			onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
			patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Phase = proto.PhaseCold })
			if outcome == "other-route" {
				x.nextRouteID = "B"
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
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", "", false))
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
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.BindingEpoch++ })
	expect(t, d, proto.MethodSessionModels, nil)
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, !x.commandsLoaded && len(x.commands) == 0)
	typeText(t, m, "/fre")
	onlyOwnerAction(t, d, x, proto.MethodSessionCommands)
}

func TestOwnerReadOnlyAndResubscribe(t *testing.T) {
	m, d := modelFixture(t)
	x := focusCommands(t, m, d, "a")
	s := snapshot(x.session)
	s.Meta.LogicalID, s.Meta.ReadOnly = x.logicalID, true
	s.Meta.Actions = proto.SessionActions{Commands: true, Fork: true, Compact: true, CompactInstructions: true}
	s.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "active", State: "accepted"}}
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	cmd := m.subscribe(x)
	require.That(t, !x.commandsLoaded && !x.ready)
	drain(t, m, cmd)
	frames := queued(d)
	require.That(t, len(frames) == 1 && frames[0].Method == proto.MethodSessionSubscribe, frames)
	typeText(t, m, "/compact keep")
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp, tea.ModAlt))
	drain(t, m, m.openForkPicker())
	require.That(t, m.top() == nil && x.editor.Value() == "/compact keep")
	require.That(t, !m.canReviewReceipts(x), "accepted operation exposed an action")
	noQueuedRequest(t, d)
	// A live, writable, file-backed session and history are not grants.
	patchMeta(t, m, x.session, func(meta *proto.SessionMeta) {
		meta.ReadOnly, meta.Actions = false, proto.SessionActions{}
		meta.PendingOperations = nil
	})
	x.setDraft("")
	typeText(t, m, "/fork")
	press(t, m, key(tea.KeyEnter), key(tea.KeyUp, tea.ModAlt))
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
			name: "session_replaced",
			retire: func(t *testing.T, m *Model, x *tab) {
				x.session = "replacement"
				x.snapshot.Meta.Session = "replacement"
				m.syncOwner(x)
			},
		},
		{
			name: "connection_dropped",
			retire: func(t *testing.T, m *Model, x *tab) {
				conn := m.conn
				m.dropConnection()
				// Restore a fresh generation on the fixture connection to simulate reconnect.
				m.conn, x.ready = conn, true
				m.syncOwner(x)
			},
		},
		{
			name: "tab_closed",
			retire: func(t *testing.T, m *Model, x *tab) {
				m.closeTab(x)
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
			prevGen := m.generation
			select {
			case msg := <-m.conn.Events():
				tc.retire(t, m, x)
				x.editor.SetValue("new draft")
				m.toast = toast{}
				r := msg.Tag.(request)
				drain(t, m, m.update(wireMsg{prevGen, msg, false}))
				// A stale local timeout must not disconnect the replacement session/connection either.
				m.update(localFailure{gen: prevGen, req: r, err: context.DeadlineExceeded})
			case <-time.After(2 * time.Second):
				t.Fatal("no compact reply")
			}
			require.That(t, m.conn != nil && m.toast.text == "" && x.editor.Value() == "new draft", m.toast.text)
			if tc.name != "tab_closed" {
				require.That(t, x.ready)
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestOwnerCompactBusyWarningAndDisplayGuard(t *testing.T) {
	m, d, x := ownerFixture(t)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
	d.on(proto.MethodSessionCompact, fixedReply(nil, &proto.Error{Code: proto.CodeBusy, Message: "writer busy"}))

	// Rapid /compact submits directly; daemon's busy response is shown clearly.
	x.editor.SetValue("/compact")
	press(t, m, key(tea.KeyEnter))
	onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
	require.That(t, strings.Contains(m.toast.text, "Session busy") || strings.Contains(m.toast.text, "会话正忙"), m.toast.text)

	// While daemon reports Meta.Compacting, /compact is rejected locally without sending.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.Compacting = true
		s.Actions.Compact, s.Actions.CompactInstructions = false, false
	})
	x.editor.SetValue("/compact blocked")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "/compact blocked", x.editor.Value())
	require.That(t, strings.Contains(m.toast.text, "Compaction already in progress") || strings.Contains(m.toast.text, "压缩正在进行中"), m.toast.text)
	noQueuedRequest(t, d)

	// Cold session without compact grant keeps draft without sending.
	x.snapshot.Meta.Phase = proto.PhaseCold
	x.snapshot.Meta.Compacting = false
	x.snapshot.Meta.Actions = proto.SessionActions{Fork: true}
	x.editor.SetValue("/compact cold")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "/compact cold", x.editor.Value())
	require.That(t, strings.Contains(m.toast.text, "Compaction unavailable") || strings.Contains(m.toast.text, "当前不支持此压缩操作"), m.toast.text)
	noQueuedRequest(t, d)
}

func TestOwnerCompactReplyIndependentOfCapabilityAndPatchOrder(t *testing.T) {
	applyPatch := func(t *testing.T, m *Model, x *tab, edit func(*proto.SessionMeta)) {
		t.Helper()
		meta := x.snapshot.Meta
		edit(&meta)
		event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, Meta: &meta})
	}

	for _, tc := range []struct {
		name      string
		replyErr  *proto.Error
		patches   []func(*proto.SessionMeta)
		wantToast []string
	}{
		{
			name:     "busy_after_compacting_patch",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: []func(*proto.SessionMeta){
				func(s *proto.SessionMeta) { s.Compacting, s.Busy, s.Actions = true, true, proto.SessionActions{} },
			},
			wantToast: []string{"Session busy", "会话正忙"},
		},
		{
			name:     "busy_after_get_commands_patch",
			replyErr: &proto.Error{Code: proto.CodeBusy, Message: "writer busy"},
			patches: []func(*proto.SessionMeta){
				func(s *proto.SessionMeta) { s.Compacting, s.Busy, s.Actions = false, false, proto.SessionActions{} },
			},
			wantToast: []string{"Session busy", "会话正忙"},
		},
		{
			name: "completion_patch_before_success",
			patches: []func(*proto.SessionMeta){
				func(s *proto.SessionMeta) { s.Compacting, s.Busy, s.Actions = true, true, proto.SessionActions{} },
				func(s *proto.SessionMeta) {
					s.Compacting, s.Busy = false, false
					s.Actions.Compact, s.Actions.CompactInstructions = true, true
				},
			},
			wantToast: []string{"Context compacted", "上下文已压缩"},
		},
		{
			name:     "completion_patch_before_failure",
			replyErr: &proto.Error{Code: proto.CodeBackend, Message: "compact boom"},
			patches: []func(*proto.SessionMeta){
				func(s *proto.SessionMeta) { s.Compacting, s.Busy, s.Actions = true, true, proto.SessionActions{} },
				func(s *proto.SessionMeta) {
					s.Compacting, s.Busy = false, false
					s.Actions.Compact, s.Actions.CompactInstructions = true, true
				},
			},
			wantToast: []string{"compact boom"},
		},
		{
			name:     "stale_binding_reported_without_retry",
			replyErr: &proto.Error{Code: proto.CodeUnavailable, Reason: "stale_binding", Message: "target changed"},
			patches: []func(*proto.SessionMeta){
				func(s *proto.SessionMeta) { s.BindingEpoch++; s.Actions.Compact = true },
			},
			wantToast: []string{"target changed"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d, x := ownerFixture(t)
			applyPatch(t, m, x, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
			if tc.replyErr == nil {
				d.on(proto.MethodSessionCompact, fixedReply(map[string]any{}, nil))
			} else {
				d.on(proto.MethodSessionCompact, fixedReply(nil, tc.replyErr))
			}

			x.editor.SetValue("/compact keep")
			cmd := m.key(key(tea.KeyEnter))
			require.That(t, cmd != nil && cmd() == nil)
			onlyOwnerAction(t, d, x, proto.MethodSessionCompact)

			for _, edit := range tc.patches {
				applyPatch(t, m, x, edit)
			}
			x.editor.SetValue("keep draft")
			m.toast = toast{}
			select {
			case msg := <-m.conn.Events():
				drain(t, m, m.receive(msg))
			case <-time.After(2 * time.Second):
				t.Fatal("no compact reply")
			}
			require.That(t, x.ready && x.editor.Value() == "keep draft")
			matched := false
			for _, sub := range tc.wantToast {
				matched = matched || strings.Contains(m.toast.text, sub)
			}
			require.That(t, matched, tc.name, m.toast.text)
			noQueuedRequest(t, d)
		})
	}

	t.Run("same_session_window_reset_and_resubscribe_preserve_reply", func(t *testing.T) {
		m, d, x := ownerFixture(t)
		patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Compact, s.Actions.CompactInstructions = true, true })
		d.on(proto.MethodSessionCompact, fixedReply(map[string]any{}, nil))

		x.editor.SetValue("/compact")
		cmd := m.key(key(tea.KeyEnter))
		require.That(t, cmd != nil && cmd() == nil)
		onlyOwnerAction(t, d, x, proto.MethodSessionCompact)
		compactMsg := <-m.conn.Events()

		resubscribe := func(p proto.Patch) {
			fresh := x.snapshot
			fresh.Revision += 5
			fresh.Meta.Compacting, fresh.Meta.Busy = false, false
			fresh.Meta.Actions.Compact, fresh.Meta.Actions.CompactInstructions = true, true
			fresh.Items = []view.Item{{ID: "sum", Role: "assistant", Text: "compacted"}}
			d.on(proto.MethodSessionSubscribe, fixedReply(fresh, nil))
			subCmd := event(m, proto.EventSessionPatch, p)
			require.That(t, subCmd != nil && subCmd() == nil)
			for f := req(t, d); f.Method != proto.MethodSessionSubscribe; f = req(t, d) {
			}
			select {
			case subMsg := <-m.conn.Events():
				drain(t, m, m.receive(subMsg))
			case <-time.After(2 * time.Second):
				t.Fatal("no subscribe reply")
			}
			require.That(t, x.ready)
		}
		meta := x.snapshot.Meta
		meta.Compacting, meta.Busy, meta.Actions = true, true, proto.SessionActions{}
		resubscribe(proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 1, WindowReset: true, Meta: &meta})
		resubscribe(proto.Patch{Session: x.session, Revision: x.snapshot.Revision + 3})

		m.toast = toast{}
		drain(t, m, m.receive(compactMsg))
		require.That(t, strings.Contains(m.toast.text, "Context compacted") || strings.Contains(m.toast.text, "上下文已压缩"), m.toast.text)
	})
}

func TestOwnerForkShortcut(t *testing.T) {
	m, d, x := forkFixture(t, i18n.English)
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
	m, d, x := forkFixture(t, i18n.English)
	x.nextRouteID = "next"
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
	x.draftRoute, x.draftThinking, x.handoffDraft = "fixture", "high", true
	r := fixtureRoute()
	r.Speeds = []string{"fast"}
	m.speedPrefs()[m.thinkingKey(r)] = "fast"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{r}}
	d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{NotDelivered: true, Code: proto.CodeUnavailable, Reason: "unsupported_thinking"}))
	x.images = []view.Image{imgA}
	x.editor.SetValue("keep [image1]")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, x.creating && cmd != nil)
	// The directory can change between session.new and the first submit.
	r.Available, r.Images, r.Thinking, r.Speeds = false, false, []string{"low"}, nil
	m.previews[x.cwd].Routes[0] = r
	drain(t, m, cmd)
	var methods []string
	var p proto.SubmitParams
	for _, f := range queued(d) {
		methods = append(methods, f.Method)
		if f.Method == proto.MethodSessionSubmit {
			var err error
			p, err = decode[proto.SubmitParams](f.Params)
			require.That(t, err == nil, err)
		}
	}
	// Creation also schedules the normal history refresh, driven by drain.
	want := []string{proto.MethodSessionNew, proto.MethodSessionsList, proto.MethodSessionsDirs, proto.MethodSessionSubscribe, proto.MethodSessionSubmit, proto.MethodModelsPreview}
	require.That(t, slices.Equal(methods, want), methods)
	require.That(t, p.Session == x.session && p.OperationID != "" && p.RouteID == "fixture" && p.Thinking == "high" && p.Speed == "fast", p)
	require.That(t, p.Handoff && p.Text == "keep [image1]" && slices.Equal(p.Images, []view.Image{imgA}), p)
	require.That(t, !x.sending && len(x.echoes) == 0 && x.handoffDraft && x.editor.Value() == "keep [image1]" && slices.Equal(x.images, []view.Image{imgA}))
}

func TestOwnerUnsupportedInput(t *testing.T) {
	for _, image := range []bool{true, false} {
		m, d, x := thinkingFixture(t)
		r := &m.previews[x.cwd].Routes[0]
		r.Images = false
		x.nextRouteID, x.nextThinking = "A", "unsupported"
		draft := "keep"
		if image {
			x.nextThinking = "high"
			x.images = []view.Image{imgA}
			draft += " [image1]"
		}
		x.editor.SetValue(draft)
		press(t, m, key(tea.KeyEnter))
		noQueuedRequest(t, d)
		require.That(t, !x.sending && len(x.echoes) == 0 && x.editor.Value() == draft && (!image || slices.Equal(x.images, []view.Image{imgA})))
	}
}
