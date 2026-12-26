package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// turnUsers is presentation state for one writer's current turn. History
// can precede an ACK, even after the root operation has settled.
type turnUsers struct {
	initial     string // consumed once by a correlated unkeyed start
	base        int    // stable prefix before dispatch
	turn        string
	ops         []string
	byID        map[string]string
	waitHistory bool
}

func (u *turnUsers) dispatch(w driver.TurnUserProvider, op catalog.Operation, stable int) {
	if op.Intent == "next" {
		*u = turnUsers{initial: op.ID, base: stable}
	} else if u.turn != "" {
		n := len(w.UserCursors(u.turn))
		if n > len(u.ops) {
			u.turn = "" // a pre-existing extra row cannot belong to this write
		} else if n < len(u.ops) {
			// A later notification could fill a missing earlier slot.
			u.waitHistory = true
		}
	}
}

func (u *turnUsers) refresh(w driver.TurnUserProvider, turn string, stable bool) {
	if turn == "" || turn != u.turn {
		return
	}
	if stable {
		u.waitHistory = false
	}
	if u.waitHistory || len(u.byID) == len(u.ops) {
		return
	}
	ids := w.UserCursors(turn)
	if len(ids) != len(u.ops) {
		return // one side may still be ahead
	}
	// A cursor covers started, completed and durable rows. Never slide
	// a known association to another slot during history replacement.
	next := make(map[string]string, len(ids))
	for i, id := range ids {
		if id == "" || next[id] != "" || i < len(u.byID) && u.byID[id] != u.ops[i] {
			return
		}
		next[id] = u.ops[i]
	}
	u.byID = next
}

func (h *handle) acceptTurnUser(op catalog.Operation, turn string) {
	r := &h.routes
	u := &r.users
	if op.Intent == "next" && op.ID == u.initial {
		u.turn = turn
	}
	if turn != u.turn || len(u.ops) >= streamRows {
		return
	}
	u.ops = append(u.ops, op.ID)
	u.refresh(r.writer, turn, false)
	// replayDisplay handles provisional rows. An earlier history read
	// may already have replaced them, requiring a metadata-only patch.
	for i := u.base; i < r.stableN; i++ {
		v := h.state.Items[i]
		if id := u.byID[v.ID]; id != "" && v.Role == "user" && v.OperationID == "" {
			h.cloneStreamItems()
			h.state.Items[i].OperationID = id
		}
	}
}
