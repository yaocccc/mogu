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
	retiredCommands                           map[string]bool
	scope                                     ownerScope
	actions                                   proto.SessionActions
	commands, dequeue, compact, customCompact uint64
}

func (m *Model) syncOwner(t *tab) tea.Cmd {
	s := &t.snapshot.Meta
	o := &t.owner
	scope := ownerScope{t.session, s.LogicalID, s.Source, *t.actionTarget()}
	a := t.actions()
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
	if changed || old.Compact != a.Compact {
		o.compact++
	}
	if changed || old.CompactInstructions != a.CompactInstructions {
		o.customCompact++
	}
	if (changed || !a.Fork) && (old.Fork || t.forking) {
		t.forking = false
		t.forkVersion++
		if t == m.cur {
			m.dropModals(func(p *popup) bool { return p.tag == "fork" })
		}
	}
	if !a.WorkerTranscript && t == m.cur {
		if p := m.namedPane(); p != nil && (!p.named.reconnect || t.ready) {
			p.named.allowRecording, p.named.recording = false, nil
			if p != &m.inspector {
				m.pauseChildReads()
				m.inspector = *p
			}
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
	return t.staleActionResult(r, false)
}

func (t *tab) staleActionResult(r request, success bool) bool {
	wrongOwner := t == nil || t.id != r.tab || t.epoch != r.epoch
	switch r.method {
	case proto.MethodSessionCommands:
		return wrongOwner || !t.actions().Commands || r.version != t.owner.commands
	case proto.MethodSessionDequeue:
		return wrongOwner || r.version != t.owner.dequeue || !success && !t.actions().Dequeue
	case proto.MethodSessionCompact:
		if r.action == "instructions" {
			return wrongOwner || !t.actions().CompactInstructions || r.version != t.owner.customCompact
		}
		return wrongOwner || !t.actions().Compact || r.version != t.owner.compact
	case proto.MethodSessionFork:
		return wrongOwner || !t.actions().Fork || !t.forking || r.version != t.forkVersion
	}
	return false
}
