package native

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// ForkPoint resolves even multipart or steered inputs. The visible number
// counts user messages, but the native boundary is the entire enclosing turn.
func (h *Thread) ForkPoint(entry string) (string, int, error) {
	pos := h.positions[entry]
	if pos == 0 || h.rows[pos-1].record.Role != "user" {
		return "", 0, driver.ErrNotFound
	}
	for _, id := range h.order {
		t := h.turns[id]
		if t.end < pos {
			continue
		}
		if t.status == driver.TurnInProgress {
			return "", 0, driver.ErrForkBusyTurn
		}
		if t.status != driver.TurnCompleted || t.errored {
			return "", 0, driver.ErrForkIncompleteReply
		}
		n := 0
		for _, row := range h.rows[:pos] {
			if row.record.Role == "user" {
				n++
			}
		}
		return id, n, nil
	}
	return "", 0, driver.ErrHistory
}

// CoversTurn checks the authenticated prefix the user saw before the
// selection. A later append need not invalidate an earlier completed turn.
func (h *Thread) CoversTurn(id string, span driver.Span) bool {
	last := h.positions[span.Through]
	turn, ok := h.turns[id]
	return ok && last > 0 && span.After == "" && turn.end <= last &&
		h.rows[last-1].fingerprint == span.Fingerprint
}

// CopiedUsers follows MatchesFork, which verifies the common turn IDs
// and boundaries. Do not translate a regenerated or reordered user item.
func (h *Thread) CopiedUsers(child *Thread, tracked map[string]bool) []string {
	var ids []string
	for cursor := range tracked {
		if pos := h.positions[cursor]; pos > 0 && pos <= len(child.rows) {
			a, b := h.rows[pos-1], child.rows[pos-1]
			if a.itemID != "" && a.itemID == b.itemID {
				ids = append(ids, b.record.ID)
			}
		}
	}
	return ids
}

// MatchesFork rejects a server that silently ignored lastTurnId. Cursors
// and branch fingerprints differ by construction across thread identities.
func (h *Thread) MatchesFork(child *Thread, through string) bool {
	n := len(child.order)
	if n == 0 || n > len(h.order) || child.LastTurn() != through || !slices.Equal(h.order[:n], child.order) {
		return false
	}
	for _, id := range child.order {
		a, b := h.turns[id], child.turns[id]
		if a.status != b.status || a.end != b.end || a.errored != b.errored {
			return false
		}
	}
	for i := range child.rows {
		a, b := h.rows[i].record, child.rows[i].record
		if a.Role != b.Role || a.Text != b.Text {
			return false
		}
	}
	return true
}
