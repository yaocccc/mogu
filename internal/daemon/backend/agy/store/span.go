package store

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func hashBytes(h hash.Hash, b []byte) {
	var n [8]byte
	binary.LittleEndian.PutUint64(n[:], uint64(len(b)))
	_, _ = h.Write(n[:])
	_, _ = h.Write(b)
}

func hashInt64(h hash.Hash, v int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(v))
	_, _ = h.Write(b[:])
}

// ReadProjectedSpan reads one span from a single verified snapshot.
// Steps outside (After, Through] are never decoded into display items or read
// for sidecar images; user media within the span is resolved newest-first or
// deferred on demand when prep.DeferLargeItems > 0.
func (s *Store) ReadProjectedSpan(ctx context.Context, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	for attempt := range 2 {
		ps, err := s.readSpanOnce(ctx, key, span, true, prep.DeferLargeItems)
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return ps, err
		}
	}
	return session.ProjectedSpan{}, driver.ErrHistory
}

// ReadHistory reads disclosure-safe plaintext records for one span without
// decoding tool payloads, thinking text, or loading any sidecar images.
func (s *Store) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	for attempt := range 2 {
		ps, err := s.readSpanOnce(ctx, key, span, false, 0)
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return ps.History, err
		}
	}
	return driver.History{}, driver.ErrHistory
}

func (s *Store) readSpanOnce(ctx context.Context, key driver.NativeKey, sp driver.Span, rich bool, deferThreshold int) (session.ProjectedSpan, error) {
	db, cwd, summary, hasSummary, err := s.openVerifiedKey(ctx, key)
	if err != nil {
		return session.ProjectedSpan{}, err
	}

	var title string
	if rich && hasSummary && sp.Through == "" {
		title = driver.DisplayTitle(summary.title, summary.preview).Name
	}

	rows, err := db.QueryContext(ctx,
		`SELECT idx, step_type, status,
		        CASE WHEN step_type = 23 THEN NULL ELSE step_payload END,
		        error_details
		 FROM steps
		 WHERE step_type IN (14, 15, 23, 132)
		 ORDER BY idx ASC`)
	if err != nil {
		_ = db.Close()
		return session.ProjectedSpan{}, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}

	h := sha256.New()
	hashBytes(h, []byte("agy-history.v2"))
	hashBytes(h, []byte(key.Namespace))
	hashBytes(h, []byte(key.ID))
	var emptySum [sha256.Size]byte
	h.Sum(emptySum[:0])

	b := &spanBuilder{
		convID:     key.ID,
		rich:       rich,
		afterID:    sp.After,
		throughID:  sp.Through,
		inSpan:     sp.After == "",
		foundAfter: sp.After == "",
		h:          h,
	}
	if rich {
		b.calls = make(map[string]int)
		if sp.After != "" {
			b.preCalls = make(map[string]bool)
		}
	}

	totalBytes, stepCount := 0, 0
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			_ = rows.Close()
			_ = db.Close()
			return session.ProjectedSpan{}, err
		}
		stepCount++
		if stepCount > maxSteps {
			_ = rows.Close()
			_ = db.Close()
			return session.ProjectedSpan{}, fmt.Errorf("%w: step count limit exceeded", driver.ErrHistory)
		}
		var idx, stepType, status int64
		var payload, errDetails sql.RawBytes
		if err := rows.Scan(&idx, &stepType, &status, &payload, &errDetails); err != nil {
			_ = rows.Close()
			_ = db.Close()
			return session.ProjectedSpan{}, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		totalBytes += len(payload) + len(errDetails)
		if totalBytes > maxHistoryBytes {
			_ = rows.Close()
			_ = db.Close()
			return session.ProjectedSpan{}, fmt.Errorf("%w: history size limit exceeded", driver.ErrHistory)
		}
		if stepType == stepCompaction {
			if !b.pastThrough {
				hashInt64(h, idx)
				hashInt64(h, stepType)
				hashInt64(h, status)
				hashBytes(h, payload)
				hashBytes(h, errDetails)
			}
			b.compacted = true
			continue
		}
		if b.pastThrough {
			if rich && len(b.calls) > 0 && (stepType == stepTool || stepType == stepPlanner) {
				b.applyPastThroughToolUpdate(idx, stepType, status, payload, errDetails)
			}
			continue
		}
		hashInt64(h, idx)
		hashInt64(h, stepType)
		hashInt64(h, status)
		hashBytes(h, payload)
		hashBytes(h, errDetails)
		b.apply(idx, stepType, status, payload, errDetails)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		_ = db.Close()
		return session.ProjectedSpan{}, fmt.Errorf("%w: %v", driver.ErrHistory, rowsErr)
	}
	verifyErr := db.verify()
	_ = db.Close()
	if verifyErr != nil {
		return session.ProjectedSpan{}, verifyErr
	}

	if sp.After != "" && !b.foundAfter {
		return session.ProjectedSpan{}, driver.ErrHistory
	}
	if sp.Through != "" && !b.foundThrough {
		return session.ProjectedSpan{}, driver.ErrHistory
	}

	fp, through := hex.EncodeToString(emptySum[:]), ""
	if b.hasTargetRecord {
		through = b.targetThrough
		fp = hex.EncodeToString(b.targetSum[:])
	}
	if sp.Fingerprint != "" && (sp.Through == "" || sp.Fingerprint != fp) {
		return session.ProjectedSpan{}, driver.ErrHistory
	}

	var deferred map[string]session.DeferredItem
	if rich && len(b.pendingMedia) > 0 {
		deferred = s.resolveUserMedia(ctx, key.ID, b.pendingMedia, b.items, deferThreshold)
	}

	ps := session.ProjectedSpan{
		History: driver.History{
			Records:     b.records,
			Through:     through,
			Fingerprint: fp,
			CWD:         cwd,
			Compacted:   b.compacted,
		},
		Items:         b.items,
		ItemEntries:   b.entries,
		UpdatedItems:  b.updatedItems,
		MessageCount:  b.msgIdx,
		DeferredItems: deferred,
	}
	if rich && sp.Through == "" {
		ps.Name = title
	}
	return ps, nil
}

type spanBuilder struct {
	convID    string
	rich      bool
	afterID   string
	throughID string

	h               hash.Hash
	compacted       bool
	foundAfter      bool
	inSpan          bool
	foundThrough    bool
	pastThrough     bool
	lastRecordID    string
	hasTargetRecord bool
	targetThrough   string
	targetSum       [sha256.Size]byte
	msgIdx          int

	records      []driver.Record
	items        []session.Item
	entries      []string
	updatedItems []session.Item
	updatedIdx   map[string]int
	pendingMedia []pendingUserMedia
	preCalls     map[string]bool
	calls        map[string]int
}

func (b *spanBuilder) recordHash() {
	b.h.Sum(b.targetSum[:0])
}

func (b *spanBuilder) stepIsRecord(id string) bool {
	if b.foundThrough {
		b.pastThrough = true
		return false
	}
	b.lastRecordID = id

	if !b.foundAfter {
		if id == b.afterID {
			b.foundAfter = true
			if b.throughID == "" || b.throughID == id {
				b.hasTargetRecord = true
				b.targetThrough = id
				b.recordHash()
			}
			if b.throughID == id {
				b.foundThrough = true
			}
		}
		return false
	}

	// First record strictly after afterID opens the emitted span.
	if !b.inSpan {
		b.inSpan = true
	}
	if b.throughID == "" {
		b.hasTargetRecord = true
		b.targetThrough = id
		b.recordHash()
	} else if id == b.throughID {
		b.foundThrough = true
		b.hasTargetRecord = true
		b.targetThrough = id
		b.recordHash()
	}
	return true
}

func (b *spanBuilder) pushRecord(id, role, plainText string, item session.Item, media []mediaRef) {
	parent := b.lastRecordID
	if !b.stepIsRecord(id) {
		return
	}
	b.records = append(b.records, driver.Record{ID: id, Parent: parent, Role: role, Text: plainText})
	if !b.rich {
		return
	}
	b.msgIdx++
	item.MessageIndex = b.msgIdx
	if len(media) > 0 {
		b.pendingMedia = append(b.pendingMedia, pendingUserMedia{itemIdx: len(b.items), refs: media})
	}
	b.items = append(b.items, item)
	b.entries = append(b.entries, id)
}

func (b *spanBuilder) pushAux(item session.Item, entryID string) {
	if b.pastThrough {
		return
	}
	if b.hasTargetRecord {
		b.recordHash()
	}
	if !b.rich || !b.inSpan {
		return
	}
	if item.Role == "user" || item.Role == "assistant" {
		b.msgIdx++
		item.MessageIndex = b.msgIdx
	}
	b.items = append(b.items, item)
	b.entries = append(b.entries, entryID)
}

func rawUserStepText(body msg) string {
	text := body.text(2)
	if text == "" {
		var parts []string
		for _, part := range body.subs(3) {
			if t := part.text(1); t != "" {
				parts = append(parts, t)
			}
		}
		text = strings.Join(parts, "")
	}
	return text
}

func userStepText(p msg) string {
	body, _ := p.sub(19)
	return PromptText(rawUserStepText(body))
}

func hasUserStepText(body msg) bool {
	if raw, ok := body.bytes(2); ok && len(raw) > 0 && utf8.Valid(raw) {
		return hasNonEmptySanitized(raw, maxToolTextBytes, true)
	}
	var first []byte
	parts := 0
	for _, part := range body.subs(3) {
		if raw, ok := part.bytes(1); ok && len(raw) > 0 && utf8.Valid(raw) {
			parts++
			if parts == 1 {
				first = raw
			} else {
				// Multiple parts can split ANSI escapes or output truncation
				// boundaries; evaluate the exact concatenated projection.
				return strings.TrimSpace(PromptText(rawUserStepText(body))) != ""
			}
		}
	}
	if parts == 1 {
		return hasNonEmptySanitized(first, maxToolTextBytes, true)
	}
	return false
}

func rawPlannerAnswerBytes(body msg) []byte {
	if raw, ok := body.bytes(1); ok && len(raw) > 0 && utf8.Valid(raw) {
		return raw
	}
	if raw, ok := body.bytes(8); ok && len(raw) > 0 && utf8.Valid(raw) {
		return raw
	}
	return nil
}

func (b *spanBuilder) apply(idx, stepType, status int64, payload, errBytes []byte) {
	p := msg(payload)
	switch stepType {
	case stepUserInput:
		body, _ := p.sub(19)
		if !b.foundAfter || b.foundThrough {
			_, hasMedia := body.sub(9)
			if !hasMedia && !hasUserStepText(body) {
				return
			}
			b.stepIsRecord(fmt.Sprintf("step-%d", idx))
			return
		}
		var media []mediaRef
		hasMedia := false
		if b.rich {
			media = extractMediaRefs(b.convID, body)
			hasMedia = len(media) > 0
		} else {
			_, hasMedia = body.sub(9)
		}
		plainText := PromptText(rawUserStepText(body))
		if strings.TrimSpace(plainText) == "" && !hasMedia {
			return
		}
		id := fmt.Sprintf("step-%d", idx)
		b.pushRecord(id, "user", plainText, session.Item{
			ID:   id,
			Role: "user",
			Text: plainText,
		}, media)

	case stepPlanner:
		body, _ := p.sub(20)
		rawAns := rawPlannerAnswerBytes(body)
		if !b.rich {
			// Non-rich ReadHistory only needs answer records and exact hash progression.
			hasAns := false
			if len(rawAns) > 0 {
				if !b.foundAfter || b.foundThrough {
					if hasNonEmptySanitized(rawAns, maxToolTextBytes, false) {
						hasAns = true
						b.stepIsRecord(fmt.Sprintf("step-%d-text", idx))
					}
				} else if ans := Sanitize(string(rawAns), maxToolTextBytes); ans != "" {
					hasAns = true
					id := fmt.Sprintf("step-%d-text", idx)
					b.pushRecord(id, "assistant", ans, session.Item{}, nil)
				}
			}
			if b.pastThrough {
				return
			}
			if b.hasTargetRecord {
				if !hasAns {
					if rawThink, ok := body.bytes(3); ok && hasNonEmptySanitized(rawThink, maxToolTextBytes, false) {
						b.recordHash()
					}
				}
				for _, call := range body.subs(7) {
					if rawID, ok := call.bytes(1); ok && hasNonEmptySanitized(rawID, 256, true) {
						b.recordHash()
						break
					}
				}
			}
			return
		}

		// Rich mode: outside the emitted span, skip expensive Sanitize/SanitizeJSON
		// while still tracking record boundaries, hashes, and pre-span tool IDs.
		if !b.foundAfter {
			if len(rawAns) > 0 && hasNonEmptySanitized(rawAns, maxToolTextBytes, false) {
				b.stepIsRecord(fmt.Sprintf("step-%d-text", idx))
			}
			for _, call := range body.subs(7) {
				if callID := strings.TrimSpace(Sanitize(call.text(1), 256)); callID != "" {
					b.preCalls[callID] = true
					if b.hasTargetRecord {
						b.recordHash()
					}
				}
			}
			return
		}

		if b.foundThrough && len(rawAns) > 0 && hasNonEmptySanitized(rawAns, maxToolTextBytes, false) {
			b.stepIsRecord(fmt.Sprintf("step-%d-text", idx))
			if len(b.calls) > 0 {
				b.applyPastThroughToolUpdate(idx, stepType, status, payload, errBytes)
			}
			return
		}

		answer := ""
		if len(rawAns) > 0 {
			answer = Sanitize(string(rawAns), maxToolTextBytes)
		}
		thinking := ""
		if b.inSpan || answer != "" {
			if rawThink := body.text(3); rawThink != "" {
				thinking = Sanitize(rawThink, maxToolTextBytes)
			}
		} else if rawThink, ok := body.bytes(3); ok && hasNonEmptySanitized(rawThink, maxToolTextBytes, false) {
			// Trailing thinking aux belonging to span.After only updates hash.
			b.pushAux(session.Item{}, "")
		}
		if answer != "" {
			id := fmt.Sprintf("step-%d-text", idx)
			b.pushRecord(id, "assistant", answer, session.Item{
				ID:       id,
				Role:     "assistant",
				Text:     answer,
				Thinking: thinking,
			}, nil)
		} else if thinking != "" {
			id := fmt.Sprintf("step-%d-text", idx)
			b.pushAux(session.Item{ID: id, Role: "assistant", Thinking: thinking}, id)
		}
		if b.pastThrough {
			return
		}
		for _, call := range body.subs(7) {
			callID := strings.TrimSpace(Sanitize(call.text(1), 256))
			if callID == "" {
				continue
			}
			if !b.inSpan {
				if b.preCalls != nil {
					if b.preCalls[callID] {
						b.recordPreCallUpdate(plannerToolItem(callID, call, status))
					} else {
						b.preCalls[callID] = true
					}
				}
				if b.hasTargetRecord {
					b.recordHash()
				}
				continue
			}
			if b.preCalls != nil && b.preCalls[callID] {
				b.recordPreCallUpdate(plannerToolItem(callID, call, status))
				if b.hasTargetRecord {
					b.recordHash()
				}
				continue
			}
			b.upsertTool(plannerToolItem(callID, call, status), fmt.Sprintf("step-%d", idx))
		}

	case stepTool:
		if !b.rich {
			if b.hasTargetRecord {
				b.recordHash()
			}
			return
		}
		meta, _ := p.sub(5)
		call, _ := meta.sub(4)
		callID := cmp.Or(strings.TrimSpace(Sanitize(call.text(1), 256)), fmt.Sprintf("step-%d", idx))
		if !b.inSpan {
			if b.preCalls != nil {
				if b.foundAfter && b.preCalls[callID] {
					body, _ := p.sub(140)
					b.recordPreCallUpdate(buildToolItem(status, callID, call, body, errBytes))
				} else {
					b.preCalls[callID] = true
				}
			}
			if b.hasTargetRecord {
				b.recordHash()
			}
			return
		}
		if b.preCalls != nil && b.preCalls[callID] {
			body, _ := p.sub(140)
			b.recordPreCallUpdate(buildToolItem(status, callID, call, body, errBytes))
			if b.hasTargetRecord {
				b.recordHash()
			}
			return
		}
		body, _ := p.sub(140)
		b.upsertTool(buildToolItem(status, callID, call, body, errBytes), fmt.Sprintf("step-%d", idx))
	}
}

func (b *spanBuilder) applyPastThroughToolUpdate(idx, stepType, status int64, payload, errBytes []byte) {
	p := msg(payload)
	switch stepType {
	case stepPlanner:
		body, _ := p.sub(20)
		for _, call := range body.subs(7) {
			callID := strings.TrimSpace(Sanitize(call.text(1), 256))
			if _, ok := b.calls[callID]; ok {
				b.upsertTool(plannerToolItem(callID, call, status), fmt.Sprintf("step-%d", idx))
			}
		}
	case stepTool:
		meta, _ := p.sub(5)
		call, _ := meta.sub(4)
		callID := cmp.Or(strings.TrimSpace(Sanitize(call.text(1), 256)), fmt.Sprintf("step-%d", idx))
		if _, ok := b.calls[callID]; ok {
			body, _ := p.sub(140)
			b.upsertTool(buildToolItem(status, callID, call, body, errBytes), fmt.Sprintf("step-%d", idx))
		}
	}
}

func (b *spanBuilder) recordPreCallUpdate(it session.Item) {
	if b.updatedIdx == nil {
		b.updatedIdx = make(map[string]int)
	}
	if pos, ok := b.updatedIdx[it.ID]; ok {
		if len(it.Arguments) == 0 {
			it.Arguments = b.updatedItems[pos].Arguments
		}
		b.updatedItems[pos] = it
		return
	}
	b.updatedIdx[it.ID] = len(b.updatedItems)
	b.updatedItems = append(b.updatedItems, it)
}

func plannerToolItem(callID string, call msg, status int64) session.Item {
	name := cmp.Or(strings.TrimSpace(Sanitize(call.text(2), 128)), "tool")
	failed := status == 6 || status == 7
	return session.Item{
		ID:        callID,
		Role:      "tool",
		ToolID:    callID,
		ToolName:  name,
		Arguments: parseToolArgs(call, nil),
		Running:   !failed && status != 3 && status != 5,
		HasResult: failed,
		Error:     failed,
	}
}

func buildToolItem(status int64, callID string, call, body msg, errBytes []byte) session.Item {
	name := cmp.Or(strings.TrimSpace(Sanitize(call.text(2), 128)), "tool")

	result, _ := body.sub(2)
	render, _ := result.sub(3)

	var outputParts []string
	var mdText string
	if mdBody, ok := render.sub(10); ok {
		mdText = mdBody.text(1)
	}
	if mdText != "" {
		outputParts = append(outputParts, Sanitize(mdText, maxToolTextBytes))
	} else if rawText := stripToolTimestamps(result.text(1)); rawText != "" {
		outputParts = append(outputParts, Sanitize(rawText, maxToolTextBytes))
	}

	hasErr := len(errBytes) > 0
	if hasErr {
		em := msg(errBytes)
		t := em.text(2)
		if t == "" {
			t = em.text(3)
		}
		if t != "" {
			outputParts = append(outputParts, Sanitize(t, 4096))
		}
	}
	failed := hasErr || status == 6 || status == 7
	done := failed || status == 3 || status == 5
	return session.Item{
		ID:        callID,
		Role:      "tool",
		ToolID:    callID,
		ToolName:  name,
		Arguments: parseToolArgs(call, body),
		Text:      strings.Join(outputParts, "\n"),
		Running:   !done,
		HasResult: done,
		Error:     failed,
	}
}

func (b *spanBuilder) upsertTool(it session.Item, entryID string) {
	if pos, ok := b.calls[it.ID]; ok {
		if len(it.Arguments) == 0 {
			it.Arguments = b.items[pos].Arguments
		}
		b.items[pos] = it
		b.entries[pos] = entryID
		if b.hasTargetRecord && !b.pastThrough {
			b.recordHash()
		}
		return
	}
	b.calls[it.ID] = len(b.items)
	b.pushAux(it, entryID)
}

func parseToolArgs(call, body msg) json.RawMessage {
	if raw, ok := call.bytes(3); ok && len(raw) > 0 && utf8.Valid(raw) {
		if clean := SanitizeJSON(raw, 64<<10); len(clean) > 0 {
			return clean
		}
	}
	if len(body) > 0 {
		m := map[string]string{}
		for _, a := range body.subs(1) {
			if k := Sanitize(a.text(1), 256); k != "" {
				m[k] = Sanitize(a.text(2), 8192)
			}
		}
		if len(m) > 0 {
			if raw, err := json.Marshal(m); err == nil {
				return raw
			}
		}
	}
	return nil
}

func stripToolTimestamps(raw string) string {
	for {
		line, rest, hasNL := strings.Cut(raw, "\n")
		if strings.HasPrefix(line, "Created At:") || strings.HasPrefix(line, "Completed At:") {
			if !hasNL {
				return ""
			}
			raw = rest
			continue
		}
		return raw
	}
}
