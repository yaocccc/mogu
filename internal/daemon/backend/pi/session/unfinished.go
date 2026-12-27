package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// Wall times are optional evidence. A missing/unsupported timestamp is not
// file corruption and must not change branch completion evidence.
type nativeMillis int64

func (m *nativeMillis) UnmarshalJSON(raw []byte) error {
	*m = 0
	if t, err := time.Parse(time.RFC3339Nano, string(bytes.Trim(raw, "\""))); err == nil {
		*m = nativeMillis(t.UnixMilli())
	} else if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		*m = nativeMillis(n)
	}
	return nil
}

type inspectionMessage struct {
	Role, StopReason string
	ParentToolCallID string
	Timestamp        nativeMillis
	nearestUser      nativeMillis // derived from the active parent chain, never decoded
}

func (m *inspectionMessage) UnmarshalJSON(raw []byte) error {
	// Match RawMessage's last-key semantics: a repeated message field replaces
	// the previous object, rather than inheriting its role or stop reason.
	type fields inspectionMessage
	*m = inspectionMessage{}
	return json.Unmarshal(raw, (*fields)(m))
}

// TimedBranchEvidence returns the terminal and nearest user timestamps
// on this branch. A missing timestamp is not evidence for an earlier user.
func TimedBranchEvidence(r io.Reader) (role, stop string, terminalMS, userMS int64, err error) {
	msg, err := inspectBranchReader(r, nil)
	return msg.Role, msg.StopReason, int64(msg.Timestamp), int64(msg.nearestUser), err
}

func inspectBranchReader(src io.Reader, run *runWindow) (tail inspectionMessage, err error) {
	const limit = 512 << 20
	limited := &io.LimitedReader{R: src, N: limit + 1}
	reader := bufio.NewReaderSize(limited, 64*1024)
	// Sending needs branch topology and completion status, not message bodies,
	// tool projections, hashes or display items. Retain only these small fields.
	type inspectionEntry struct {
		Type, ID         string
		Timestamp        nativeMillis
		ParentID         *string `json:"parentId"`
		ParentToolCallID string
		Message          inspectionMessage
		line             int // physical order for branch-run inspection
	}
	topLevel := func(e *inspectionEntry) bool {
		return e.Type == "message" && e.ParentToolCallID == "" && e.Message.ParentToolCallID == ""
	}
	index := map[string]*inspectionEntry{}
	leaf := ""
	header := false
	var raw []byte
	var readErr error
	for line := 1; !errors.Is(readErr, io.EOF); line++ {
		raw, readErr = readLine(reader, raw[:0], recordLimit, false)
		if limited.N == 0 {
			return tail, fmt.Errorf("session exceeds %d MiB inspection limit", limit>>20)
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return tail, readErr
		}
		if record := bytes.TrimSpace(raw); len(record) > 0 {
			var e inspectionEntry
			// Unlike rendering, a send guard must reject an incomplete final
			// record: a writer may be appending a new, unfinished turn.
			if err := json.Unmarshal(record, &e); err != nil {
				return tail, fmt.Errorf("session:%d: %w", line, err)
			}
			if !header {
				if e.Type != "session" || e.ID == "" {
					return tail, errors.New("session header mismatch")
				}
				header = true
				continue
			}
			if e.Type == "session" || e.Type == "" || e.ID == "" || (e.Type == "message" && e.Message.Role == "") {
				return tail, errors.New("invalid session record")
			}
			if _, exists := index[e.ID]; exists {
				return tail, fmt.Errorf("duplicate session entry %s", e.ID)
			}
			if e.Timestamp > 0 {
				e.Message.Timestamp = e.Timestamp
			}
			if run != nil && topLevel(&e) {
				e.line = line
				run.record(line, e.ID, e.Message, record)
			}
			index[e.ID], leaf = &e, e.ID
		}
	}
	if !header {
		return tail, errors.New("missing session header")
	}
	foundUser := false
	for leaf != "" {
		e, ok := index[leaf]
		if !ok {
			return tail, fmt.Errorf("missing session entry %s", leaf)
		}
		if e == nil {
			return tail, fmt.Errorf("cycle in session parent chain at %s", leaf)
		}
		index[leaf] = nil // Mark visited without a second map.
		if topLevel(e) {
			if run != nil && !run.visit(e.line, e.ID, e.Message, tail.Role == "") {
				run = nil // Stop collecting slots, not validating ancestry.
			}
			if tail.Role == "" {
				tail = e.Message
			}
			if !foundUser && e.Message.Role == "user" {
				tail.nearestUser, foundUser = e.Message.Timestamp, true
			}
		}
		// Validate the whole branch even after finding a terminal message.
		leaf = ""
		if e.ParentID != nil {
			leaf = *e.ParentID
		}
	}
	return tail, nil
}
