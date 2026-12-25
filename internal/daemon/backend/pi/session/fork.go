package session

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Fork is a separately persisted native v3 session, never a mutation of its
// source.
type Fork struct {
	ID, Path, Name, Cwd string
	Origin              Header
}

// ForkPreview is derived from the same active-branch prefix used for persistence.
// PreviewFork performs no filesystem operations.
type ForkPreview struct {
	Prefix                                     []json.RawMessage
	LeafID, NextUserID, Text, Reply, Timestamp string
	Turn, ExcludedTurns                        int
	ReplyCompleted                             bool
}

func PreviewFork(selected string, snapshot json.RawMessage) (ForkPreview, error) {
	var out ForkPreview
	var data struct {
		Entries []json.RawMessage `json:"entries"`
		LeafID  string            `json:"leafId"`
	}
	if err := json.Unmarshal(snapshot, &data); err != nil {
		return out, err
	}
	type entry struct {
		ID, Type, Timestamp, Summary string
		ParentID                     *string
		ParentToolCallID             string
		Message                      message
		raw                          json.RawMessage
	}
	entries := make(map[string]entry, len(data.Entries))
	for _, r := range data.Entries {
		var e entry
		if err := json.Unmarshal(r, &e); err != nil {
			return out, err
		}
		if _, dup := entries[e.ID]; e.ID == "" || e.Type == "session" || dup {
			return out, errors.New("invalid fork snapshot entry")
		}
		e.Message.inheritOwner(e.ParentToolCallID)
		e.raw = r
		entries[e.ID] = e
	}
	var branch []string
	seen := map[string]bool{}
	for id := data.LeafID; id != ""; {
		e, ok := entries[id]
		if !ok || seen[id] {
			return out, errors.New("fork snapshot has a broken branch")
		}
		seen[id] = true
		branch = append(branch, id)
		id = ""
		if e.ParentID != nil {
			id = *e.ParentID
		}
	}
	slices.Reverse(branch)
	index := slices.Index(branch, selected)
	if index < 0 || entries[selected].Type != "message" || !entries[selected].Message.topLevelUser() {
		return out, errors.New("selected user message is no longer on the active branch")
	}
	out.Text, out.Timestamp = userText(entries[selected].Message.Content), entries[selected].Timestamp
	end := len(branch)
	for i, id := range branch {
		e := entries[id]
		if e.Type == "message" && e.Message.topLevelUser() {
			if i <= index {
				out.Turn++
			} else {
				out.ExcludedTurns++
				if end == len(branch) {
					end, out.NextUserID = i, id
				}
			}
		}
	}
	pendingTools := map[string]bool{}
	invalidToolCall := false
	for i, id := range branch[:end] {
		e := entries[id]
		out.Prefix = append(out.Prefix, e.raw)
		out.LeafID = id
		// Child messages remain in the native prefix,
		// but cannot supply a reply or resolve a parent's pending tool.
		if i <= index || e.Type != "message" || e.Message.ParentToolCallID != "" {
			continue
		}
		switch m := e.Message; m.Role {
		case "assistant":
			content := blocks(m.Content)
			out.Reply = cmp.Or(blockText(content), out.Reply)
			for _, block := range content {
				if block.Type == "toolCall" {
					invalidToolCall = invalidToolCall || block.ID == "" || pendingTools[block.ID]
					pendingTools[block.ID] = true
				}
			}
			out.ReplyCompleted = (m.StopReason == "stop" || m.StopReason == "length") && len(pendingTools) == 0 && !invalidToolCall
		case "toolResult":
			delete(pendingTools, m.ToolCallID)
			out.ReplyCompleted = false // A final assistant reply must follow tools.
		}
	}
	return out, nil
}

// ForkPlan owns the validated prefix. No writable raw messages or metadata
// from its review are accepted as persistence input. The parser owns its bytes
// (including when the caller reuses its RPC buffer after PrepareFork returns).
type ForkPlan struct {
	selected string
	preview  ForkPreview
}

func PrepareFork(selected string, snapshot json.RawMessage) (*ForkPlan, error) {
	preview, err := PreviewFork(selected, snapshot)
	if err != nil {
		return nil, err
	}
	return &ForkPlan{selected, preview}, nil
}

// Review exposes checkpoint/turn metadata, not the writable prefix bytes.
func (p *ForkPlan) Review() ForkPreview {
	v := p.preview
	v.Prefix = nil
	return v
}

// create copies the active branch through the selected user entry's reply,
// stopping before the next user message. The plan's snapshot comes from
// get_entries, not the file's last leaf (which may differ after in-memory tree
// navigation). Errors returned before creating the child file wrap ErrForkNotWritten.
func (p *ForkPlan) create(ctx context.Context, source, sourceID, cwd, name string) (Fork, error) {
	var out Fork
	preWrite := func(err error) error { return errors.Join(ErrForkNotWritten, err) }
	if err := ctx.Err(); err != nil {
		return out, preWrite(err)
	}
	if p == nil || p.selected == "" || len(p.preview.Prefix) == 0 {
		return out, preWrite(errors.New("missing validated fork plan"))
	}
	if _, err := regularSessionPath(source); err != nil {
		return out, preWrite(err)
	}
	f, err := os.Open(source)
	if err != nil {
		return out, preWrite(err)
	}
	header, readErr := readRecord(bufio.NewReader(f))
	_ = f.Close()
	if readErr != nil {
		return out, preWrite(readErr)
	}
	var original struct {
		Type, ID string
		Version  int
	}
	if json.Unmarshal(header, &original) != nil || original.Type != "session" || original.Version != 3 || original.ID != sourceID {
		return out, preWrite(errors.Join(driver.ErrHistory, errors.New("fork source identity changed or is not a native v3 session")))
	}
	preview := &p.preview
	var uuid [16]byte
	if _, err := rand.Read(uuid[:]); err != nil {
		return out, preWrite(err)
	}
	uuid[6], uuid[8] = uuid[6]&0x0f|0x40, uuid[8]&0x3f|0x80
	out.ID = fmt.Sprintf("%x-%x-%x-%x-%x", uuid[:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:])
	out.Cwd, out.Name = cwd, name
	now := time.Now().UTC()
	out.Path = filepath.Join(filepath.Dir(source), now.Format("2006-01-02T15-04-05-000Z")+"_"+out.ID+".jsonl")
	provenance := &ForkProvenance{Version: 1, SourceID: sourceID, UserEntryID: p.selected, CutoffEntryID: preview.LeafID, Turn: preview.Turn}
	out.Origin = Header{Type: "session", ID: out.ID, Cwd: cwd, ParentSession: source, Fork: provenance}
	header, err = json.Marshal(map[string]any{"type": "session", "version": 3, "id": out.ID, "timestamp": now.Format(time.RFC3339Nano), "cwd": cwd, "parentSession": source, "moguFork": provenance})
	if err != nil {
		return out, preWrite(err)
	}
	parent := preview.LeafID
	// A final native session_info overrides inherited names without modifying
	// copied entries, labels, compaction references or extension metadata.
	nameID := "fork-" + out.ID
	nameEntry, _ := json.Marshal(map[string]any{"type": "session_info", "id": nameID, "parentId": parent, "timestamp": now.Format(time.RFC3339Nano), "name": name})
	if err := ctx.Err(); err != nil {
		return out, preWrite(err)
	}
	file, err := os.OpenFile(out.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return out, preWrite(err)
	}
	complete := false
	defer func() {
		_ = file.Close()
		if !complete {
			_ = os.Remove(out.Path)
		}
	}()
	writer := bufio.NewWriter(file)
	writeLine := func(line []byte) error {
		if _, err := writer.Write(line); err != nil {
			return err
		}
		return writer.WriteByte('\n')
	}
	if err = writeLine(header); err != nil {
		return out, err
	}
	var compact bytes.Buffer
	for _, r := range preview.Prefix {
		// A pretty-printed RPC response may contain multiline records. Native
		// JSONL requires one physical line, but common records need no copying.
		if bytes.ContainsAny(r, "\r\n") {
			compact.Reset()
			if err = json.Compact(&compact, r); err != nil {
				return out, err
			}
			r = compact.Bytes()
		}
		if err = writeLine(r); err != nil {
			return out, err
		}
	}
	if err = writeLine(nameEntry); err != nil {
		return out, err
	}
	if err = writer.Flush(); err != nil {
		return out, err
	}
	if err = file.Close(); err != nil {
		return out, err
	}
	complete = true
	return out, nil
}
