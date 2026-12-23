package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

func (t *tab) writableOwner() bool {
	s := &t.snapshot.Meta
	return t.ready && t.session != "" && s.Session == t.session && !s.ReadOnly
}

// Only the subscribed owner grants native actions. In particular, meta()'s
// local route override is for the next input, not this writer.
func (t *tab) actions() proto.SessionActions {
	s := &t.snapshot.Meta
	if !t.writableOwner() {
		return proto.SessionActions{}
	}
	a := s.Actions
	// Discovery is automatic. Never start a cold writer to fill a menu.
	a.Commands = a.Commands && s.Phase == proto.PhaseLive
	a.CompactInstructions = a.Compact && a.CompactInstructions
	return a
}

func (t *tab) actionTarget() *proto.ActionTarget {
	s := &t.snapshot.Meta
	return &proto.ActionTarget{BindingEpoch: s.BindingEpoch, Phase: s.Phase, SelectionVersion: s.SelectionVersion}
}

type ownerScope struct {
	session, logicalID, source string
	target                     proto.ActionTarget
}

// Independently retire callbacks on revoke, even across a revoke/regrant
// with the same wire target. A queue change must not cancel a fork, etc.
type ownerState struct {
	wake                                      *commandWake
	compactReq                                *compactCall
	retiredCommands                           map[string]bool
	scope                                     ownerScope
	actions                                   proto.SessionActions
	commands, dequeue, compact, customCompact uint64
}

// compactCall tracks one in-flight session.compact request independently of
// advertised Compact/CompactInstructions availability on the same owner target.
type compactCall struct {
	scope        ownerScope
	instructions bool
}

func (c *compactCall) accepts(scope ownerScope) bool {
	if scope == c.scope {
		return true
	}
	if c.scope.target.Phase != proto.PhaseCold {
		return false
	}
	target := scope.target
	scope.target.Phase, scope.target.BindingEpoch = c.scope.target.Phase, c.scope.target.BindingEpoch
	if scope != c.scope {
		return false
	}
	epoch := c.scope.target.BindingEpoch
	switch target.Phase {
	case proto.PhaseCold:
		return target.BindingEpoch == epoch || target.BindingEpoch == epoch+1
	case proto.PhaseStarting:
		return target.BindingEpoch == epoch || target.BindingEpoch == epoch+1
	case proto.PhaseLive:
		return target.BindingEpoch == epoch+1
	}
	return false
}

// Only explicit execution may carry a command lookup across a cold open.
// The daemon fences session.commands against the requested owner and publishes
// the replacement binding before replying.
type commandWake struct {
	scope       ownerScope
	name, route string
	revision    uint64
	follow      bool
}

func (w *commandWake) accepts(scope ownerScope, commands bool) bool {
	target := scope.target
	scope.target.Phase, scope.target.BindingEpoch = w.scope.target.Phase, w.scope.target.BindingEpoch
	if scope != w.scope {
		return false
	}
	epoch := w.scope.target.BindingEpoch
	switch target.Phase {
	case proto.PhaseCold:
		// Writers without a primary file alias remain cold while opening.
		return target.BindingEpoch == epoch && commands || target.BindingEpoch == epoch+1 && !commands
	case proto.PhaseStarting:
		// Opening temporarily withdraws discovery and publishes the new epoch.
		return target.BindingEpoch == epoch || target.BindingEpoch == epoch+1
	case proto.PhaseLive:
		return target.BindingEpoch == epoch+1 && commands
	}
	return false
}

func (m *Model) wakeCommand(t *tab, name string, follow bool) tea.Cmd {
	s := t.meta()
	if t.owner.wake != nil {
		return nil
	}
	if !t.writableOwner() || s.Phase != proto.PhaseCold || !s.Actions.Commands || m.conn == nil {
		return m.warn(m.tr("Command unavailable · draft kept", "命令不可用 · 草稿已保留"))
	}
	w := &commandWake{t.owner.scope, name, s.SelectedRoute, t.editor.Revision(), follow}
	t.owner.wake = w
	return m.call(request{method: proto.MethodSessionCommands, session: t.session, tab: t.id, wake: w},
		proto.SessionRef{Session: t.session, Target: t.actionTarget()})
}

func (m *Model) resumeCommand(t *tab, w *commandWake) tea.Cmd {
	if t != m.cur || !t.hasNativeCommand(w.name) || t.editor.Revision() != w.revision ||
		t.meta().SelectedRoute != w.route {
		return m.warn(m.tr("Command unavailable · draft kept", "命令不可用 · 草稿已保留"))
	}
	return m.send(w.follow)
}

func (m *Model) syncOwner(t *tab) tea.Cmd {
	s := &t.snapshot.Meta
	o := &t.owner
	scope := ownerScope{t.session, s.LogicalID, s.Source, *t.actionTarget()}
	a := t.actions()
	if w := o.wake; w != nil && (!t.writableOwner() || !w.accepts(scope, s.Actions.Commands)) {
		o.wake = nil
	}
	if c := o.compactReq; c != nil && (!t.ready || !c.accepts(scope)) {
		o.compactReq = nil
	}
	changed := scope != o.scope || !t.ready
	old := o.actions
	o.scope, o.actions = scope, a
	if changed || old.Commands != a.Commands {
		o.commands++
		// Keep names only: a draft can outlive its command grant.
		for _, c := range t.commands {
			if o.retiredCommands == nil {
				o.retiredCommands = make(map[string]bool)
			}
			o.retiredCommands[c.Name] = true
		}
		t.commands = nil
		t.commandsLoaded, t.commandsLoading = false, false
	}
	// Clearing the native queue can revoke the grant before the daemon
	// returns its contents. Keep that result's owner until a new grant,
	// another kind of revocation, or a change of writer.
	drained := !a.Dequeue && len(s.Steering)+len(s.FollowUp) == 0
	if changed || !t.writableOwner() || old.Dequeue != a.Dequeue && !drained {
		o.dequeue++
	}
	// Starting a compaction or busy run revokes the compact grant before a
	// racing session.compact receives its busy reply. Keep that grant version
	// only while compacting/busy holds the grant closed; retire it on regrant,
	// any non-busy revocation, or an incompatible owner change.
	compactBusy := t.writableOwner() && (s.Compacting || s.Busy)
	coldCompact := o.compactReq != nil && o.compactReq.accepts(scope)
	compactScopeChanged := changed && !(coldCompact && compactBusy)
	if compactScopeChanged || !t.writableOwner() || (!a.Compact && !compactBusy) || (a.Compact && !old.Compact) {
		o.compact++
	}
	if compactScopeChanged || !t.writableOwner() || (!a.CompactInstructions && !compactBusy) || (a.CompactInstructions && !old.CompactInstructions) {
		o.customCompact++
	}
	if (changed || !a.Fork) && (old.Fork || t.forking) {
		t.forking = false
		t.forkVersion++
		if t == m.cur {
			m.dropModals(func(p *popup) bool { return p.tag == "fork" })
		}
	}
	if changed || old != a {
		m.refreshSlash(t)
	}
	if a.Commands && (!old.Commands || changed && t.comp.kind == '/') {
		return m.loadCommands(t)
	}
	return nil
}

// Check before processing errors or clearing a newer request's flags.
func (t *tab) staleAction(r request) bool {
	return t.staleActionResult(r, &proto.Error{})
}

func (t *tab) staleActionResult(r request, err *proto.Error) bool {
	wrongOwner := t == nil || t.id != r.tab || t.epoch != r.epoch
	switch r.method {
	case proto.MethodSessionCommands:
		if r.wake != nil {
			return t == nil || t.owner.wake != r.wake
		}
		return wrongOwner || !t.actions().Commands || r.version != t.owner.commands
	case proto.MethodSessionDequeue:
		return wrongOwner || r.version != t.owner.dequeue || err != nil && !t.actions().Dequeue
	case proto.MethodSessionCompact:
		if t == nil || t.id != r.tab {
			return true
		}
		sameOwner := t.epoch == r.epoch || r.compact != nil && r.compact.accepts(t.owner.scope)
		allowed, version := t.actions().Compact, t.owner.compact
		if r.action == "instructions" {
			allowed, version = t.actions().CompactInstructions, t.owner.customCompact
		}
		busySameTarget := err != nil && err.Code == proto.CodeBusy &&
			t.writableOwner() && (t.snapshot.Meta.Compacting || t.snapshot.Meta.Busy)
		return !sameOwner || r.version != version || (!allowed && !busySameTarget)
	case proto.MethodSessionFork:
		return wrongOwner || !t.actions().Fork || !t.forking || r.version != t.forkVersion
	}
	return false
}
