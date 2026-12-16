package session

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensionapi"
)

// Leaf is the native entry cursor, never a display alias or a live-N ID.
func (s *State) Leaf() string { return s.leaf }

func owner(r record) string {
	if r.entryID != "" {
		return r.entryID
	}
	if r.summary != "" {
		return r.id
	}
	return ""
}

// ItemsAfter returns the current display suffix, including unpersisted live
// blocks, with segment-local message ordinals. The empty boundary is root.
// Only stable entry IDs may select a boundary. Never slice by screen rows:
// tools are merged, and a single message may own several display blocks.
func (s *State) ItemsAfter(after string) ([]Item, int, error) {
	if after == "" {
		return slices.Clone(s.Items), s.MessageCount, nil
	}
	if s.entriesCache == nil || !s.entriesCache.pathIDs[after] {
		return nil, 0, driver.ErrHistory
	}
	keep := map[string]bool{}
	for _, e := range s.entriesCache.path {
		if e.ID == after {
			break
		}
		keep[e.ID] = true
	}
	cut := len(s.records)
	for cut > 0 && keep[owner(s.records[cut-1])] {
		cut--
	}
	sub := *s
	sub.records = slices.Clone(s.records[cut:])
	sub.live = slices.Clone(s.live)
	sub.toolIDs = nil
	sub.tools = nil
	if len(s.tools) > 0 {
		sub.tools = make(map[string]toolState)
		for _, records := range [][]record{sub.records, sub.live} {
			for _, r := range records {
				if r.msg.Role != "assistant" {
					continue
				}
				for _, b := range r.project().blocks {
					if b.tool {
						if overlay, ok := s.tools[b.item.ToolID]; ok {
							sub.tools[b.item.ToolID] = overlay
						}
					}
				}
			}
		}
	}
	// A completed or streaming tool overlay from the prefix must not be
	// re-appended as an orphan. Keep a suffix-owned call/result and any truly
	// unbound live tools (start before the assistant message).
	// project appends these unbound overlays last, with no native ordinal.
	// Looking only at that tail avoids visiting the sealed prefix per delta.
	for i := len(s.Items) - 1; i >= 0 && s.Items[i].MessageIndex == 0; i-- {
		id := s.Items[i].ToolID
		if overlay, ok := s.tools[id]; ok {
			sub.toolIDs = append(sub.toolIDs, id)
			sub.tools[id] = overlay
		}
	}
	slices.Reverse(sub.toolIDs)
	sub.project()
	return sub.Items, sub.MessageCount, nil
}

// ProjectedSpan keeps display data separate from plaintext handoff records.
// ItemEntries gives the stable native owner at each display index; a merged
// tool is owned by its last result in this interval, not by its array offset.
type ProjectedSpan struct {
	// Display metadata for a verified branch tip. Never use as transfer evidence.
	Name         string
	Model        ModelInfo
	Thinking     string
	Err          error // non-nil only for an unavailable interval of a TimelinePreparation
	History      driver.History
	Items        []Item
	ItemEntries  []string
	MessageCount int
	RouteContext *RouteContext `json:"-"`

	// Only a verified whole-route projection can attest a native leaf
	// beyond the last public record. Never carry this grant in History.
	nonMessageBase *RouteContext
	proofOnly      *RouteContext
}

// RoutePrefix preserves the authenticated cursor even when the optional
// replay could not retain measurements for the whole branch.
func (s ProjectedSpan) RoutePrefix() *RouteContext {
	if s.RouteContext != nil {
		return s.RouteContext
	}
	return s.proofOnly
}

// VerifiedNonMessageLeaf binds a display-only cursor to this exact read's
// prefix and branch. A missing public record alone is not proof of a leaf.
func (p SnapshotPreparation) VerifiedNonMessageLeaf(key driver.NativeKey, row ProjectedSpan) bool {
	r := row.RoutePrefix()
	return row.Err == nil && row.nonMessageBase != nil && row.nonMessageBase == p.wholeRoute &&
		r != nil && r.key == key && r.through == row.History.Through && r.fingerprint == row.History.Fingerprint
}

// Histories extracts plaintext only when every requested interval was
// verified. Rich projections may carry gaps for display-only callers.
func Histories(rows []ProjectedSpan, err error) ([]driver.History, error) {
	if err != nil {
		return nil, err
	}
	out := make([]driver.History, len(rows))
	for i := range rows {
		if rows[i].Err != nil {
			return nil, rows[i].Err
		}
		out[i] = rows[i].History
	}
	return out, nil
}

// SpanOptions separates cheap handoff reads from rich display preparation.
// NewProjection must return a fresh projector per span, never the live one.
type SpanOptions struct {
	Rich          bool
	NewProjection func() extensionapi.SessionProjection
	Verify        func(string, []byte) error
}

func headerDigest(h Header) [sha256.Size]byte {
	identity, _ := json.Marshal([2]string{h.ID, h.Cwd})
	return sha256.Sum256(identity)
}

// RootFingerprint is the empty ancestor chain for this authenticated header.
func RootFingerprint(h Header) string {
	head := headerDigest(h)
	sum := sha256.Sum256(head[:])
	return hex.EncodeToString(sum[:])
}

// Pi 1.10 can prepend prompt-section and tool patches to a user turn.
// Only inspect the extra fields on leading system messages, not on every
// message (which may contain large tool outputs or images).
func systemSetup(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || string(fields["content"]) != `""` {
		return false
	}
	patch := false
	for key, value := range fields {
		switch key {
		case "role", "content", "timestamp":
		case "sections":
			var sections map[string]json.RawMessage
			if json.Unmarshal(value, &sections) != nil || len(sections) == 0 {
				return false
			}
			patch = true
		case "toolsAdded", "toolsRemoved":
			var tools []struct{ Name string }
			if json.Unmarshal(value, &tools) != nil || len(tools) == 0 {
				return false
			}
			for _, tool := range tools {
				if strings.TrimSpace(tool.Name) == "" {
					return false
				}
			}
			patch = true
		default:
			return false
		}
	}
	return patch
}

// A tool result, custom entry or compaction can also produce zero Records.
func setupEntry(e entry, role string) bool {
	if e.Data != nil || e.Summary != "" || e.CustomType != "" {
		return false
	}
	if e.Message != nil {
		return e.Type == "message" && role == "system" && systemSetup(e.Message)
	}
	nonempty := func(raw json.RawMessage) bool {
		var s string
		return json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != ""
	}
	switch e.Type {
	case "model_change":
		return nonempty(e.Provider) && nonempty(e.ModelID)
	case "thinking_level_change":
		return nonempty(e.ThinkingLevel)
	}
	return false
}

// PrepareSpans consumes header-stripped native JSONL once. The caller owns
// authentication of its open descriptor/header and a final version check.
// Verify, if supplied, authenticates individual raw entries against live RPC.
func (p SnapshotPreparation) PrepareSpans(ctx context.Context, header Header, path string, body io.Reader, spans []driver.Span, opt SpanOptions) ([]ProjectedSpan, error) {
	if header.Type != "session" || header.ID == "" || (p.base.ID != "" && header.ID != p.base.ID) || (p.base.File != "" && p.base.File != path) {
		return nil, driver.ErrHistory
	}
	headerSum := headerDigest(header)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, nil
	}
	grant := p.wholeRoute
	if grant != nil && (!opt.Rich || len(spans) != 1 || header.ID != grant.key.ID || spans[0].After != grant.through) {
		grant = nil
	}
	var budget contextBudget
	reader := bufio.NewReaderSize(body, 32<<10)
	var raw []byte
	var readErr error
	var entries []entry
	var sums [][sha256.Size]byte
	leaf := ""
	for !errors.Is(readErr, io.EOF) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, readErr = readLine(reader, raw[:0], recordLimit, false)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, errors.Join(driver.ErrHistory, readErr)
		}
		raw = bytes.TrimSuffix(raw, []byte{'\r'}) // Match ScanLines for range fingerprints.
		if len(raw) == 0 {
			continue
		}
		var e entry
		if json.Unmarshal(raw, &e) != nil || e.Type == "session" || e.ID == "" {
			return nil, driver.ErrHistory
		}
		if opt.Verify != nil {
			if err := opt.Verify(e.ID, raw); err != nil {
				return nil, err
			}
		}
		if grant != nil {
			budget.capture(&e, raw)
		}
		entries = append(entries, e)
		sums = append(sums, sha256.Sum256(raw))
		leaf = e.ID
	}
	idx, err := entryIndex(entries)
	if err != nil {
		return nil, errors.Join(driver.ErrHistory, err)
	}
	memo := map[string]cachedMessage{}
	project := func(span driver.Span) (ProjectedSpan, error) {
		if err := ctx.Err(); err != nil {
			return ProjectedSpan{}, err
		}
		end := span.Through
		if end == "" {
			if span.Fingerprint != "" {
				return ProjectedSpan{}, driver.ErrHistory
			}
			end = leaf
		}
		var next State
		route, shared := grant, memo
		if route != nil {
			shared = nil // measure the displayed messages during their normal decode
		}
		tree, err := next.snapshotFromIndex(entries, end, idx, shared, span.After, opt.Rich)
		if err != nil {
			return ProjectedSpan{}, errors.Join(driver.ErrHistory, err)
		}
		if span.After != "" && !tree.pathIDs[span.After] {
			return ProjectedSpan{}, driver.ErrHistory
		}
		result := ProjectedSpan{History: driver.History{Through: end}}
		hash := sha256.New()
		hash.Write(headerSum[:])
		include := span.After == ""
		// A live, supposedly fresh target must not hide a second branch.
		// Bounded cold reads may legitimately have later entries on disk.
		leading := span.After != "" || opt.Verify == nil || len(tree.path) == len(entries)
		suffixEnd := len(tree.path)
		for i, e := range slices.Backward(tree.path) {
			if err := ctx.Err(); err != nil {
				return ProjectedSpan{}, err
			}
			if include && leading {
				leading = setupEntry(entries[idx[e.ID]], tree.messages[e.ID].message.Role)
				if leading {
					s := &result.History.Settings
					if s.Last == "" {
						s.After, s.BaseFingerprint = span.After, hex.EncodeToString(hash.Sum(nil))
					}
					s.Last = e.ID
				}
			}
			if e.Type == "compaction" {
				result.History.Compacted = true
			}
			hash.Write(sums[idx[e.ID]][:])
			if include {
				m := tree.messages[e.ID].message
				if e.Type == "message" && (m.Role == "user" || m.Role == "assistant") {
					var text strings.Builder
					for _, b := range m.contentBlocks() {
						if b.Type == "text" {
							text.WriteString(b.Text)
						}
					}
					r := driver.Record{ID: e.ID, Role: m.Role, Text: text.String()}
					if e.ParentID != nil {
						r.Parent = *e.ParentID
					}
					result.History.Records = append(result.History.Records, r)
				}
			}
			if e.ID == span.After {
				// The ID alone cannot authenticate the previously displayed branch.
				if route != nil && route.fingerprint != hex.EncodeToString(hash.Sum(nil)) {
					route = nil
				}
				include = true
				suffixEnd = i
			}
		}
		result.History.Fingerprint = hex.EncodeToString(hash.Sum(nil))
		if span.Fingerprint != "" && span.Fingerprint != result.History.Fingerprint {
			return ProjectedSpan{}, driver.ErrHistory
		}
		if opt.Rich { // A sealed preview never inherits transient tools or mutable live payloads.
			if opt.NewProjection != nil {
				next.SetExtensionProjection(opt.NewProjection())
			}
			for _, r := range p.base.records {
				if r.entryID != "" {
					next.records = append(next.records, record{id: r.id, entryID: r.entryID})
				}
			}
			if span.Through == "" {
				meta := preparePreviewMetadata(tree.path, tree)
				result.Model, result.Thinking = meta.model, meta.thinking
			}
			if route != nil {
				result.RouteContext = tree.routeContext(entries, idx, route, result.History)
				if result.RouteContext == nil && end != "" {
					result.proofOnly = &RouteContext{key: route.key, through: end, fingerprint: result.History.Fingerprint}
				}
				if suffixEnd > 0 {
					tip := entries[idx[end]]
					if tip.Type != "" && tip.Type != "message" && tip.Message == nil {
						result.nonMessageBase = route
					}
				}
			}
			// The authenticated path is already leaf-first.
			tree.path = tree.path[:suffixEnd]
			next.loadParsedEntries(tree)
			if span.Through == "" {
				result.Name = driver.DisplayTitle(next.Name, "").Name
			}
			result.Items, result.MessageCount = next.Items, next.MessageCount
			ord := []string{""}
			for _, r := range next.records {
				if r.project().visible {
					ord = append(ord, owner(r))
				}
			}
			for _, item := range result.Items {
				result.ItemEntries = append(result.ItemEntries, ord[item.MessageIndex])
			}
		}
		return result, nil
	}
	out := make([]ProjectedSpan, len(spans))
	for i, span := range spans {
		v, err := project(span)
		if err != nil {
			if !p.intervalGaps || !errors.Is(err, driver.ErrHistory) {
				return nil, err
			}
			v = ProjectedSpan{Err: driver.ErrHistory}
		}
		out[i] = v
	}
	return out, nil
}

// PrepareFileSpans prepares rich read-only intervals from one trusted local
// path. Daemon callers with a NativeKey should use Pi.ReadProjectedSpans for
// its additional rooted-path and persistent inode checks.
func (p SnapshotPreparation) PrepareFileSpans(ctx context.Context, path string, spans []driver.Span) (Header, []ProjectedSpan, error) {
	if err := ctx.Err(); err != nil {
		return Header{}, nil, err
	}
	h, f, r, info, err := openPreview(path)
	if err != nil {
		return Header{}, nil, err
	}
	defer f.Close()
	rows, err := p.PrepareSpans(ctx, h, path, r, spans, SpanOptions{Rich: true})
	if err != nil {
		return h, nil, err
	}
	if err := checkSessionFileVersion(path, info); err != nil {
		return h, nil, err
	}
	return h, rows, nil
}
