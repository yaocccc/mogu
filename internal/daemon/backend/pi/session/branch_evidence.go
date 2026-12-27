package session

import (
	"encoding/json"
	"io"
	"slices"
)

// The terminal run must consume a prefix of the physical user records in
// the dispatch window. A skipped record could be an abandoned sibling or a
// previous run. A later off-branch user does not invalidate an earlier slot.
// Keep only candidate-sized metadata, never the user bodies.
type runWindow struct {
	after      int64
	limit      int
	verify     func(int, string) bool
	terminalID string
	physical   []string
	active     []string // reverse ancestry order
	stamps     []int64

	// Leading untimed users are blockers unless all are ancestors of a
	// confirmed pre-dispatch terminal on the selected branch.
	untimed, lastUntimed int
	historic             bool
}

// RunEvidence verifies present text in physical order during the strict scan.
// A mismatch vetoes a slot; only the active branch decides consumption.
func RunEvidence(r io.Reader, after int64, limit int, verify func(int, string) bool) (stop string, terminal int64, users []int64, err error) {
	w := runWindow{after: after, limit: limit, verify: verify}
	tail, err := inspectBranchReader(r, &w)
	slices.Reverse(w.active)
	n := len(w.active)
	if err != nil || w.untimed != 0 || n == 0 || n > len(w.physical) || !slices.Equal(w.active, w.physical[:n]) {
		return "", 0, nil, err
	}
	return tail.StopReason, int64(tail.Timestamp), w.stamps[:n], nil
}

func (m inspectionMessage) endsRun() bool {
	return m.Role == "assistant" && m.StopReason != "toolUse"
}

func (w *runWindow) record(line int, id string, msg inspectionMessage, raw []byte) {
	if w.terminalID != "" {
		return
	}
	i, stamp := len(w.physical), int64(msg.Timestamp)
	if msg.endsRun() && (i != 0 || stamp >= w.after) {
		w.terminalID = id
	}
	if msg.Role != "user" || i == w.limit || i == 0 && stamp > 0 && stamp < w.after {
		return
	}
	if i == 0 && stamp <= 0 {
		w.untimed++
		w.lastUntimed = line
		return
	}
	if stamp <= 0 || !w.checkText(i, raw) {
		w.limit = i // Never slide past a missing timestamp or mismatched input.
		return
	}
	w.physical = append(w.physical, id)
	w.stamps = append(w.stamps, stamp)
}

// Walk back only from the first physical terminal, through tool calls
// and results, to the preceding top-level assistant boundary.
func (w *runWindow) visit(line int, id string, msg inspectionMessage, tail bool) bool {
	if tail {
		return id == w.terminalID
	}
	if w.historic {
		// Count only records from the physical prefix. The strict ancestry
		// walk visits each at most once; an abandoned sibling stays a veto.
		if line <= w.lastUntimed && msg.Role == "user" && msg.Timestamp <= 0 {
			w.untimed--
		}
		return w.untimed != 0
	}
	if msg.endsRun() {
		if w.untimed != 0 && line > w.lastUntimed && msg.Timestamp > 0 && int64(msg.Timestamp) < w.after {
			switch msg.StopReason {
			case "stop", "length", "error", "aborted":
				w.historic = true
			}
		}
		return w.historic
	}
	if msg.Role == "user" {
		w.active = append(w.active, id)
	}
	return len(w.active) <= len(w.physical)
}

func (w *runWindow) checkText(i int, raw []byte) bool {
	// Decode only bounded potential matches. As in inspectionMessage, use
	// the last message object in its entirety, not merged duplicate fields.
	var entry struct{ Message json.RawMessage }
	var msg struct{ Content json.RawMessage }
	if len(raw) > 1<<20 || json.Unmarshal(raw, &entry) != nil || json.Unmarshal(entry.Message, &msg) != nil {
		return false
	}
	if msg.Content == nil {
		return true // Legacy records have only role and timestamp.
	}
	var text string
	if msg.Content[0] == '"' {
		if json.Unmarshal(msg.Content, &text) != nil {
			return false
		}
	} else {
		// Reject mixed or split content without allocating a slice of blocks.
		var parts [2]json.RawMessage
		var part struct{ Type, Text string }
		if json.Unmarshal(msg.Content, &parts) != nil || parts[1] != nil || json.Unmarshal(parts[0], &part) != nil || part.Type != "text" {
			return false
		}
		text = part.Text
	}
	return text != "" && w.verify(i, text)
}
