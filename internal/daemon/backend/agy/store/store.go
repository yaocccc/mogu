package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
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
	maxVerifiedCache = 16384
)

var errStopWalk = errors.New("stop walk")

// verifiedConv caches immutable (non-WAL) conversation identity metadata keyed
// by conversation ID and authenticated by exact file version on lookup.
type verifiedConv struct {
	info         os.FileInfo
	blobCWD      string
	metaWithin1M bool
}

// Store reads Antigravity CLI native SQLite conversation files strictly read-only.
type Store struct {
	scope Scope
	gate  *admission

	maxHistoryImageBytes int

	verifiedMu sync.RWMutex
	verified   map[string]verifiedConv
}

func New(scope Scope) *Store  { return &Store{scope: scope, gate: scope.admission()} }
func (s *Store) Scope() Scope { return s.scope }

func (s *Store) getVerified(id string) (verifiedConv, bool) {
	s.verifiedMu.RLock()
	v, ok := s.verified[id]
	s.verifiedMu.RUnlock()
	return v, ok
}

func (s *Store) rememberVerified(id string, info os.FileInfo, blobCWD string, metaWithin1M bool) {
	if info == nil {
		return
	}
	s.verifiedMu.Lock()
	if s.verified == nil {
		s.verified = make(map[string]verifiedConv, 64)
	} else if len(s.verified) >= maxVerifiedCache {
		clear(s.verified)
	}
	s.verified[id] = verifiedConv{info: info, blobCWD: blobCWD, metaWithin1M: metaWithin1M}
	s.verifiedMu.Unlock()
}

func (s *Store) forgetVerified(id string) {
	s.verifiedMu.Lock()
	delete(s.verified, id)
	s.verifiedMu.Unlock()
}

type summaryMode uint8

const (
	summaryFull summaryMode = iota
	summaryWalk
	summaryTitles
)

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
	rows, err := s.readSummariesByIDs(ctx, []string{id}, summaryFull)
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
	db            *roDB
	mode          summaryMode
	hasParents    bool
	hasRawSummary bool
	modTimeExpr   string
	fields        string
	parentField   string
}

func (s *Store) openSummariesReader(ctx context.Context, mode summaryMode) (*summariesReader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, err := s.openReadOnly(ctx, s.scope.SummariesPath(), "conversation_summaries", "conversation_parents")
	if err != nil {
		if os.IsNotExist(err) {
			return &summariesReader{mode: mode}, nil
		}
		return nil, err
	}
	if !db.tables["conversation_summaries"] {
		_ = db.Close()
		return &summariesReader{mode: mode}, nil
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
	if mode != summaryTitles && cols["last_modified_time"] {
		modTimeExpr = "COALESCE(CAST(last_modified_time AS TEXT), '')"
	}
	var fields string
	switch mode {
	case summaryTitles:
		fields = metadataColumns(true, "title", "preview", "workspace_uris", "parent_conversation_id", "raw_summary", sourceExpr)
	case summaryWalk:
		// Discovery never reads display title or preview, and only fetches
		// raw_summary via a targeted fallback query when workspaceFromJSON fails.
		fields = "workspace_uris, parent_conversation_id, " + sourceExpr
	default:
		fields = "title, preview, workspace_uris, parent_conversation_id, " + sourceExpr + ", 0"
	}
	return &summariesReader{
		db:            db,
		mode:          mode,
		hasParents:    db.tables["conversation_parents"],
		hasRawSummary: cols["raw_summary"],
		modTimeExpr:   modTimeExpr,
		fields:        fields,
		parentField:   metadataColumns(mode == summaryTitles, "parent_id"),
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

	// A WAL writer can change the row between the identity and workspace
	// queries. Keep both (and the parent lookup) on one snapshot per chunk.
	query := sr.db.QueryContext
	if !sr.db.immutable {
		tx, err := sr.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		defer tx.Rollback()
		query = tx.QueryContext
	}
	rows, err := query(ctx,
		`SELECT conversation_id, `+sr.fields+`, `+sr.modTimeExpr+`
		 FROM conversation_summaries WHERE conversation_id IN (`+inList+`)`, args...)
	if err != nil {
		return fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	var needRawIDs []string
	for rows.Next() {
		var id, modTime string
		var title, preview, workspaces, parent, src sql.NullString
		var raw []byte
		var tooLarge bool
		switch sr.mode {
		case summaryWalk:
			err = rows.Scan(&id, &workspaces, &parent, &src, &modTime)
		case summaryTitles:
			err = rows.Scan(&id, &title, &preview, &workspaces, &parent, &raw, &src, &tooLarge, &modTime)
		default:
			err = rows.Scan(&id, &title, &preview, &workspaces, &parent, &src, &tooLarge, &modTime)
		}
		if err != nil {
			_ = rows.Close()
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		if !ValidID(id) {
			continue
		}
		cwd := workspaceFromJSON(workspaces.String)
		if cwd == "" {
			if sr.mode == summaryTitles {
				if len(raw) > 0 {
					if ws, ok := msg(raw).sub(9); ok {
						cwd = fileURIToPath(ws.text(1))
					}
				}
			} else if sr.hasRawSummary {
				needRawIDs = append(needRawIDs, id)
			}
		}
		row := summaryRow{
			cwd:        cwd,
			parentID:   strings.TrimSpace(parent.String),
			oversized:  tooLarge,
			activityMs: parseActivityMillis(modTime),
			isDesktop:  isDesktopSummarySource(src.String),
		}
		if sr.mode != summaryWalk {
			row.title = strings.TrimSpace(Sanitize(title.String, 512))
			row.preview = strings.TrimSpace(Sanitize(preview.String, 512))
		}
		out[id] = row
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	_ = rows.Close()

	// Fallback to raw_summary only for rows where workspaceFromJSON did not
	// resolve a usable workspace path (handles whitespace, JSON null, [""],
	// invalid JSON, unsupported URI schemes, and SQL NULL identically to baseline).
	if len(needRawIDs) > 0 {
		rawArgs := make([]any, len(needRawIDs))
		rawPh := make([]string, len(needRawIDs))
		for i, id := range needRawIDs {
			rawArgs[i], rawPh[i] = id, "?"
		}
		rrows, err := query(ctx,
			`SELECT conversation_id, raw_summary FROM conversation_summaries
			 WHERE conversation_id IN (`+strings.Join(rawPh, ",")+`) AND raw_summary IS NOT NULL`, rawArgs...)
		if err != nil {
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		for rrows.Next() {
			var id string
			var raw sql.RawBytes
			if err := rrows.Scan(&id, &raw); err != nil {
				_ = rrows.Close()
				return fmt.Errorf("%w: %v", driver.ErrHistory, err)
			}
			if len(raw) > 0 {
				if ws, ok := msg(raw).sub(9); ok {
					if cwd := fileURIToPath(ws.text(1)); cwd != "" {
						r := out[id]
						r.cwd = cwd
						out[id] = r
					}
				}
			}
		}
		err = rrows.Err()
		_ = rrows.Close()
		if err != nil {
			return fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
	}

	if sr.hasParents {
		prows, err := query(ctx,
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
func (s *Store) readSummariesByIDs(ctx context.Context, ids []string, mode summaryMode) (map[string]summaryRow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[string]summaryRow{}, nil
	}
	for attempt := range 2 {
		out, err := s.readSummariesByIDsOnce(ctx, ids, mode)
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return out, err
		}
	}
	return nil, driver.ErrHistory
}

func (s *Store) readSummariesByIDsOnce(ctx context.Context, ids []string, mode summaryMode) (map[string]summaryRow, error) {
	sr, err := s.openSummariesReader(ctx, mode)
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
	for attempt := range 2 {
		idle, err := s.checkBackgroundIdleOnce(ctx, key)
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return idle, err
		}
	}
	return false, driver.ErrHistory
}

func (s *Store) checkBackgroundIdleOnce(ctx context.Context, key driver.NativeKey) (bool, error) {
	db, err := s.openReadOnly(ctx, s.scope.SummariesPath(), "conversation_summaries")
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

func normalizeSummaryTitle(id string, row summaryRow) driver.Title {
	title := driver.DisplayTitle(row.title, row.preview)
	if title.Name == "New session" || title.Name == id {
		title.Name = ""
	}
	if title.FirstMessage == "New session" || title.FirstMessage == id {
		title.FirstMessage = ""
	}
	return title
}

// tryCachedTitle resolves a title without opening conversations/<id>.db when
// conversation_summaries.db already supplies a non-placeholder native title and
// this exact immutable (non-WAL) DB file version was previously verified.
func (s *Store) tryCachedTitle(r driver.TitleRequest, row summaryRow) (driver.Title, bool) {
	if row.isDesktop {
		return driver.Title{}, false
	}
	title := normalizeSummaryTitle(r.Key.ID, row)
	if title.Name == "" {
		return driver.Title{}, false
	}
	v, ok := s.getVerified(r.Key.ID)
	if !ok || !v.metaWithin1M {
		return driver.Title{}, false
	}
	convPath := s.scope.ConversationPath(r.Key.ID)
	walPath := convPath + "-wal"
	if _, err := os.Lstat(walPath); !os.IsNotExist(err) {
		return driver.Title{}, false
	}
	info, err := checkRegularOwned(convPath)
	if err != nil || !sameFileVersion(info, v.info) {
		return driver.Title{}, false
	}
	cwd, err := resolveCWD(v.blobCWD, row.cwd)
	if err != nil || (r.CWD != "" && cwd != r.CWD) {
		return driver.Title{}, false
	}
	if _, err := os.Lstat(walPath); !os.IsNotExist(err) {
		return driver.Title{}, false
	}
	return title, true
}

// DedupeTitleRequests filters requests owned by s, cleans CWD, and blanks
// keys that appear with conflicting CWDs so callers never misattribute titles.
func (s *Store) DedupeTitleRequests(reqs []driver.TitleRequest) []driver.TitleRequest {
	byID := make(map[string]driver.TitleRequest, len(reqs))
	order := make([]string, 0, len(reqs))
	for _, r := range reqs {
		if !s.scope.Owns(r.Key) {
			continue
		}
		if r.CWD != "" {
			r.CWD = filepath.Clean(r.CWD)
		}
		if prev, seen := byID[r.Key.ID]; seen {
			if prev.CWD != r.CWD {
				byID[r.Key.ID] = driver.TitleRequest{} // ambiguous; never re-add
			}
			continue
		}
		byID[r.Key.ID] = r
		order = append(order, r.Key.ID)
	}
	out := make([]driver.TitleRequest, 0, len(order))
	for _, id := range order {
		if r := byID[id]; r.Key.ID != "" {
			out = append(out, r)
		}
	}
	return out
}

// ReadTitles returns read-only display titles for the requested keys using
// targeted conversation_id IN (...) queries.
func (s *Store) ReadTitles(ctx context.Context, reqs []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	if ctx.Err() != nil || s.scope.Verify() != nil || len(reqs) == 0 {
		return nil
	}
	deduped := s.DedupeTitleRequests(reqs)
	if len(deduped) == 0 {
		return nil
	}
	ids := make([]string, len(deduped))
	for i, r := range deduped {
		ids[i] = r.Key.ID
	}
	summaries, err := s.readSummariesByIDs(ctx, ids, summaryTitles)
	if err != nil || s.scope.Verify() != nil || checkDirOwned(s.scope.ConversationsDir()) != nil {
		return nil
	}

	out := make(map[driver.NativeKey]driver.Title, len(ids))
	for _, r := range deduped {
		if ctx.Err() != nil {
			break
		}
		row := summaries[r.Key.ID]
		if row.parentID != "" || row.oversized || row.isDesktop {
			continue
		}
		if title, ok := s.tryCachedTitle(r, row); ok {
			out[r.Key] = title
			continue
		}
		if title := s.verifiedTitle(ctx, r, row); title != (driver.Title{}) {
			out[r.Key] = title
		}
	}
	if ctx.Err() != nil || s.scope.Verify() != nil || checkDirOwned(s.scope.ConversationsDir()) != nil {
		return nil
	}
	return out
}

func (s *Store) verifiedTitle(ctx context.Context, r driver.TitleRequest, row summaryRow) driver.Title {
	for attempt := range 2 {
		t, retry := s.verifiedTitleOnce(ctx, r, row)
		if !retry || attempt > 0 {
			return t
		}
	}
	return driver.Title{}
}

func (s *Store) verifiedTitleOnce(ctx context.Context, r driver.TitleRequest, row summaryRow) (driver.Title, bool) {
	db, cwd, blobCWD, metaWithin1M, err := s.openVerifiedConv(ctx, r.Key.ID, row, true)
	if err != nil {
		return driver.Title{}, errors.Is(err, errImmutableRace)
	}
	defer db.Close()
	if r.CWD != "" && cwd != r.CWD {
		return driver.Title{}, false
	}
	title := normalizeSummaryTitle(r.Key.ID, row)
	if title.Name == "" {
		// Bound the primary-key range even when no user input exists. Reject
		// oversized protobufs rather than decoding a partial or later prompt.
		var payload []byte
		err := db.QueryRowContext(ctx, `SELECT CASE WHEN octet_length(step_payload) <= ? THEN step_payload END
			FROM steps WHERE idx >= 0 AND idx < 32 AND step_type = ? ORDER BY idx LIMIT 1`,
			64<<10, stepUserInput).Scan(&payload)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return driver.Title{}, false
		}
		// The preview can change as the conversation progresses.
		if first := driver.DisplayTitle("", userStepText(msg(payload))); first.FirstMessage != "" {
			title = first
		}
	}
	if ctx.Err() != nil {
		return driver.Title{}, false
	}
	if err := db.verify(); err != nil {
		return driver.Title{}, errors.Is(err, errImmutableRace)
	}
	if db.immutable {
		s.rememberVerified(r.Key.ID, db.info, blobCWD, metaWithin1M)
	}
	return title, false
}

// verifyConversationMeta enforces the unified CLI storage identity contract on
// an opened conversations/<id>.db: trajectory_meta and steps must exist,
// source must equal CLI (17; Desktop 1 returns ErrNotFound), and cascade_id must match expectedID.
func verifyConversationMeta(ctx context.Context, db *roDB, expectedID string, titlesOnly bool) (string, bool, error) {
	if !db.tables["trajectory_meta"] {
		return "", false, fmt.Errorf("%w: missing trajectory_meta table", driver.ErrHistory)
	}
	var cascadeID sql.NullString
	var src sql.NullInt64
	var blob []byte
	var tooLarge bool
	hasMetaBlob := db.tables["trajectory_metadata_blob"]

	if hasMetaBlob {
		var query string
		if titlesOnly {
			query = fmt.Sprintf(`SELECT
				CASE WHEN octet_length(cascade_id) > %[1]d THEN NULL ELSE cascade_id END,
				CASE WHEN octet_length(source) > %[1]d THEN NULL ELSE source END,
				(SELECT CASE WHEN octet_length(data) > %[1]d THEN NULL ELSE data END FROM trajectory_metadata_blob WHERE id = 'main'),
				COALESCE(octet_length(cascade_id) > %[1]d OR octet_length(source) > %[1]d OR
					(SELECT octet_length(data) > %[1]d FROM trajectory_metadata_blob WHERE id = 'main'), 0)
				FROM trajectory_meta LIMIT 1`, maxTitleMetadata)
		} else {
			query = `SELECT cascade_id, source,
				(SELECT data FROM trajectory_metadata_blob WHERE id = 'main'), 0
				FROM trajectory_meta LIMIT 1`
		}
		if err := db.QueryRowContext(ctx, query).Scan(&cascadeID, &src, &blob, &tooLarge); err != nil {
			return "", false, fmt.Errorf("%w: trajectory metadata query failed: %v", driver.ErrHistory, err)
		}
	} else {
		query := "SELECT " + metadataColumns(titlesOnly, "cascade_id", "source") + " FROM trajectory_meta LIMIT 1"
		if err := db.QueryRowContext(ctx, query).Scan(&cascadeID, &src, &tooLarge); err != nil {
			return "", false, fmt.Errorf("%w: missing trajectory_meta row: %v", driver.ErrHistory, err)
		}
	}

	if tooLarge || !src.Valid {
		return "", false, fmt.Errorf("%w: invalid trajectory metadata", driver.ErrHistory)
	}
	if src.Int64 == sourceDesktop {
		return "", false, driver.ErrNotFound
	}
	if src.Int64 != sourceCLI {
		return "", false, fmt.Errorf("%w: unsupported trajectory source %d", driver.ErrHistory, src.Int64)
	}
	if !cascadeID.Valid || cascadeID.String != expectedID {
		return "", false, fmt.Errorf("%w: trajectory cascade_id mismatch", driver.ErrHistory)
	}
	if !db.tables["steps"] {
		return "", false, fmt.Errorf("%w: missing steps table", driver.ErrHistory)
	}
	metaWithin1M := len(cascadeID.String) <= maxTitleMetadata && len(blob) <= maxTitleMetadata
	if len(blob) == 0 {
		return "", metaWithin1M, nil
	}
	m := msg(blob)
	if w, ok := m.sub(1); ok {
		if p := fileURIToPath(w.text(1)); p != "" {
			return p, metaWithin1M, nil
		}
	}
	return fileURIToPath(m.text(7)), metaWithin1M, nil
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

func (s *Store) openVerifiedConv(ctx context.Context, id string, summary summaryRow, titlesOnly bool) (*roDB, string, string, bool, error) {
	if summary.isDesktop {
		return nil, "", "", false, driver.ErrNotFound
	}
	db, err := s.openReadOnly(ctx, s.scope.ConversationPath(id), "trajectory_meta", "steps", "trajectory_metadata_blob")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", "", false, driver.ErrNotFound
		}
		return nil, "", "", false, err
	}
	blobCWD, metaWithin1M, err := verifyConversationMeta(ctx, db, id, titlesOnly)
	if err != nil {
		_ = db.Close()
		return nil, "", "", false, err
	}
	cwd, err := resolveCWD(blobCWD, summary.cwd)
	if err != nil {
		_ = db.Close()
		return nil, "", "", false, err
	}
	return db, cwd, blobCWD, metaWithin1M, nil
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
	db, cwd, _, _, err := s.openVerifiedConv(ctx, key.ID, summary, false)
	if err != nil {
		return nil, "", summaryRow{}, false, err
	}
	return db, cwd, summary, hasSummary, nil
}

// VerifySession validates a native CLI conversation's identity, CLI source, and
// CWD consistency before resuming a writer, returning its display title if any.
func (s *Store) VerifySession(ctx context.Context, key driver.NativeKey, expectedCWD string) (string, error) {
	for attempt := range 2 {
		title, err := s.verifySessionOnce(ctx, key, expectedCWD)
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return title, err
		}
	}
	return "", driver.ErrHistory
}

func (s *Store) verifySessionOnce(ctx context.Context, key driver.NativeKey, expectedCWD string) (string, error) {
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
	for attempt := range 2 {
		err := s.probeMetadataOnce(ctx, key)
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return err
		}
	}
	return driver.ErrHistory
}

func (s *Store) probeMetadataOnce(ctx context.Context, key driver.NativeKey) error {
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

type walkConvEntry struct {
	info         os.FileInfo
	valid        bool
	blobCWD      string
	metaWithin1M bool
}

type walkCache struct {
	conv       map[string]walkConvEntry
	sumInfo    os.FileInfo
	sumMissing bool
	sumRows    map[string]summaryRow
	sumCovered map[string]bool
	onChanged  func(driver.NativeKey)
}

func (wc *walkCache) invalidateSummaries() {
	if wc == nil {
		return
	}
	wc.sumInfo = nil
	wc.sumMissing = false
	wc.sumRows = nil
	wc.sumCovered = nil
}

// verifySummarySnapshot revalidates a cached immutable (or missing)
// conversation_summaries.db snapshot at the end of a walk without opening
// SQLite. Any creation, deletion, replacement, ownership loss, modification,
// or WAL transition fails closed.
func verifySummarySnapshot(sumPath string, expectedInfo os.FileInfo, expectMissing bool) error {
	if _, err := os.Lstat(sumPath + "-wal"); !os.IsNotExist(err) {
		return fmt.Errorf("%w: %w: concurrent wal appeared during cached summary walk", driver.ErrHistory, errImmutableRace)
	}
	after, err := checkRegularOwned(sumPath)
	if expectMissing {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%w: %w: summaries database appeared during walk", driver.ErrHistory, errImmutableRace)
	}
	if err != nil || !sameFileVersion(expectedInfo, after) {
		return fmt.Errorf("%w: %w: summaries database changed during cached walk", driver.ErrHistory, errImmutableRace)
	}
	return nil
}

func (wc *walkCache) canReuseSummaries(sumPath string, ids []string) (map[string]summaryRow, bool) {
	if wc == nil || len(wc.sumCovered) == 0 && !wc.sumMissing {
		return nil, false
	}
	walPath := sumPath + "-wal"
	if _, err := os.Lstat(walPath); !os.IsNotExist(err) {
		return nil, false
	}
	info, err := checkRegularOwned(sumPath)
	if os.IsNotExist(err) {
		if wc.sumMissing {
			return map[string]summaryRow{}, true
		}
		return nil, false
	}
	if err != nil || wc.sumMissing || !sameFileVersion(info, wc.sumInfo) {
		return nil, false
	}
	for _, id := range ids {
		if !wc.sumCovered[id] {
			return nil, false
		}
	}
	return wc.sumRows, true
}

func (s *Store) probeConvFile(ctx context.Context, id string) (blobCWD string, metaWithin1M bool, info os.FileInfo, immutable bool, err error) {
	for attempt := range 2 {
		var db *roDB
		db, err = s.openReadOnly(ctx, s.scope.ConversationPath(id), "trajectory_meta", "steps", "trajectory_metadata_blob")
		if err != nil {
			return "", false, nil, false, err
		}
		blobCWD, metaWithin1M, err = verifyConversationMeta(ctx, db, id, false)
		verr := db.verify()
		info, immutable = db.info, db.immutable
		_ = db.Close()
		if err == nil {
			err = verr
		}
		if err == nil || attempt > 0 || !errors.Is(err, errImmutableRace) {
			return blobCWD, metaWithin1M, info, immutable, err
		}
	}
	return "", false, nil, false, driver.ErrHistory
}

func (s *Store) clearWalkCache(cache *walkCache) {
	if cache == nil {
		return
	}
	for id := range cache.conv {
		s.forgetVerified(id)
		if cache.onChanged != nil {
			cache.onChanged(s.scope.keyUnchecked(id))
		}
	}
	cache.conv = nil
}

func (s *Store) walkConversations(ctx context.Context, afterCursor string, cache *walkCache, visit func(driver.Metadata, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.scope.Verify(); err != nil {
		return err
	}
	// A cached walk may not need a summaries connection. Never let a
	// busy per-conversation probe look like a missing conversation.
	if !s.TryUse() {
		return driver.ErrBusy
	}
	defer s.EndUse()
	convDir := s.scope.ConversationsDir()
	if err := checkDirOwned(convDir); err != nil {
		if os.IsNotExist(err) {
			s.clearWalkCache(cache)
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
	type convItem struct {
		id string
		de fs.DirEntry
	}
	var items []convItem
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".db"); ok && ValidID(id) && (afterCursor == "" || id > afterCursor) {
			items = append(items, convItem{id: id, de: e})
		}
	}
	if len(items) == 0 {
		if afterCursor == "" {
			s.clearWalkCache(cache)
		}
		return ctx.Err()
	}
	slices.SortFunc(items, func(a, b convItem) int { return strings.Compare(a.id, b.id) })
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.id
	}

	var cachedSummaries map[string]summaryRow
	var sr *summariesReader
	var nextSumRows map[string]summaryRow
	var nextSumCovered map[string]bool
	var sumMissing bool
	reusedSummaries := false
	if cache != nil && afterCursor == "" {
		cachedSummaries, reusedSummaries = cache.canReuseSummaries(s.scope.SummariesPath(), ids)
	}
	if !reusedSummaries {
		cache.invalidateSummaries()
		sr, err = s.openSummariesReader(ctx, summaryWalk)
		if err != nil {
			return err
		}
		defer sr.close()
		if cache != nil && afterCursor == "" {
			if sr.db == nil {
				_, statErr := os.Lstat(s.scope.SummariesPath())
				sumMissing = os.IsNotExist(statErr)
			} else if sr.db.immutable {
				nextSumRows = make(map[string]summaryRow, len(ids))
				nextSumCovered = make(map[string]bool, len(ids))
			}
		}
	}

	var nextConv map[string]walkConvEntry
	if cache != nil && afterCursor == "" {
		nextConv = make(map[string]walkConvEntry, len(items))
	}

	type probeResult struct {
		valid        bool
		blobCWD      string
		modTime      time.Time
		info         os.FileInfo
		metaWithin1M bool
		cacheable    bool
	}

	stopped := false
	for start := 0; start < len(items) && !stopped; start += discoverPageSize {
		end := min(start+discoverPageSize, len(items))
		chunkItems := items[start:end]
		chunkIDs := ids[start:end]

		var summaries map[string]summaryRow
		if reusedSummaries {
			summaries = cachedSummaries
		} else {
			summaries = make(map[string]summaryRow, len(chunkIDs))
			if err := sr.readChunk(ctx, chunkIDs, summaries); err != nil {
				cache.invalidateSummaries()
				return err
			}
			if err := sr.verify(); err != nil {
				cache.invalidateSummaries()
				return err
			}
			if nextSumCovered != nil {
				for _, id := range chunkIDs {
					nextSumCovered[id] = true
					if row, ok := summaries[id]; ok {
						nextSumRows[id] = row
					}
				}
			}
		}

		for _, it := range chunkItems {
			if err := ctx.Err(); err != nil {
				return err
			}
			row := summaries[it.id]
			if row.parentID != "" || row.isDesktop {
				continue
			}
			var res probeResult
			cachedHit := false
			if cache != nil {
				if old, ok := cache.conv[it.id]; ok {
					convPath := s.scope.ConversationPath(it.id)
					if _, walErr := os.Lstat(convPath + "-wal"); os.IsNotExist(walErr) {
						if info, ierr := it.de.Info(); ierr == nil && info.Mode().IsRegular() &&
							fsutil.RequireOwned(info) == nil && sameFileVersion(info, old.info) {
							res = probeResult{
								valid:        old.valid,
								blobCWD:      old.blobCWD,
								modTime:      old.info.ModTime(),
								info:         old.info,
								metaWithin1M: old.metaWithin1M,
								cacheable:    true,
							}
							cachedHit = true
						}
					}
				}
			}
			if !cachedHit {
				blobCWD, metaWithin1M, info, immutable, perr := s.probeConvFile(ctx, it.id)
				if perr != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					// Cache stable immutable invalid files (e.g. Desktop/corrupt) until modified.
					if immutable && info != nil && !errors.Is(perr, errImmutableRace) {
						res = probeResult{valid: false, info: info, cacheable: true}
					}
				} else {
					res = probeResult{
						valid:        true,
						blobCWD:      blobCWD,
						modTime:      info.ModTime(),
						info:         info,
						metaWithin1M: metaWithin1M,
						cacheable:    immutable,
					}
				}
			}
			if res.cacheable {
				if nextConv != nil {
					nextConv[it.id] = walkConvEntry{
						info:         res.info,
						valid:        res.valid,
						blobCWD:      res.blobCWD,
						metaWithin1M: res.metaWithin1M,
					}
				}
				if res.valid {
					s.rememberVerified(it.id, res.info, res.blobCWD, res.metaWithin1M)
				} else {
					s.forgetVerified(it.id)
				}
			}
			if cache != nil && cache.onChanged != nil {
				if old, ok := cache.conv[it.id]; ok && (!res.cacheable || !sameFileVersion(old.info, res.info) || old.valid != res.valid || old.blobCWD != res.blobCWD) {
					cache.onChanged(s.scope.keyUnchecked(it.id))
				}
			}
			if !res.valid {
				continue
			}
			cwd, err := resolveCWD(res.blobCWD, row.cwd)
			if err != nil {
				continue
			}
			activityMs := row.activityMs
			if activityMs <= 0 && !res.modTime.IsZero() {
				activityMs = max(0, res.modTime.UnixMilli())
			}
			if err := visit(driver.Metadata{Key: s.scope.keyUnchecked(it.id), CWD: cwd}, activityMs); err != nil {
				if errors.Is(err, errStopWalk) {
					stopped = true
					break
				}
				return err
			}
		}
	}

	if reusedSummaries {
		if err := verifySummarySnapshot(s.scope.SummariesPath(), cache.sumInfo, cache.sumMissing); err != nil {
			cache.invalidateSummaries()
			return err
		}
	} else if sr != nil {
		if err := sr.verify(); err != nil {
			cache.invalidateSummaries()
			return err
		}
		if sr.db == nil && sumMissing {
			if err := verifySummarySnapshot(s.scope.SummariesPath(), nil, true); err != nil {
				cache.invalidateSummaries()
				return err
			}
		}
	}
	if err := s.scope.Verify(); err != nil {
		return err
	}
	if err := checkDirOwned(convDir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if cache != nil && afterCursor == "" && !stopped {
		for id := range cache.conv {
			if _, still := nextConv[id]; !still {
				s.forgetVerified(id)
				if cache.onChanged != nil {
					cache.onChanged(s.scope.keyUnchecked(id))
				}
			}
		}
		cache.conv = nextConv
		if !reusedSummaries {
			if sr != nil && sr.db != nil && sr.db.immutable {
				cache.sumInfo = sr.db.info
				cache.sumMissing = false
				cache.sumRows = nextSumRows
				cache.sumCovered = nextSumCovered
			} else {
				cache.sumInfo = nil
				cache.sumMissing = sumMissing
				cache.sumRows = nil
				cache.sumCovered = nil
			}
		}
	}
	return nil
}

// NewMetadataWalk returns an incremental metadata walker owned by one catalog
// scanner worker. Unchanged immutable conversation DBs and summaries are reused
// without reopening SQLite, while active WAL databases are always queried live.
func (s *Store) NewMetadataWalk(onChanged func(driver.NativeKey)) func(context.Context, func(driver.Metadata, int64, *driver.NativeKey) error) error {
	cache := &walkCache{onChanged: onChanged}
	return func(ctx context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		return s.walkConversations(ctx, "", cache, func(m driver.Metadata, at int64) error { return visit(m, at, nil) })
	}
}

// WalkMetadata performs a single-pass metadata scan of local CLI conversations.
func (s *Store) WalkMetadata(ctx context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
	return s.walkConversations(ctx, "", nil, func(m driver.Metadata, at int64) error { return visit(m, at, nil) })
}

// Discover lists CLI conversations using deterministic ascending-ID pagination,
// reading summaries only for candidate chunks needed to fill the page.
func (s *Store) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	if cursor != "" && !ValidID(cursor) {
		return driver.Page{}, driver.ErrHistory
	}
	var page driver.Page
	err := s.walkConversations(ctx, cursor, nil, func(m driver.Metadata, _ int64) error {
		if len(page.Entries) >= discoverPageSize {
			page.Next = page.Entries[len(page.Entries)-1].Key.ID
			return errStopWalk
		}
		page.Entries = append(page.Entries, m)
		return nil
	})
	return page, err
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
