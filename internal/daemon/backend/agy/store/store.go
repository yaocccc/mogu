package store

import (
	"bytes"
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
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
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
	maxVerifiedCache = 16384
)

var (
	ansiPattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	errStopWalk = errors.New("stop walk")
)

// PromptText is the same bounded user projection for live and stored input.
func PromptText(s string) string { return Sanitize(s, maxToolTextBytes) }

// hasNonEmptySanitized reports whether Sanitize(string(b), maxToolTextBytes)
// (optionally whitespace-trimmed) is non-empty without allocating a string copy
// for typical valid UTF-8 payloads. Matches msg.text's utf8.Valid gate.
func hasNonEmptySanitized(b []byte, trimSpace bool) bool {
	if len(b) == 0 || !utf8.Valid(b) {
		return false
	}
	for i := 0; i < len(b); {
		c := b[i]
		if c == '\x1b' {
			break
		}
		if c < utf8.RuneSelf {
			if (c >= 0x20 && c != 0x7f) || c == '\n' || c == '\t' {
				if !trimSpace || (c != ' ' && c != '\n' && c != '\t') {
					return true
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) && (!trimSpace || !unicode.IsSpace(r)) {
			return true
		}
		i += size
	}
	s := Sanitize(string(b), maxToolTextBytes)
	if trimSpace {
		return strings.TrimSpace(s) != ""
	}
	return s != ""
}

// Sanitize strips ANSI escape sequences and control characters (preserving
// newline and tab) and truncates safely on UTF-8 rune boundaries.
func Sanitize(s string, maxBytes int) string {
	limit := len(s)
	if maxBytes > 0 && limit > maxBytes {
		limit = maxBytes
	}
	clean := true
	i := 0
	for i < limit {
		c := s[i]
		if c < utf8.RuneSelf {
			if (c >= 0x20 && c != 0x7f) || c == '\n' || c == '\t' {
				i++
				continue
			}
			clean = false
			break
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			clean = false
			break
		}
		if maxBytes > 0 && i+size > maxBytes {
			break
		}
		i += size
	}
	if clean {
		return s[:i]
	}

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

// isCleanASCIIJSON reports whether raw is strictly printable ASCII JSON (with
// no \u/\b/\f/\r escapes, nesting depth <= 32, and all object keys <= 256
// bytes), allowing SanitizeJSON to avoid a full Unmarshal/Marshal round-trip.
func isCleanASCIIJSON(raw []byte) bool {
	inStr := false
	escaped := false
	depth := 0
	strStart := 0
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= utf8.RuneSelf || c == 0x7f {
			return false
		}
		if inStr {
			if escaped {
				if c == 'u' || c == 'b' || c == 'f' || c == 'r' {
					return false
				}
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c < 0x20 {
				return false
			}
			if c == '"' {
				inStr = false
				if i-strStart > 256 {
					for j := i + 1; j < len(raw); j++ {
						if raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\n' || raw[j] == '\r' {
							continue
						}
						if raw[j] == ':' {
							return false
						}
						break
					}
				}
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
			strStart = i + 1
		case '{', '[':
			depth++
			if depth > 32 {
				return false
			}
		case '}', ']':
			depth--
		default:
			if c < 0x20 && c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				return false
			}
		}
	}
	return !inStr && depth == 0
}

// SanitizeJSON parses valid JSON, recursively strips ANSI/control/Cf sequences
// from every decoded string key and value (catching JSON-escaped \u001b / \u202e),
// and re-marshals bounded to maxBytes.
func SanitizeJSON(raw []byte, maxBytes int) json.RawMessage {
	if len(raw) == 0 || (maxBytes > 0 && len(raw) > maxBytes) {
		return nil
	}
	if isCleanASCIIJSON(raw) && json.Valid(raw) {
		return json.RawMessage(bytes.Clone(raw))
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
		for i, elem := range x {
			x[i] = sanitizeJSONValue(elem, maxBytes, depth+1)
		}
		return x
	case map[string]any:
		var renamed map[string]any
		for k, val := range x {
			cleanK := Sanitize(k, 256)
			cleanV := sanitizeJSONValue(val, maxBytes, depth+1)
			if cleanK != k {
				if renamed == nil {
					renamed = make(map[string]any, len(x))
				}
				delete(x, k)
				renamed[cleanK] = cleanV
			} else {
				x[k] = cleanV
			}
		}
		for k, val := range renamed {
			x[k] = val
		}
		return x
	default:
		return v
	}
}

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

	verifiedMu sync.RWMutex
	verified   map[string]verifiedConv
}

func New(scope Scope) *Store  { return &Store{scope: scope} }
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
	db          *roDB
	mode        summaryMode
	hasParents  bool
	modTimeExpr string
	fields      string
	parentField string
}

func (s *Store) openSummariesReader(ctx context.Context, mode summaryMode) (*summariesReader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, err := openReadOnly(ctx, s.scope.SummariesPath(), "conversation_summaries", "conversation_parents")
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
		// Discovery never reads display title or preview, and only falls back to
		// raw_summary when workspace_uris is absent.
		rawExpr := "CASE WHEN workspace_uris = '' OR workspace_uris = '[]' THEN raw_summary ELSE NULL END"
		fields = "workspace_uris, parent_conversation_id, " + rawExpr + ", " + sourceExpr
	default:
		rawExpr := "CASE WHEN workspace_uris = '' OR workspace_uris = '[]' THEN raw_summary ELSE NULL END"
		fields = "title, preview, workspace_uris, parent_conversation_id, " + rawExpr + ", " + sourceExpr + ", 0"
	}
	return &summariesReader{
		db:          db,
		mode:        mode,
		hasParents:  db.tables["conversation_parents"],
		modTimeExpr: modTimeExpr,
		fields:      fields,
		parentField: metadataColumns(mode == summaryTitles, "parent_id"),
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
		if sr.mode == summaryWalk {
			err = rows.Scan(&id, &workspaces, &parent, &raw, &src, &modTime)
		} else {
			err = rows.Scan(&id, &title, &preview, &workspaces, &parent, &raw, &src, &tooLarge, &modTime)
		}
		if err != nil {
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
	summaries, err := s.readSummariesByIDs(ctx, ids, summaryTitles)
	if err != nil || s.scope.Verify() != nil || checkDirOwned(s.scope.ConversationsDir()) != nil {
		return nil
	}

	out := make(map[driver.NativeKey]driver.Title, len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		r := requests[id]
		row := summaries[id]
		if r.Key.ID == "" || row.parentID != "" || row.oversized || row.isDesktop {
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
	db, err := openReadOnly(ctx, s.scope.ConversationPath(id), "trajectory_meta", "steps", "trajectory_metadata_blob")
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
		db, err = openReadOnly(ctx, s.scope.ConversationPath(id), "trajectory_meta", "steps", "trajectory_metadata_blob")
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

func (s *Store) walkConversations(ctx context.Context, afterCursor string, cache *walkCache, visit func(driver.Metadata, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.scope.Verify(); err != nil {
		return err
	}
	convDir := s.scope.ConversationsDir()
	if err := checkDirOwned(convDir); err != nil {
		if os.IsNotExist(err) {
			if cache != nil {
				for id := range cache.conv {
					s.forgetVerified(id)
					if cache.onChanged != nil {
						cache.onChanged(s.scope.keyUnchecked(id))
					}
				}
				cache.conv = nil
			}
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
		if cache != nil && afterCursor == "" {
			for id := range cache.conv {
				s.forgetVerified(id)
				if cache.onChanged != nil {
					cache.onChanged(s.scope.keyUnchecked(id))
				}
			}
			cache.conv = nil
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
		ctxErr       error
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
				return err
			}
			if err := sr.verify(); err != nil {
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

	if sr != nil {
		if err := sr.verify(); err != nil {
			return err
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
			} else if sumMissing {
				cache.sumInfo = nil
				cache.sumMissing = true
				cache.sumRows = nil
				cache.sumCovered = nil
			} else {
				cache.sumInfo = nil
				cache.sumMissing = false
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
		convID:      key.ID,
		rich:        rich,
		afterID:     sp.After,
		throughID:   sp.Through,
		inSpan:      sp.After == "",
		foundAfter:  sp.After == "",
		h:           h,
		preCalls:    nil,
		calls:       nil,
		recordCount: 0,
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
	recordCount     int
	lastRecordID    string
	hasTargetRecord bool
	targetThrough   string
	targetSum       [sha256.Size]byte
	msgIdx          int

	records      []driver.Record
	items        []session.Item
	entries      []string
	pendingMedia []pendingUserMedia
	preCalls     map[string]bool
	calls        map[string]int
}

func (b *spanBuilder) recordHash() {
	b.h.Sum(b.targetSum[:0])
}

func (b *spanBuilder) stepIsRecord(id string) (emit bool) {
	if b.foundThrough {
		b.pastThrough = true
		return false
	}
	parent := b.lastRecordID
	b.lastRecordID = id
	b.recordCount++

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
	_ = parent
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
		return hasNonEmptySanitized(raw, true)
	}
	for _, part := range body.subs(3) {
		if raw, ok := part.bytes(1); ok && len(raw) > 0 && hasNonEmptySanitized(raw, true) {
			return true
		}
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
			_, hasMedia := body.first(9)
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
			_, hasMedia = body.first(9)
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
					if hasNonEmptySanitized(rawAns, false) {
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
					if rawThink, ok := body.bytes(3); ok && hasNonEmptySanitized(rawThink, false) {
						b.recordHash()
					}
				}
				for _, call := range body.subs(7) {
					if rawID, ok := call.bytes(1); ok && hasNonEmptySanitized(rawID, true) {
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
			if len(rawAns) > 0 && hasNonEmptySanitized(rawAns, false) {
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

		if b.foundThrough && len(rawAns) > 0 && hasNonEmptySanitized(rawAns, false) {
			b.stepIsRecord(fmt.Sprintf("step-%d-text", idx))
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
		} else if rawThink, ok := body.bytes(3); ok && hasNonEmptySanitized(rawThink, false) {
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
					b.preCalls[callID] = true
				}
				if b.hasTargetRecord {
					b.recordHash()
				}
				continue
			}
			if b.preCalls != nil && b.preCalls[callID] {
				if b.hasTargetRecord {
					b.recordHash()
				}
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
			}, fmt.Sprintf("step-%d", idx))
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
				b.preCalls[callID] = true
			}
			if b.hasTargetRecord {
				b.recordHash()
			}
			return
		}
		if b.preCalls != nil && b.preCalls[callID] {
			if b.hasTargetRecord {
				b.recordHash()
			}
			return
		}
		body, _ := p.sub(140)
		b.applyTool(idx, status, callID, call, body, errBytes)
	}
}

func (b *spanBuilder) applyTool(idx, status int64, callID string, call, body msg, errBytes []byte) {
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
	}, fmt.Sprintf("step-%d", idx))
}

func (b *spanBuilder) upsertTool(it session.Item, entryID string) {
	if pos, ok := b.calls[it.ID]; ok {
		if len(it.Arguments) == 0 {
			it.Arguments = b.items[pos].Arguments
		}
		b.items[pos] = it
		b.entries[pos] = entryID
		if b.hasTargetRecord {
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
