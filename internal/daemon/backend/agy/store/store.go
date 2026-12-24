package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

const (
	stepUserInput  = 14
	stepPlanner    = 15
	stepCompaction = 23
	stepTool       = 132

	sourceDesktop = 1

	discoverPageSize = 100
	maxSteps         = 50000
	maxHistoryBytes  = 64 << 20
	maxToolTextBytes = 256 << 10
)

var ansiPattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// Sanitize strips ANSI escape sequences and control characters (preserving
// newline and tab) and truncates safely on UTF-8 rune boundaries.
func Sanitize(s string, maxBytes int) string {
	s = ansiPattern.ReplaceAllString(s, "")
	var b strings.Builder
	if maxBytes > 0 {
		b.Grow(min(len(s), maxBytes))
	} else {
		b.Grow(len(s))
	}
	for _, r := range s {
		if r == '\n' || r == '\t' || (!unicode.IsControl(r) && !unicode.Is(unicode.Cf, r)) {
			if maxBytes > 0 && b.Len()+len(string(r)) > maxBytes {
				break
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SanitizeJSON parses valid JSON, recursively strips ANSI/control/Cf sequences
// from every decoded string key and value (catching JSON-escaped \u001b / \u202e),
// and re-marshals bounded to maxBytes.
func SanitizeJSON(raw []byte, maxBytes int) json.RawMessage {
	if len(raw) == 0 || (maxBytes > 0 && len(raw) > maxBytes) || !json.Valid(raw) {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	clean := sanitizeJSONValue(v, maxBytes, 0)
	out, err := json.Marshal(clean)
	if err != nil || (maxBytes > 0 && len(out) > maxBytes) {
		return nil
	}
	return json.RawMessage(out)
}

func sanitizeJSONValue(v any, maxBytes, depth int) any {
	if depth > 32 {
		return nil
	}
	switch x := v.(type) {
	case string:
		return Sanitize(x, maxBytes)
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = sanitizeJSONValue(elem, maxBytes, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[Sanitize(k, 256)] = sanitizeJSONValue(val, maxBytes, depth+1)
		}
		return out
	default:
		return v
	}
}

// Store reads Antigravity CLI native SQLite conversation files strictly read-only.
type Store struct {
	scope Scope
}

func New(scope Scope) *Store {
	return &Store{scope: scope}
}

func (s *Store) Scope() Scope { return s.scope }

type summaryRow struct {
	title        string
	preview      string
	cwd          string
	parentID     string
	notFullyIdle bool
}

func (s *Store) readSummaries(ctx context.Context) (map[string]summaryRow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := s.scope.SummariesPath()
	db, err := openReadOnly(ctx, path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]summaryRow{}, nil
		}
		return nil, err
	}
	defer db.Close()

	ok, err := hasTable(ctx, db.DB, "conversation_summaries")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if !ok {
		return map[string]summaryRow{}, nil
	}

	hasIdleCol, err := hasColumn(ctx, db.DB, "conversation_summaries", "not_fully_idle")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	idleExpr := "0"
	if hasIdleCol {
		idleExpr = "COALESCE(not_fully_idle, 0)"
	}
	hasSourceCol, err := hasColumn(ctx, db.DB, "conversation_summaries", "source")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	sourceExpr := "''"
	if hasSourceCol {
		sourceExpr = "COALESCE(CAST(source AS TEXT), '')"
	}
	rows, err := db.QueryContext(ctx,
		`SELECT conversation_id, COALESCE(title, ''), COALESCE(preview, ''), COALESCE(workspace_uris, ''),
		        COALESCE(parent_conversation_id, ''), raw_summary, `+idleExpr+`, `+sourceExpr+`
		 FROM conversation_summaries`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	defer rows.Close()

	out := map[string]summaryRow{}
	for rows.Next() {
		var id, title, preview, workspaces, parent, src string
		var raw []byte
		var notIdle int
		if err := rows.Scan(&id, &title, &preview, &workspaces, &parent, &raw, &notIdle, &src); err != nil {
			return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		if !ValidID(id) || strings.TrimSpace(src) == strconv.Itoa(sourceDesktop) {
			continue
		}
		cwd := workspaceFromJSON(workspaces)
		if cwd == "" && len(raw) > 0 {
			if ws, ok := msg(raw).sub(9); ok {
				cwd = fileURIToPath(ws.text(1))
			}
		}
		out[id] = summaryRow{
			title:        strings.TrimSpace(Sanitize(title, 512)),
			preview:      strings.TrimSpace(Sanitize(preview, 512)),
			cwd:          cwd,
			parentID:     strings.TrimSpace(parent),
			notFullyIdle: notIdle != 0,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if hasParents, err := hasTable(ctx, db.DB, "conversation_parents"); err == nil && hasParents {
		prows, err := db.QueryContext(ctx, "SELECT conversation_id, COALESCE(parent_id, '') FROM conversation_parents")
		if err == nil {
			defer prows.Close()
			for prows.Next() {
				var id, parent string
				if prows.Scan(&id, &parent) == nil && parent != "" {
					if r, exists := out[id]; exists {
						r.parentID = parent
						out[id] = r
					}
				}
			}
		}
	}
	if err := db.verify(); err != nil {
		return nil, err
	}
	return out, nil
}

// CheckBackgroundIdle checks conversation_summaries.db for not_fully_idle.
// Fails closed on unreadable/corrupt storage.
func (s *Store) CheckBackgroundIdle(ctx context.Context, key driver.NativeKey) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := s.scope.Check(key); err != nil {
		return false, err
	}
	summaries, err := s.readSummaries(ctx)
	if err != nil {
		return false, err
	}
	if row, ok := summaries[key.ID]; ok && row.notFullyIdle {
		return false, nil
	}
	return true, nil
}

// ReadTitles returns read-only display titles for the requested keys in this scope.
func (s *Store) ReadTitles(ctx context.Context, reqs []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	if ctx.Err() != nil || s.scope.Verify() != nil {
		return nil
	}
	summaries, err := s.readSummaries(ctx)
	if err != nil {
		return nil
	}
	out := make(map[driver.NativeKey]driver.Title, len(reqs))
	for _, r := range reqs {
		if s.scope.Check(r.Key) != nil {
			continue
		}
		row, ok := summaries[r.Key.ID]
		if !ok {
			continue
		}
		if t := driver.DisplayTitle(row.title, row.preview); t.Name != "" || t.FirstMessage != "" {
			out[r.Key] = t
		}
	}
	return out
}

// Discover lists CLI conversations present in <root>/conversations/*.db using
// deterministic cursor pagination (ascending ID).
func (s *Store) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	if err := ctx.Err(); err != nil {
		return driver.Page{}, err
	}
	if err := s.scope.Verify(); err != nil {
		return driver.Page{}, err
	}
	if cursor != "" && !ValidID(cursor) {
		return driver.Page{}, driver.ErrHistory
	}
	convDir := s.scope.ConversationsDir()
	if err := CheckDirOwned(convDir); err != nil {
		if os.IsNotExist(err) {
			return driver.Page{}, nil
		}
		return driver.Page{}, err
	}
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if os.IsNotExist(err) {
			return driver.Page{}, nil
		}
		return driver.Page{}, err
	}
	summaries, err := s.readSummaries(ctx)
	if err != nil {
		return driver.Page{}, err
	}

	var ids []string
	for _, e := range entries {
		name := e.Name()
		id, ok := strings.CutSuffix(name, ".db")
		if !ok || !ValidID(id) {
			continue
		}
		if cursor != "" && id <= cursor {
			continue
		}
		if row, ok := summaries[id]; ok && row.parentID != "" {
			continue // skip sub-agent child conversations
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)

	var page driver.Page
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return driver.Page{}, err
		}
		if len(page.Entries) >= discoverPageSize {
			page.Next = page.Entries[len(page.Entries)-1].Key.ID
			break
		}
		dbPath := s.scope.ConversationPath(id)
		if _, err := checkRegularOwned(dbPath); err != nil {
			continue
		}
		// Always verify the conversation DB itself (rejecting corrupt files,
		// mismatched cascade_id, and Desktop-source trajectories even when
		// conversation_summaries.db has a row for id).
		metaCWD, isDesktop, err := s.readFileMetadata(ctx, dbPath, id)
		if err != nil || isDesktop {
			continue
		}
		cwd := metaCWD
		if row, ok := summaries[id]; ok && row.cwd != "" {
			cwd = row.cwd
		}
		key, err := s.scope.Key(id)
		if err != nil {
			return driver.Page{}, err
		}
		if !driver.ValidMetadataCWD(cwd) {
			cwd = ""
		}
		page.Entries = append(page.Entries, driver.Metadata{Key: key, CWD: cwd})
	}
	return page, nil
}

func (s *Store) readFileMetadata(ctx context.Context, path, expectedID string) (cwd string, isDesktop bool, err error) {
	db, err := openReadOnly(ctx, path)
	if err != nil {
		return "", false, err
	}
	defer db.Close()
	if ok, err := hasTable(ctx, db.DB, "trajectory_meta"); err == nil && ok {
		var cascadeID sql.NullString
		var src sql.NullInt64
		if db.QueryRowContext(ctx, "SELECT cascade_id, source FROM trajectory_meta LIMIT 1").Scan(&cascadeID, &src) == nil {
			if src.Valid && src.Int64 == sourceDesktop {
				return "", true, nil
			}
			if cascadeID.Valid && cascadeID.String != "" && cascadeID.String != expectedID {
				return "", false, driver.ErrHistory
			}
		}
	}
	cwd = readBlobCWD(ctx, db.DB)
	if err := db.verify(); err != nil {
		return "", false, err
	}
	return cwd, false, nil
}

func readBlobCWD(ctx context.Context, db *sql.DB) string {
	if ok, err := hasTable(ctx, db, "trajectory_metadata_blob"); err != nil || !ok {
		return ""
	}
	var blob []byte
	if err := db.QueryRowContext(ctx, "SELECT data FROM trajectory_metadata_blob WHERE id = 'main'").Scan(&blob); err != nil || len(blob) == 0 {
		return ""
	}
	m := msg(blob)
	if w, ok := m.sub(1); ok {
		if p := fileURIToPath(w.text(1)); p != "" {
			return p
		}
	}
	return fileURIToPath(m.text(7))
}

type convSnapshot struct {
	cwd       string
	title     string
	compacted bool
	records   []driver.Record
	items     []session.Item
	entries   []string
	// recordEndIdx[i] is the exclusive end index in items/entries covering records[:i+1].
	recordEndIdx []int
	// toolDigests tracks projected tool facts for prefix fingerprinting.
	toolDigests []string
}

func (s *Store) loadConversation(ctx context.Context, key driver.NativeKey) (*convSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.scope.Check(key); err != nil {
		return nil, err
	}
	if err := CheckDirOwned(s.scope.ConversationsDir()); err != nil {
		if os.IsNotExist(err) {
			return nil, driver.ErrNotFound
		}
		return nil, err
	}
	path := s.scope.ConversationPath(key.ID)
	db, err := openReadOnly(ctx, path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, driver.ErrNotFound
		}
		return nil, err
	}
	defer db.Close()

	// Verify trajectory_meta identity and CLI-only boundary.
	if hasMeta, err := hasTable(ctx, db.DB, "trajectory_meta"); err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	} else if hasMeta {
		var cascadeID sql.NullString
		var src sql.NullInt64
		err := db.QueryRowContext(ctx, "SELECT cascade_id, source FROM trajectory_meta LIMIT 1").Scan(&cascadeID, &src)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		if src.Valid && src.Int64 == sourceDesktop {
			return nil, driver.ErrNotFound
		}
		if cascadeID.Valid && cascadeID.String != "" && cascadeID.String != key.ID {
			return nil, fmt.Errorf("%w: trajectory cascade_id mismatch", driver.ErrHistory)
		}
	}

	hasSteps, err := hasTable(ctx, db.DB, "steps")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if !hasSteps {
		return nil, fmt.Errorf("%w: missing steps table", driver.ErrHistory)
	}

	snap := &convSnapshot{cwd: readBlobCWD(ctx, db.DB)}
	if summaries, err := s.readSummaries(ctx); err == nil {
		if row, ok := summaries[key.ID]; ok {
			if snap.cwd == "" {
				snap.cwd = row.cwd
			}
			snap.title = driver.DisplayTitle(row.title, row.preview).Name
		}
	}
	if !driver.ValidMetadataCWD(snap.cwd) {
		snap.cwd = ""
	}

	rows, err := db.QueryContext(ctx,
		"SELECT idx, step_type, status, step_payload, error_details FROM steps ORDER BY idx ASC")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	defer rows.Close()

	builder := &stepBuilder{calls: map[string]int{}}
	totalBytes := 0
	stepCount := 0
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		stepCount++
		if stepCount > maxSteps {
			return nil, fmt.Errorf("%w: step count limit exceeded", driver.ErrHistory)
		}
		var idx, stepType, status int64
		var payload, errDetails []byte
		if err := rows.Scan(&idx, &stepType, &status, &payload, &errDetails); err != nil {
			return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		totalBytes += len(payload) + len(errDetails)
		if totalBytes > maxHistoryBytes {
			return nil, fmt.Errorf("%w: history size limit exceeded", driver.ErrHistory)
		}
		builder.apply(idx, stepType, status, payload, errDetails)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if err := db.verify(); err != nil {
		return nil, err
	}
	snap.compacted = builder.compacted
	snap.records = builder.records
	snap.items = builder.items
	snap.entries = builder.entries
	snap.recordEndIdx = builder.recordEndIdx
	snap.toolDigests = builder.toolDigests
	return snap, nil
}

// ReadProjectedSpans reads one or more spans from a single verified snapshot.
func (s *Store) ReadProjectedSpans(ctx context.Context, key driver.NativeKey, spans []driver.Span, prep session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	snap, err := s.loadConversation(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]session.ProjectedSpan, len(spans))
	for i, sp := range spans {
		ps, err := snap.project(key, sp)
		if err != nil {
			if !prep.IntervalGaps {
				return nil, err
			}
			out[i] = session.ProjectedSpan{Err: err}
			continue
		}
		out[i] = ps
	}
	return out, nil
}

func (s *Store) ReadSpans(ctx context.Context, key driver.NativeKey, spans []driver.Span) ([]driver.History, error) {
	return session.Histories(s.ReadProjectedSpans(ctx, key, spans, session.TimelinePreparation()))
}

func (s *Store) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	rows, err := s.ReadSpans(ctx, key, []driver.Span{span})
	if err != nil {
		return driver.History{}, err
	}
	return rows[0], nil
}

func (snap *convSnapshot) project(key driver.NativeKey, sp driver.Span) (session.ProjectedSpan, error) {
	recStart := 0
	itemStart := 0
	if sp.After != "" {
		found := false
		for i, r := range snap.records {
			if r.ID == sp.After {
				recStart = i + 1
				itemStart = snap.recordEndIdx[i]
				found = true
				break
			}
		}
		if !found {
			return session.ProjectedSpan{}, driver.ErrHistory
		}
	}

	recEnd := len(snap.records)
	itemEnd := len(snap.items)
	if sp.Through != "" {
		found := false
		for i := recStart; i < len(snap.records); i++ {
			if snap.records[i].ID == sp.Through {
				recEnd = i + 1
				itemEnd = snap.recordEndIdx[i]
				found = true
				break
			}
		}
		if !found {
			return session.ProjectedSpan{}, driver.ErrHistory
		}
	}

	fp := snap.fingerprint(key, recEnd, itemEnd)
	if sp.Fingerprint != "" && sp.Fingerprint != fp {
		return session.ProjectedSpan{}, driver.ErrHistory
	}

	through := ""
	if recEnd > 0 {
		through = snap.records[recEnd-1].ID
	}
	records := append([]driver.Record(nil), snap.records[recStart:recEnd]...)
	items := make([]session.Item, 0, itemEnd-itemStart)
	entries := make([]string, 0, itemEnd-itemStart)
	msgIdx := 0
	for i := itemStart; i < itemEnd; i++ {
		it := snap.items[i]
		if it.Role == "user" || it.Role == "assistant" {
			msgIdx++
			it.MessageIndex = msgIdx
		}
		items = append(items, it)
		entries = append(entries, snap.entries[i])
	}
	ps := session.ProjectedSpan{
		History: driver.History{
			Records:     records,
			Through:     through,
			Fingerprint: fp,
			CWD:         snap.cwd,
			Compacted:   snap.compacted,
		},
		Items:        items,
		ItemEntries:  entries,
		MessageCount: msgIdx,
	}
	if sp.Through == "" {
		ps.Name = snap.title
	}
	return ps, nil
}

func (snap *convSnapshot) fingerprint(key driver.NativeKey, recEnd, itemEnd int) string {
	h := sha256.New()
	write := func(parts ...string) {
		b, _ := json.Marshal(parts)
		h.Write(b)
		h.Write([]byte{'\n'})
	}
	write("agy-history.v1", key.Namespace, key.ID, strconv.FormatBool(snap.compacted))
	for _, r := range snap.records[:recEnd] {
		write("rec", r.ID, r.Parent, r.Role, r.Text)
	}
	for i := 0; i < itemEnd && i < len(snap.toolDigests); i++ {
		if snap.toolDigests[i] != "" {
			write("tool", snap.toolDigests[i])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

type stepBuilder struct {
	compacted    bool
	records      []driver.Record
	items        []session.Item
	entries      []string
	recordEndIdx []int
	toolDigests  []string
	calls        map[string]int
}

// pushRecordItem appends a record-bearing transcript item and fixes its
// recordEndIdx boundary without absorbing it into the preceding record.
func (b *stepBuilder) pushRecordItem(item session.Item, entryID, role, text string) {
	b.items = append(b.items, item)
	b.entries = append(b.entries, entryID)
	b.toolDigests = append(b.toolDigests, "")
	parent := ""
	if len(b.records) > 0 {
		parent = b.records[len(b.records)-1].ID
	}
	b.records = append(b.records, driver.Record{ID: item.ID, Parent: parent, Role: role, Text: text})
	b.recordEndIdx = append(b.recordEndIdx, len(b.items))
}

// pushAuxItem appends a non-record item (thinking-only block or tool call)
// without mutating any already-settled record's recordEndIdx boundary.
func (b *stepBuilder) pushAuxItem(item session.Item, entryID, toolDigest string) {
	b.items = append(b.items, item)
	b.entries = append(b.entries, entryID)
	b.toolDigests = append(b.toolDigests, toolDigest)
}

func (b *stepBuilder) apply(idx, stepType, status int64, payload, errBytes []byte) {
	p := msg(payload)
	meta, _ := p.sub(5)
	switch stepType {
	case stepUserInput:
		body, _ := p.sub(19)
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
		text = Sanitize(text, maxToolTextBytes)
		if strings.TrimSpace(text) == "" {
			return
		}
		id := fmt.Sprintf("step-%d", idx)
		b.pushRecordItem(session.Item{ID: id, Role: "user", Text: text}, id, "user", text)

	case stepPlanner:
		body, _ := p.sub(20)
		thinking := Sanitize(body.text(3), maxToolTextBytes)
		answer := body.text(1)
		if answer == "" {
			answer = body.text(8)
		}
		answer = Sanitize(answer, maxToolTextBytes)
		if answer != "" || thinking != "" {
			id := fmt.Sprintf("step-%d-text", idx)
			it := session.Item{ID: id, Role: "assistant", Text: answer, Thinking: thinking}
			if answer != "" {
				b.pushRecordItem(it, id, "assistant", answer)
			} else {
				b.pushAuxItem(it, id, "")
			}
		}
		for _, call := range body.subs(7) {
			callID := sanitizeID(call.text(1))
			if callID == "" {
				continue
			}
			name := sanitizeToolName(call.text(2))
			args := parseToolArgs(call, nil)
			failed := status == 6 || status == 7
			it := session.Item{
				ID:        callID,
				Role:      "tool",
				ToolID:    callID,
				ToolName:  name,
				Arguments: args,
				Running:   !failed && status != 3 && status != 5,
				HasResult: failed,
				Error:     failed,
			}
			b.upsertTool(it, fmt.Sprintf("step-%d", idx))
		}

	case stepTool:
		body, _ := p.sub(140)
		b.applyTool(idx, status, meta, body, errBytes)

	case stepCompaction:
		b.compacted = true
	}
}

func (b *stepBuilder) applyTool(idx, status int64, meta, body msg, errBytes []byte) {
	call, _ := meta.sub(4)
	callID := sanitizeID(call.text(1))
	if callID == "" {
		callID = fmt.Sprintf("step-%d", idx)
	}
	name := sanitizeToolName(call.text(2))
	args := parseToolArgs(call, body)

	result, _ := body.sub(2)
	render, _ := result.sub(3)
	typedAny, _ := result.sub(6)
	typed, _ := typedAny.sub(2)
	rawText := stripToolTimestamps(result.text(1))

	var outputParts []string
	switch name {
	case "run_command":
		term, _ := render.path(10, 3)
		cmd := firstNonEmpty(term.text(1), typed.text(6))
		out := term.text(4)
		if out == "" {
			out = rawText
		}
		if cmd != "" && len(args) == 0 {
			args, _ = json.Marshal(map[string]string{"command": Sanitize(cmd, 4096)})
		}
		if out != "" {
			outputParts = append(outputParts, Sanitize(out, maxToolTextBytes))
		}
	case "edit_file", "write_file":
		if path := firstNonEmpty(fileURIToPath(typed.text(2)), typed.text(2)); path != "" {
			if diff := decodeFileEditDiff(path, typed); diff != "" {
				outputParts = append(outputParts, Sanitize(diff, maxToolTextBytes))
			}
		}
		if len(outputParts) == 0 && rawText != "" {
			outputParts = append(outputParts, Sanitize(rawText, maxToolTextBytes))
		}
	default:
		if mdBody, ok := render.sub(10); ok && mdBody.text(1) != "" {
			outputParts = append(outputParts, Sanitize(mdBody.text(1), maxToolTextBytes))
		} else if rawText != "" {
			outputParts = append(outputParts, Sanitize(rawText, maxToolTextBytes))
		}
	}

	hasErr := len(errBytes) > 0
	if hasErr {
		em := msg(errBytes)
		if t := firstNonEmpty(em.text(2), em.text(3)); t != "" {
			outputParts = append(outputParts, Sanitize(t, 4096))
		}
	}
	failed := hasErr || status == 6 || status == 7
	done := failed || status == 3 || status == 5
	it := session.Item{
		ID:        callID,
		Role:      "tool",
		ToolID:    callID,
		ToolName:  name,
		Arguments: args,
		Text:      strings.Join(outputParts, "\n"),
		Running:   !done,
		HasResult: done,
		Error:     failed,
	}
	b.upsertTool(it, fmt.Sprintf("step-%d", idx))
}

func (b *stepBuilder) upsertTool(it session.Item, entryID string) {
	if pos, ok := b.calls[it.ID]; ok {
		if len(it.Arguments) == 0 {
			it.Arguments = b.items[pos].Arguments
		}
		td := digest(it.ID, it.ToolName, string(it.Arguments), it.Text, strconv.FormatBool(it.HasResult), strconv.FormatBool(it.Error))
		b.items[pos] = it
		b.entries[pos] = entryID
		b.toolDigests[pos] = td
		return
	}
	td := digest(it.ID, it.ToolName, string(it.Arguments), it.Text, strconv.FormatBool(it.HasResult), strconv.FormatBool(it.Error))
	b.calls[it.ID] = len(b.items)
	b.pushAuxItem(it, entryID, td)
}

func parseToolArgs(call, body msg) json.RawMessage {
	if raw := call.text(3); raw != "" {
		if clean := SanitizeJSON([]byte(raw), 64<<10); len(clean) > 0 {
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

func decodeFileEditDiff(path string, typed msg) string {
	d, ok := typed.path(3, 3)
	if !ok {
		return ""
	}
	var b strings.Builder
	changes := 0
	for _, line := range d.subs(3) {
		op, _ := line.uint(2)
		text := strings.TrimRight(line.text(1), "\r\n")
		switch op {
		case 1:
			b.WriteByte('+')
			b.WriteString(text)
			b.WriteByte('\n')
			changes++
		case 2:
			b.WriteByte('-')
			b.WriteString(text)
			b.WriteByte('\n')
			changes++
		}
		if b.Len() > 64<<10 {
			break
		}
	}
	if changes == 0 {
		return ""
	}
	return fmt.Sprintf("--- %s\n+++ %s\n%s", path, path, b.String())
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

func workspaceFromJSON(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var uris []string
	if json.Unmarshal([]byte(raw), &uris) != nil {
		return ""
	}
	for _, u := range uris {
		if p := fileURIToPath(u); p != "" {
			return p
		}
	}
	return ""
}

func fileURIToPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(raw, "file://"); ok {
		decoded, err := url.PathUnescape(rest)
		if err != nil {
			decoded = rest
		}
		if decoded == "" {
			return ""
		}
		return filepath.Clean(decoded)
	}
	if strings.Contains(raw, "://") {
		return ""
	}
	return filepath.Clean(raw)
}

func sanitizeID(s string) string {
	s = strings.TrimSpace(Sanitize(s, 256))
	return s
}

func sanitizeToolName(s string) string {
	s = strings.TrimSpace(Sanitize(s, 128))
	if s == "" {
		return "tool"
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
