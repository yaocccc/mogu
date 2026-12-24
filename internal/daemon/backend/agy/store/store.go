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
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

const (
	stepUserInput  = 14
	stepPlanner    = 15
	stepCompaction = 23
	stepTool       = 132

	sourceDesktop = 1
	sourceCLI     = 17

	discoverPageSize = 100
	summaryChunkSize = 100
	maxSteps         = 50000
	maxHistoryBytes  = 64 << 20
	maxToolTextBytes = 256 << 10
	maxTitleMetadata = 1 << 20
)

var (
	ansiPattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	errStopWalk = errors.New("stop walk")
)

// PromptText is the same bounded user projection for live and stored input.
func PromptText(s string) string { return Sanitize(s, maxToolTextBytes) }

// Sanitize strips ANSI escape sequences and control characters (preserving
// newline and tab) and truncates safely on UTF-8 rune boundaries.
func Sanitize(s string, maxBytes int) string {
	if strings.IndexByte(s, '\x1b') >= 0 {
		s = ansiPattern.ReplaceAllString(s, "")
	}
	var b strings.Builder
	if maxBytes > 0 {
		b.Grow(min(len(s), maxBytes))
	} else {
		b.Grow(len(s))
	}
	for _, r := range s {
		if r == '\n' || r == '\t' || (!unicode.IsControl(r) && !unicode.Is(unicode.Cf, r)) {
			if maxBytes > 0 && b.Len()+utf8.RuneLen(r) > maxBytes {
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
	out, err := json.Marshal(sanitizeJSONValue(v, maxBytes, 0))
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

func New(scope Scope) *Store  { return &Store{scope: scope} }
func (s *Store) Scope() Scope { return s.scope }

type summaryRow struct {
	title      string
	preview    string
	cwd        string
	parentID   string
	activityMs int64
	isDesktop  bool
	oversized  bool // title-only reads must not fall back when identity was skipped
}

func isDesktopSummarySource(src string) bool {
	s := strings.ToUpper(strings.TrimSpace(src))
	return s == strconv.Itoa(sourceDesktop) || s == "CORTEX_TRAJECTORY_SOURCE_DESKTOP"
}

func parseActivityMillis(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "0001-01-01") {
		return 0
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return max(0, n)
	}
	if t, err := time.Parse(time.RFC3339Nano, strings.Replace(raw, " ", "T", 1)); err == nil && t.Year() > 1 {
		return max(0, t.UnixMilli())
	}
	if t, err := time.Parse("2006-01-02 15:04:05", raw); err == nil && t.Year() > 1 {
		return max(0, t.UnixMilli())
	}
	return 0
}

func (s *Store) readSummaryByID(ctx context.Context, id string) (summaryRow, bool, error) {
	rows, err := s.readSummariesByIDs(ctx, []string{id}, false)
	if err != nil {
		return summaryRow{}, false, err
	}
	row, ok := rows[id]
	return row, ok, nil
}

// metadataColumns projects fixed schema columns plus a flag for skipped values.
// SQLite can check a column's octet_length without fetching its contents. Never
// treat oversized identity metadata as absent and then fall back to a prompt.
func metadataColumns(titlesOnly bool, columns ...string) string {
	if !titlesOnly {
		return strings.Join(columns, ", ") + ", 0"
	}
	checks := make([]string, len(columns))
	for i, col := range columns {
		checks[i] = fmt.Sprintf("octet_length(%s) > %d", col, maxTitleMetadata)
		columns[i] = "CASE WHEN " + checks[i] + " THEN NULL ELSE " + col + " END"
	}
	return strings.Join(columns, ", ") + ", COALESCE(" + strings.Join(checks, " OR ") + ", 0)"
}

// summariesReader reuses one read-only conversation_summaries.db handle and its
// inspected schema across multiple bounded IN (...) chunk queries.
type summariesReader struct {
	db          *roDB
	hasParents  bool
	modTimeExpr string
	fields      string
	parentField string
}

func (s *Store) openSummariesReader(ctx context.Context, titlesOnly bool) (*summariesReader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, err := openReadOnly(ctx, s.scope.SummariesPath(), "conversation_summaries", "conversation_parents")
	if err != nil {
		if os.IsNotExist(err) {
			return &summariesReader{}, nil
		}
		return nil, err
	}
	if !db.tables["conversation_summaries"] {
		_ = db.Close()
		return &summariesReader{}, nil
	}
	cols, err := colSet(ctx, db.DB, "conversation_summaries")
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	sourceExpr, modTimeExpr := "''", "''"
	if cols["source"] {
		sourceExpr = "source"
	}
	if !titlesOnly && cols["last_modified_time"] {
		modTimeExpr = "COALESCE(CAST(last_modified_time AS TEXT), '')"
	}
	return &summariesReader{
		db:          db,
		hasParents:  db.tables["conversation_parents"],
		modTimeExpr: modTimeExpr,
		fields:      metadataColumns(titlesOnly, "title", "preview", "workspace_uris", "parent_conversation_id", "raw_summary", sourceExpr),
		parentField: metadataColumns(titlesOnly, "parent_id"),
	}, nil
}

func (sr *summariesReader) close() {
	if sr.db != nil {
		_ = sr.db.Close()
		sr.db = nil
	}
}

func (sr *summariesReader) verify() error {
	if sr.db == nil {
		return nil
	}
	return sr.db.verify()
}

func (sr *summariesReader) readChunk(ctx context.Context, chunk []string, out map[string]summaryRow) error {
	if sr.db == nil || len(chunk) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	args := make([]any, len(chunk))
	placeholders := make([]string, len(chunk))
	for i, id := range chunk {
		args[i], placeholders[i] = id, "?"
	}
	inList := strings.Join(placeholders, ",")

	rows, err := sr.db.QueryContext(ctx,
		`SELECT conversation_id, `+sr.fields+`, `+sr.modTimeExpr+`
		 FROM conversation_summaries WHERE conversation_id IN (`+inList+`)`, args...)
	if err != nil {
		return fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	for rows.Next() {
		var id, modTime string
		var title, preview, workspaces, parent, src sql.NullString
		var raw []byte
		var tooLarge bool
		if err := rows.Scan(&id, &title, &preview, &workspaces, &parent, &raw, &src, &tooLarge, &modTime); err != nil {
			_ = rows.Close()
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		if !ValidID(id) {
			continue
		}
		cwd := workspaceFromJSON(workspaces.String)
		if cwd == "" && len(raw) > 0 {
			if ws, ok := msg(raw).sub(9); ok {
				cwd = fileURIToPath(ws.text(1))
			}
		}
		out[id] = summaryRow{
			title:      strings.TrimSpace(Sanitize(title.String, 512)),
			preview:    strings.TrimSpace(Sanitize(preview.String, 512)),
			cwd:        cwd,
			parentID:   strings.TrimSpace(parent.String),
			oversized:  tooLarge,
			activityMs: parseActivityMillis(modTime),
			isDesktop:  isDesktopSummarySource(src.String),
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	_ = rows.Close()

	if sr.hasParents {
		prows, err := sr.db.QueryContext(ctx,
			"SELECT conversation_id, "+sr.parentField+" FROM conversation_parents WHERE conversation_id IN ("+inList+")", args...)
		if err != nil {
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		for prows.Next() {
			var id string
			var parent sql.NullString
			var tooLarge bool
			if err := prows.Scan(&id, &parent, &tooLarge); err != nil {
				_ = prows.Close()
				return fmt.Errorf("%w: %v", driver.ErrHistory, err)
			}
			if p := strings.TrimSpace(parent.String); ValidID(id) && (tooLarge || p != "") {
				r := out[id]
				r.parentID, r.oversized = p, r.oversized || tooLarge
				out[id] = r
			}
		}
		err = prows.Err()
		_ = prows.Close()
		if err != nil {
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
	}
	return nil
}

// readSummariesByIDs reads summary rows for a specific set of conversation IDs
// in bounded parameterized chunks (never scanning unrelated Desktop or historical rows).
func (s *Store) readSummariesByIDs(ctx context.Context, ids []string, titlesOnly bool) (map[string]summaryRow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[string]summaryRow{}, nil
	}
	sr, err := s.openSummariesReader(ctx, titlesOnly)
	if err != nil {
		return nil, err
	}
	defer sr.close()

	out := make(map[string]summaryRow, len(ids))
	for start := 0; start < len(ids); start += summaryChunkSize {
		chunk := ids[start:min(start+summaryChunkSize, len(ids))]
		if err := sr.readChunk(ctx, chunk, out); err != nil {
			return nil, err
		}
	}
	if err := sr.verify(); err != nil {
		return nil, err
	}
	return out, nil
}

// CheckBackgroundIdle performs a fail-closed single-row check on
// conversation_summaries.db for not_fully_idle. Missing DB, missing table,
// missing not_fully_idle column, missing row, NULL value, or non-zero value
// never certify idle (retaining the writer).
func (s *Store) CheckBackgroundIdle(ctx context.Context, key driver.NativeKey) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := s.scope.Check(key); err != nil {
		return false, err
	}
	db, err := openReadOnly(ctx, s.scope.SummariesPath(), "conversation_summaries")
	if err != nil {
		if os.IsNotExist(err) {
			return false, fmt.Errorf("%w: missing conversation_summaries.db", driver.ErrHistory)
		}
		return false, err
	}
	defer db.Close()

	if !db.tables["conversation_summaries"] {
		return false, fmt.Errorf("%w: missing conversation_summaries table", driver.ErrHistory)
	}
	cols, err := colSet(ctx, db.DB, "conversation_summaries")
	if err != nil || !cols["not_fully_idle"] {
		return false, fmt.Errorf("%w: missing not_fully_idle column", driver.ErrHistory)
	}
	sourceExpr := "''"
	if cols["source"] {
		sourceExpr = "COALESCE(CAST(source AS TEXT), '')"
	}

	var notIdle sql.NullInt64
	var src sql.NullString
	err = db.QueryRowContext(ctx,
		"SELECT not_fully_idle, "+sourceExpr+" FROM conversation_summaries WHERE conversation_id = ?",
		key.ID,
	).Scan(&notIdle, &src)
	if errors.Is(err, sql.ErrNoRows) {
		return false, db.verify()
	}
	if err != nil {
		return false, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if isDesktopSummarySource(src.String) {
		return false, driver.ErrNotFound
	}
	if err := db.verify(); err != nil {
		return false, err
	}
	return notIdle.Valid && notIdle.Int64 == 0, nil
}

// ReadTitles returns read-only display titles for the requested keys using
// targeted conversation_id IN (...) queries.
func (s *Store) ReadTitles(ctx context.Context, reqs []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	if ctx.Err() != nil || s.scope.Verify() != nil || len(reqs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(reqs))
	requests := make(map[string]driver.TitleRequest, len(reqs))
	for _, r := range reqs {
		if !s.scope.Owns(r.Key) {
			continue
		}
		if r.CWD != "" {
			r.CWD = filepath.Clean(r.CWD)
		}
		if prev, seen := requests[r.Key.ID]; seen {
			if prev.CWD != r.CWD {
				requests[r.Key.ID] = driver.TitleRequest{} // ambiguous; never re-add
			}
			continue
		}
		requests[r.Key.ID] = r
		ids = append(ids, r.Key.ID)
	}
	summaries, err := s.readSummariesByIDs(ctx, ids, true)
	if err != nil || s.scope.Verify() != nil || checkDirOwned(s.scope.ConversationsDir()) != nil {
		return nil
	}
	out := make(map[driver.NativeKey]driver.Title, len(ids))
	for _, r := range requests {
		if ctx.Err() != nil {
			break
		}
		row := summaries[r.Key.ID]
		if r.Key.ID == "" || row.parentID != "" || row.oversized {
			continue
		}
		if title := s.verifiedTitle(ctx, r, row); title != (driver.Title{}) {
			out[r.Key] = title
		}
	}
	return out
}

func (s *Store) verifiedTitle(ctx context.Context, r driver.TitleRequest, row summaryRow) driver.Title {
	db, cwd, _, err := s.openVerifiedConv(ctx, r.Key.ID, row, true)
	if err != nil {
		return driver.Title{}
	}
	defer db.Close()
	if r.CWD != "" && cwd != r.CWD {
		return driver.Title{}
	}
	title := driver.DisplayTitle(row.title, row.preview)
	if title.Name == "New session" || title.Name == r.Key.ID {
		title.Name = ""
	}
	if title.FirstMessage == "New session" || title.FirstMessage == r.Key.ID {
		title.FirstMessage = ""
	}
	if title.Name == "" {
		// Bound the primary-key range even when no user input exists. Reject
		// oversized protobufs rather than decoding a partial or later prompt.
		var payload []byte
		err := db.QueryRowContext(ctx, `SELECT CASE WHEN octet_length(step_payload) <= ? THEN step_payload END
			FROM steps WHERE idx >= 0 AND idx < 32 AND step_type = ? ORDER BY idx LIMIT 1`,
			64<<10, stepUserInput).Scan(&payload)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return driver.Title{}
		}
		// The preview can change as the conversation progresses.
		if first := driver.DisplayTitle("", userStepText(msg(payload))); first.FirstMessage != "" {
			title = first
		}
	}
	if ctx.Err() != nil || db.verify() != nil {
		return driver.Title{}
	}
	return title
}

// verifyConversationMeta enforces the unified CLI storage identity contract on
// an opened conversations/<id>.db: trajectory_meta and steps must exist,
// source must equal CLI (17; Desktop 1 returns ErrNotFound), and cascade_id must match expectedID.
func verifyConversationMeta(ctx context.Context, db *roDB, expectedID string, titlesOnly bool) (string, error) {
	if !db.tables["trajectory_meta"] {
		return "", fmt.Errorf("%w: missing trajectory_meta table", driver.ErrHistory)
	}
	var cascadeID sql.NullString
	var src sql.NullInt64
	var tooLarge bool
	query := "SELECT " + metadataColumns(titlesOnly, "cascade_id", "source") + " FROM trajectory_meta LIMIT 1"
	if err := db.QueryRowContext(ctx, query).Scan(&cascadeID, &src, &tooLarge); err != nil {
		return "", fmt.Errorf("%w: missing trajectory_meta row: %v", driver.ErrHistory, err)
	}
	if tooLarge || !src.Valid {
		return "", fmt.Errorf("%w: invalid trajectory metadata", driver.ErrHistory)
	}
	if src.Int64 == sourceDesktop {
		return "", driver.ErrNotFound
	}
	if src.Int64 != sourceCLI {
		return "", fmt.Errorf("%w: unsupported trajectory source %d", driver.ErrHistory, src.Int64)
	}
	if !cascadeID.Valid || cascadeID.String != expectedID {
		return "", fmt.Errorf("%w: trajectory cascade_id mismatch", driver.ErrHistory)
	}
	if !db.tables["steps"] {
		return "", fmt.Errorf("%w: missing steps table", driver.ErrHistory)
	}
	if !db.tables["trajectory_metadata_blob"] {
		return "", nil
	}
	var blob []byte
	query = "SELECT " + metadataColumns(titlesOnly, "data") + " FROM trajectory_metadata_blob WHERE id = 'main'"
	err := db.QueryRowContext(ctx, query).Scan(&blob, &tooLarge)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if tooLarge {
		return "", fmt.Errorf("%w: title metadata too large", driver.ErrHistory)
	}
	m := msg(blob)
	if w, ok := m.sub(1); ok {
		if p := fileURIToPath(w.text(1)); p != "" {
			return p, nil
		}
	}
	return fileURIToPath(m.text(7)), nil
}

// resolveCWD validates blob and summary CWDs and fails closed on invalid or conflicting paths.
func resolveCWD(blobCWD, summaryCWD string) (string, error) {
	if blobCWD != "" {
		if !driver.ValidMetadataCWD(blobCWD) {
			return "", fmt.Errorf("%w: invalid blob cwd", driver.ErrHistory)
		}
		blobCWD = filepath.Clean(blobCWD)
	}
	if summaryCWD != "" {
		if !driver.ValidMetadataCWD(summaryCWD) {
			return "", fmt.Errorf("%w: invalid summary cwd", driver.ErrHistory)
		}
		summaryCWD = filepath.Clean(summaryCWD)
	}
	if blobCWD != "" && summaryCWD != "" && blobCWD != summaryCWD {
		return "", fmt.Errorf("%w: conflicting cwd between conversation db and summary", driver.ErrHistory)
	}
	return cmp.Or(blobCWD, summaryCWD), nil
}

func (s *Store) openVerifiedConv(ctx context.Context, id string, summary summaryRow, titlesOnly bool) (*roDB, string, time.Time, error) {
	if summary.isDesktop {
		return nil, "", time.Time{}, driver.ErrNotFound
	}
	db, err := openReadOnly(ctx, s.scope.ConversationPath(id), "trajectory_meta", "steps", "trajectory_metadata_blob")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", time.Time{}, driver.ErrNotFound
		}
		return nil, "", time.Time{}, err
	}
	blobCWD, err := verifyConversationMeta(ctx, db, id, titlesOnly)
	if err != nil {
		_ = db.Close()
		return nil, "", time.Time{}, err
	}
	cwd, err := resolveCWD(blobCWD, summary.cwd)
	if err != nil {
		_ = db.Close()
		return nil, "", time.Time{}, err
	}
	return db, cwd, db.info.ModTime(), nil
}

func (s *Store) openVerifiedKey(ctx context.Context, key driver.NativeKey) (*roDB, string, summaryRow, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", summaryRow{}, false, err
	}
	if err := s.scope.Check(key); err != nil {
		return nil, "", summaryRow{}, false, err
	}
	if err := checkDirOwned(s.scope.ConversationsDir()); err != nil {
		if os.IsNotExist(err) {
			return nil, "", summaryRow{}, false, driver.ErrNotFound
		}
		return nil, "", summaryRow{}, false, err
	}
	summary, hasSummary, err := s.readSummaryByID(ctx, key.ID)
	if err != nil {
		return nil, "", summaryRow{}, false, err
	}
	db, cwd, _, err := s.openVerifiedConv(ctx, key.ID, summary, false)
	if err != nil {
		return nil, "", summaryRow{}, false, err
	}
	return db, cwd, summary, hasSummary, nil
}

// VerifySession validates a native CLI conversation's identity, CLI source, and
// CWD consistency before resuming a writer, returning its display title if any.
func (s *Store) VerifySession(ctx context.Context, key driver.NativeKey, expectedCWD string) (string, error) {
	db, cwd, summary, hasSummary, err := s.openVerifiedKey(ctx, key)
	if err != nil {
		return "", err
	}
	defer db.Close()
	if err := db.verify(); err != nil {
		return "", err
	}
	if expectedCWD != "" && (cwd == "" || cwd != filepath.Clean(expectedCWD)) {
		return "", fmt.Errorf("%w: conversation cwd missing or mismatched", driver.ErrHistory)
	}
	if hasSummary {
		return driver.DisplayTitle(summary.title, summary.preview).Name, nil
	}
	return "", nil
}

// ProbeMetadata verifies a single indexed native conversation on demand for the catalog scanner.
func (s *Store) ProbeMetadata(ctx context.Context, key driver.NativeKey) error {
	db, _, summary, hasSummary, err := s.openVerifiedKey(ctx, key)
	if err != nil {
		return err
	}
	defer db.Close()
	if hasSummary && summary.parentID != "" {
		return driver.ErrNotFound
	}
	return db.verify()
}

func (s *Store) walkConversations(ctx context.Context, afterCursor string, visit func(driver.Metadata, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.scope.Verify(); err != nil {
		return err
	}
	convDir := s.scope.ConversationsDir()
	if err := checkDirOwned(convDir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var ids []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".db"); ok && ValidID(id) && (afterCursor == "" || id > afterCursor) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ctx.Err()
	}
	slices.Sort(ids)

	sr, err := s.openSummariesReader(ctx, false)
	if err != nil {
		return err
	}
	defer sr.close()

	stopped := false
	for start := 0; start < len(ids) && !stopped; start += discoverPageSize {
		chunk := ids[start:min(start+discoverPageSize, len(ids))]
		summaries := make(map[string]summaryRow, len(chunk))
		if err := sr.readChunk(ctx, chunk, summaries); err != nil {
			return err
		}
		if err := sr.verify(); err != nil {
			return err
		}
		for _, id := range chunk {
			if err := ctx.Err(); err != nil {
				return err
			}
			row := summaries[id]
			if row.parentID != "" || row.isDesktop {
				continue
			}
			db, cwd, modTime, err := s.openVerifiedConv(ctx, id, row, false)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			verr := db.verify()
			_ = db.Close()
			if verr != nil {
				continue
			}
			activityMs := row.activityMs
			if activityMs <= 0 && !modTime.IsZero() {
				activityMs = max(0, modTime.UnixMilli())
			}
			if err := visit(driver.Metadata{Key: s.scope.keyUnchecked(id), CWD: cwd}, activityMs); err != nil {
				if errors.Is(err, errStopWalk) {
					stopped = true
					break
				}
				return err
			}
		}
	}
	if err := sr.verify(); err != nil {
		return err
	}
	if err := s.scope.Verify(); err != nil {
		return err
	}
	if err := checkDirOwned(convDir); err != nil {
		return err
	}
	return ctx.Err()
}

// WalkMetadata performs a single-pass metadata scan of local CLI conversations.
func (s *Store) WalkMetadata(ctx context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
	return s.walkConversations(ctx, "", func(m driver.Metadata, at int64) error { return visit(m, at, nil) })
}

// Discover lists CLI conversations using deterministic ascending-ID pagination,
// reading summaries only for candidate chunks needed to fill the page.
func (s *Store) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	if cursor != "" && !ValidID(cursor) {
		return driver.Page{}, driver.ErrHistory
	}
	var page driver.Page
	err := s.walkConversations(ctx, cursor, func(m driver.Metadata, _ int64) error {
		if len(page.Entries) >= discoverPageSize {
			page.Next = page.Entries[len(page.Entries)-1].Key.ID
			return errStopWalk
		}
		page.Entries = append(page.Entries, m)
		return nil
	})
	return page, err
}

func minDecodeIdx(spans []driver.Span) int64 {
	if len(spans) == 0 {
		return 0
	}
	var minIdx int64 = -1
	for _, sp := range spans {
		rest, ok := strings.CutPrefix(sp.After, "step-")
		if !ok {
			return 0
		}
		base, hasText := strings.CutSuffix(rest, "-text")
		n, err := strconv.ParseInt(base, 10, 64)
		want := fmt.Sprintf("step-%d", n)
		if hasText {
			want += "-text"
		}
		if err != nil || n < 0 || sp.After != want {
			return 0
		}
		if minIdx < 0 || n < minIdx {
			minIdx = n
		}
	}
	return max(0, minIdx)
}

type convSnapshot struct {
	cwd       string
	title     string
	compacted bool
	emptyFP   string
	records   []driver.Record
	items     []session.Item
	entries   []string
	// recordEndIdx[i] is the exclusive end index in items/entries covering records[:i+1],
	// including any trailing auxiliary items (thinking/tool calls) that belong to that record.
	recordEndIdx []int
	// recordHashes[i] is the streaming SHA-256 prefix fingerprint through recordEndIdx[i].
	recordHashes [][sha256.Size]byte
}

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

func (s *Store) loadConversation(ctx context.Context, key driver.NativeKey, decodeFromIdx int64) (*convSnapshot, error) {
	db, cwd, summary, hasSummary, err := s.openVerifiedKey(ctx, key)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	snap := &convSnapshot{cwd: cwd}
	if hasSummary {
		snap.title = driver.DisplayTitle(summary.title, summary.preview).Name
	}

	rows, err := db.QueryContext(ctx,
		`SELECT idx, step_type, status,
		        CASE WHEN step_type = 23 THEN NULL ELSE step_payload END,
		        error_details
		 FROM steps
		 WHERE step_type IN (14, 15, 23, 132)
		 ORDER BY idx ASC`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	defer rows.Close()

	h := sha256.New()
	hashBytes(h, []byte("agy-history.v2"))
	hashBytes(h, []byte(key.Namespace))
	hashBytes(h, []byte(key.ID))
	var emptySum, stepSum [sha256.Size]byte
	h.Sum(emptySum[:0])

	builder := &stepBuilder{calls: map[string]int{}, preCalls: map[string]bool{}}
	totalBytes, stepCount := 0, 0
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
		hashInt64(h, idx)
		hashInt64(h, stepType)
		hashInt64(h, status)
		hashBytes(h, payload)
		hashBytes(h, errDetails)

		if stepType == stepCompaction {
			builder.compacted = true
			continue
		}
		if idx < decodeFromIdx {
			if stepType == stepPlanner {
				if body, ok := msg(payload).sub(20); ok {
					for _, call := range body.subs(7) {
						if cid := strings.TrimSpace(Sanitize(call.text(1), 256)); cid != "" {
							builder.preCalls[cid] = true
						}
					}
				}
			}
			continue
		}
		h.Sum(stepSum[:0])
		builder.apply(idx, stepType, status, payload, errDetails, stepSum)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	if err := db.verify(); err != nil {
		return nil, err
	}
	snap.compacted = builder.compacted
	snap.emptyFP = hex.EncodeToString(emptySum[:])
	snap.records = builder.records
	snap.items = builder.items
	snap.entries = builder.entries
	snap.recordEndIdx = builder.recordEndIdx
	snap.recordHashes = builder.recordHashes
	return snap, nil
}

// ReadProjectedSpans reads one or more spans from a single verified snapshot.
func (s *Store) ReadProjectedSpans(ctx context.Context, key driver.NativeKey, spans []driver.Span, prep session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	snap, err := s.loadConversation(ctx, key, minDecodeIdx(spans))
	if err != nil {
		return nil, err
	}
	out := make([]session.ProjectedSpan, len(spans))
	for i, sp := range spans {
		ps, err := snap.project(sp)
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

func (snap *convSnapshot) project(sp driver.Span) (session.ProjectedSpan, error) {
	recStart, itemStart := 0, 0
	if sp.After != "" {
		found := false
		for i, r := range snap.records {
			if r.ID == sp.After {
				recStart, itemStart, found = i+1, snap.recordEndIdx[i], true
				break
			}
		}
		if !found {
			return session.ProjectedSpan{}, driver.ErrHistory
		}
	}
	recEnd, itemEnd := len(snap.records), len(snap.items)
	if sp.Through != "" {
		if sp.After != "" && sp.Through == sp.After {
			recEnd, itemEnd = recStart, itemStart
		} else {
			found := false
			for i := recStart; i < len(snap.records); i++ {
				if snap.records[i].ID == sp.Through {
					recEnd, itemEnd, found = i+1, snap.recordEndIdx[i], true
					break
				}
			}
			if !found {
				return session.ProjectedSpan{}, driver.ErrHistory
			}
		}
	}

	fp, through := snap.emptyFP, ""
	if recEnd > 0 {
		through = snap.records[recEnd-1].ID
		fp = hex.EncodeToString(snap.recordHashes[recEnd-1][:])
	}
	if sp.Fingerprint != "" && sp.Fingerprint != fp {
		return session.ProjectedSpan{}, driver.ErrHistory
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

type stepBuilder struct {
	compacted    bool
	records      []driver.Record
	items        []session.Item
	entries      []string
	recordEndIdx []int
	recordHashes [][sha256.Size]byte
	calls        map[string]int
	preCalls     map[string]bool
}

func (b *stepBuilder) pushRecordItem(item session.Item, entryID, role, text string, sum [sha256.Size]byte) {
	b.items = append(b.items, item)
	b.entries = append(b.entries, entryID)
	parent := ""
	if len(b.records) > 0 {
		parent = b.records[len(b.records)-1].ID
	}
	b.records = append(b.records, driver.Record{ID: item.ID, Parent: parent, Role: role, Text: text})
	b.recordEndIdx = append(b.recordEndIdx, len(b.items))
	b.recordHashes = append(b.recordHashes, sum)
}

func (b *stepBuilder) pushAuxItem(item session.Item, entryID string, sum [sha256.Size]byte) {
	b.items = append(b.items, item)
	b.entries = append(b.entries, entryID)
	if n := len(b.recordEndIdx); n > 0 {
		b.recordEndIdx[n-1] = len(b.items)
		b.recordHashes[n-1] = sum
	}
}

func userStepText(p msg) string {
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
	return PromptText(text)
}

func (b *stepBuilder) apply(idx, stepType, status int64, payload, errBytes []byte, sum [sha256.Size]byte) {
	p := msg(payload)
	meta, _ := p.sub(5)
	switch stepType {
	case stepUserInput:
		text := userStepText(p)
		if strings.TrimSpace(text) == "" {
			return
		}
		id := fmt.Sprintf("step-%d", idx)
		b.pushRecordItem(session.Item{ID: id, Role: "user", Text: text}, id, "user", text, sum)

	case stepPlanner:
		body, _ := p.sub(20)
		thinking := Sanitize(body.text(3), maxToolTextBytes)
		answer := Sanitize(cmp.Or(body.text(1), body.text(8)), maxToolTextBytes)
		if answer != "" || thinking != "" {
			id := fmt.Sprintf("step-%d-text", idx)
			it := session.Item{ID: id, Role: "assistant", Text: answer, Thinking: thinking}
			if answer != "" {
				b.pushRecordItem(it, id, "assistant", answer, sum)
			} else {
				b.pushAuxItem(it, id, sum)
			}
		}
		for _, call := range body.subs(7) {
			callID := strings.TrimSpace(Sanitize(call.text(1), 256))
			if callID == "" {
				continue
			}
			name := cmp.Or(strings.TrimSpace(Sanitize(call.text(2), 128)), "tool")
			failed := status == 6 || status == 7
			b.upsertTool(session.Item{
				ID:        callID,
				Role:      "tool",
				ToolID:    callID,
				ToolName:  name,
				Arguments: parseToolArgs(call, nil),
				Running:   !failed && status != 3 && status != 5,
				HasResult: failed,
				Error:     failed,
			}, fmt.Sprintf("step-%d", idx), sum)
		}

	case stepTool:
		body, _ := p.sub(140)
		b.applyTool(idx, status, meta, body, errBytes, sum)
	}
}

func (b *stepBuilder) applyTool(idx, status int64, meta, body msg, errBytes []byte, sum [sha256.Size]byte) {
	call, _ := meta.sub(4)
	callID := cmp.Or(strings.TrimSpace(Sanitize(call.text(1), 256)), fmt.Sprintf("step-%d", idx))
	name := cmp.Or(strings.TrimSpace(Sanitize(call.text(2), 128)), "tool")

	result, _ := body.sub(2)
	render, _ := result.sub(3)
	rawText := stripToolTimestamps(result.text(1))

	var outputParts []string
	if mdBody, ok := render.sub(10); ok && mdBody.text(1) != "" {
		outputParts = append(outputParts, Sanitize(mdBody.text(1), maxToolTextBytes))
	} else if rawText != "" {
		outputParts = append(outputParts, Sanitize(rawText, maxToolTextBytes))
	}

	hasErr := len(errBytes) > 0
	if hasErr {
		em := msg(errBytes)
		if t := cmp.Or(em.text(2), em.text(3)); t != "" {
			outputParts = append(outputParts, Sanitize(t, 4096))
		}
	}
	failed := hasErr || status == 6 || status == 7
	done := failed || status == 3 || status == 5
	b.upsertTool(session.Item{
		ID:        callID,
		Role:      "tool",
		ToolID:    callID,
		ToolName:  name,
		Arguments: parseToolArgs(call, body),
		Text:      strings.Join(outputParts, "\n"),
		Running:   !done,
		HasResult: done,
		Error:     failed,
	}, fmt.Sprintf("step-%d", idx), sum)
}

func (b *stepBuilder) upsertTool(it session.Item, entryID string, sum [sha256.Size]byte) {
	if pos, ok := b.calls[it.ID]; ok {
		if len(it.Arguments) == 0 {
			it.Arguments = b.items[pos].Arguments
		}
		b.items[pos] = it
		b.entries[pos] = entryID
		if n := len(b.recordHashes); n > 0 {
			b.recordHashes[n-1] = sum
		}
		return
	}
	if b.preCalls[it.ID] {
		if n := len(b.recordHashes); n > 0 {
			b.recordHashes[n-1] = sum
		}
		return
	}
	b.calls[it.ID] = len(b.items)
	b.pushAuxItem(it, entryID, sum)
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
	var uris []string
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &uris) != nil {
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
