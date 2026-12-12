package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"
)

// Wall times are optional evidence. A missing/unsupported timestamp is not
// file corruption and must not change the legacy unfinished-run guard.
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
	Timestamp        nativeMillis
	nearestUser      nativeMillis // derived from the active parent chain, never decoded
}

func (m *inspectionMessage) UnmarshalJSON(raw []byte) error {
	// Match RawMessage's last-key semantics: a repeated message field replaces
	// the previous object, rather than inheriting its role or stop reason.
	type fields inspectionMessage
	var value fields
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*m = inspectionMessage(value)
	return nil
}

// UnfinishedFile examines only the persisted branch. It cannot distinguish a
// running agent from an interrupted run, or observe unpersisted tree navigation.
// Errors are deliberately not interpreted as a completed conversation.
func UnfinishedFile(path string) (bool, error) {
	msg, err := inspectBranchTail(path, false)
	if err != nil {
		return false, err
	}
	switch msg.Role {
	case "user", "toolResult":
		return true, nil
	case "assistant":
		switch msg.StopReason {
		case "stop", "length", "error", "aborted":
		default:
			return true, nil
		}
	}
	return false, nil
}

// BranchTail requires an identified session header and validates the complete
// active parent chain, including records preceding the final message.
func BranchTail(path string) (role, stop string, err error) {
	msg, err := inspectBranchTail(path, true)
	return msg.Role, msg.StopReason, err
}

// TimedBranchTail returns native wall-clock evidence, never file mtime.
func TimedBranchTail(r io.Reader) (role, stop string, ms int64, err error) {
	role, stop, ms, _, err = TimedBranchEvidence(r)
	return
}

// TimedBranchEvidence also returns the timestamp of the nearest user message
// on this branch. A missing timestamp is not evidence for an earlier user.
func TimedBranchEvidence(r io.Reader) (role, stop string, terminalMS, userMS int64, err error) {
	msg, err := inspectBranchReader(r, "session", true)
	return msg.Role, msg.StopReason, int64(msg.Timestamp), int64(msg.nearestUser), err
}

func inspectBranchTail(path string, strict bool) (tail inspectionMessage, err error) {
	f, err := os.Open(path)
	if err != nil {
		return tail, err
	}
	defer f.Close()
	return inspectBranchReader(f, path, strict)
}
func inspectBranchReader(src io.Reader, path string, strict bool) (tail inspectionMessage, err error) {
	const limit = 64 * 1024 * 1024
	limited := &io.LimitedReader{R: src, N: limit + 1}
	reader := bufio.NewReaderSize(limited, 64*1024)
	// Sending needs branch topology and completion status, not message bodies,
	// tool projections, hashes or display items. Retain only these small fields.
	type inspectionEntry struct {
		Type, ID  string
		Timestamp nativeMillis
		ParentID  *string `json:"parentId"`
		Message   inspectionMessage
	}
	index := map[string]inspectionEntry{}
	leaf := ""
	header := false
	for line := 1; ; line++ {
		raw, readErr := readRecord(reader)
		if limited.N == 0 {
			return tail, fmt.Errorf("session exceeds 64 MiB inspection limit")
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return tail, readErr
		}
		if raw = bytes.TrimSpace(raw); len(raw) > 0 {
			var e inspectionEntry
			// Unlike rendering, a send guard must reject an incomplete final
			// record: a writer may be appending a new, unfinished turn.
			if err := json.Unmarshal(raw, &e); err != nil {
				return tail, fmt.Errorf("%s:%d: %w", path, line, err)
			}
			if strict {
				if !header {
					if e.Type != "session" || e.ID == "" {
						return tail, errors.New("session header mismatch")
					}
					header = true
				} else if e.Type == "session" || e.Type == "" || e.ID == "" || (e.Type == "message" && e.Message.Role == "") {
					return tail, errors.New("invalid session record")
				}
			}
			if e.Type != "session" && e.ID != "" {
				if _, exists := index[e.ID]; exists {
					return tail, fmt.Errorf("duplicate session entry %s", e.ID)
				}
				index[e.ID], leaf = e, e.ID
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if strict && !header {
		return tail, errors.New("missing session header")
	}
	seen := map[string]bool{}
	foundUser := false
	for leaf != "" {
		if seen[leaf] {
			return tail, fmt.Errorf("cycle in session parent chain at %s", leaf)
		}
		seen[leaf] = true
		e, ok := index[leaf]
		if !ok {
			return tail, fmt.Errorf("missing session entry %s", leaf)
		}
		if e.Timestamp > 0 {
			e.Message.Timestamp = e.Timestamp
		}
		if tail.Role == "" && e.Type == "message" {
			if strict || e.Message.Role == "user" || e.Message.Role == "toolResult" || e.Message.Role == "assistant" {
				tail = e.Message
			}
		}
		if !foundUser && e.Type == "message" && e.Message.Role == "user" {
			tail.nearestUser, foundUser = e.Message.Timestamp, true
		}
		// Validate the whole branch even after finding a terminal message.
		leaf = ""
		if e.ParentID != nil {
			leaf = *e.ParentID
		}
	}
	return tail, nil
}
