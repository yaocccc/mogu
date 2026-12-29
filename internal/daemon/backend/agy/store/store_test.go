package store_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

// Minimal protobuf wire encoder for synthetic Antigravity CLI store fixtures.
type pb []byte

func (p *pb) varint(v uint64) {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	*p = append(*p, buf[:n]...)
}

func (p pb) uint(num uint32, v uint64) pb {
	p.varint(uint64(num) << 3)
	p.varint(v)
	return p
}

func (p pb) bytes(num uint32, b []byte) pb {
	p.varint((uint64(num) << 3) | 2)
	p.varint(uint64(len(b)))
	return append(p, b...)
}

func (p pb) str(num uint32, s string) pb { return p.bytes(num, []byte(s)) }
func (p pb) msg(num uint32, m pb) pb     { return p.bytes(num, m) }

func makeUserStep(text string) []byte {
	return pb{}.uint(1, 14).uint(4, 3).msg(19, pb{}.str(2, text))
}

func makeUserMediaEntry(mime, path string) pb {
	m := pb{}.str(1, mime)
	if path != "" {
		m = m.str(5, path).str(25, path)
	}
	return m
}

func makeUserMediaStep(text string, media ...pb) []byte {
	body := pb{}
	if text != "" {
		body = body.str(2, text).msg(3, pb{}.str(1, text))
	}
	for _, m := range media {
		body = body.msg(9, m)
	}
	return pb{}.uint(1, 14).uint(4, 3).msg(19, body)
}

func makePlannerStep(thinking, answer string, calls ...pb) []byte {
	body := pb{}
	if answer != "" {
		body = body.str(1, answer)
	}
	if thinking != "" {
		body = body.str(3, thinking)
	}
	for _, c := range calls {
		body = body.msg(7, c)
	}
	return pb{}.uint(1, 15).uint(4, 3).msg(20, body)
}

func makeToolCallMeta(callID, name, argsJSON string) pb {
	return pb{}.str(1, callID).str(2, name).str(3, argsJSON)
}

func makeToolStep(callID, name, argsJSON, resultText string, status uint64) []byte {
	meta := pb{}.msg(4, makeToolCallMeta(callID, name, argsJSON))
	body := pb{}.msg(2, pb{}.str(1, resultText))
	return pb{}.uint(1, 132).uint(4, status).msg(5, meta).msg(140, body)
}

func makeCompactionStep(summary string) []byte {
	return pb{}.uint(1, 23).uint(4, 3).msg(30, pb{}.str(5, summary))
}

func makeMetaBlob(cwdURI string) []byte {
	return pb{}.msg(1, pb{}.str(1, cwdURI))
}

func createConvDB(t *testing.T, root, id, cwd string, source int, keepWAL bool) *sql.DB {
	t.Helper()
	dir := filepath.Join(root, "conversations")
	require.NoError(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE trajectory_meta (trajectory_id text PRIMARY KEY, cascade_id text, trajectory_type integer, source integer);
		CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob);
		CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, error_details blob, permissions blob, task_details blob, render_info blob, step_payload blob, step_format integer NOT NULL DEFAULT 0);
	`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO trajectory_meta VALUES ('traj-1', ?, 4, ?)`, id, source)
	require.NoError(t, err)
	if cwd != "" {
		_, err = db.Exec(`INSERT INTO trajectory_metadata_blob VALUES ('main', ?)`, []byte(makeMetaBlob("file://"+cwd)))
		require.NoError(t, err)
	}
	if !keepWAL {
		require.NoError(t, db.Close())
		return nil
	}
	return db
}

func createSummariesDB(t *testing.T, root string) *sql.DB {
	t.Helper()
	require.NoError(t, os.MkdirAll(root, 0700))
	db, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(t, err)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE conversation_summaries (
			conversation_id text PRIMARY KEY,
			title text NOT NULL DEFAULT '',
			preview text NOT NULL DEFAULT '',
			step_count integer NOT NULL DEFAULT 0,
			last_modified_time datetime NOT NULL DEFAULT '',
			workspace_uris text NOT NULL DEFAULT '',
			source text NOT NULL DEFAULT '',
			parent_conversation_id text NOT NULL DEFAULT '',
			not_fully_idle numeric NOT NULL DEFAULT 0,
			app_data_dir text NOT NULL DEFAULT 'antigravity-cli',
			raw_summary blob
		);
	`)
	require.NoError(t, err)
	return db
}

func TestStoreReadOnlyWALImmutableAndOrphanWAL(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	nsBefore := sc.Namespace()
	require.That(t, nsBefore != "", "expected non-empty namespace before dir exists")

	// Empty missing store: Discover returns empty page, ReadHistory returns ErrNotFound.
	st := store.New(sc)
	p, err := st.Discover(t.Context(), "")
	require.NoError(t, err)
	require.That(t, len(p.Entries) == 0 && p.Next == "", p)
	missingKey, err := sc.Key("conv-missing")
	require.NoError(t, err)
	_, err = st.ReadHistory(t.Context(), missingKey, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrNotFound), err)

	// Open active WAL writer and insert steps without closing (uncheckpointed WAL frames).
	wdb := createConvDB(t, root, "conv-1", "/work/proj", 17, true)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("hello \x1b[31magy\x1b[0m"))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 3, ?)`,
		makePlannerStep("thinking step", "hi from model", makeToolCallMeta("call-1", "run_command", `{"CommandLine":"echo ok"}`)))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 132, 3, ?)`,
		makeToolStep("call-1", "run_command", `{"CommandLine":"echo ok"}`, "Created At: 2026\nCompleted At: 2026\nok\n", 3))
	require.NoError(t, err)

	// Namespace stays identical after root directory creation.
	scAfter, err := store.NewScope(root)
	require.NoError(t, err)
	require.That(t, scAfter.Namespace() == nsBefore, nsBefore, scAfter.Namespace())

	// Active WAL read sees all uncommitted-checkpointed steps and leaves -shm untouched.
	shmPath := filepath.Join(root, "conversations", "conv-1.db-shm")
	shmBefore, err := os.Stat(shmPath)
	require.NoError(t, err)

	key1, err := sc.Key("conv-1")
	require.NoError(t, err)
	span, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, span.Err == nil, span)
	h := span.History
	require.That(t, h.CWD == "/work/proj" && len(h.Records) == 2, h)
	require.That(t, h.Records[0].ID == "step-0" && h.Records[0].Text == "hello agy", h.Records[0])
	require.That(t, h.Records[1].ID == "step-1-text" && h.Records[1].Parent == "step-0" && h.Records[1].Text == "hi from model", h.Records[1])
	require.That(t, h.Through == "step-1-text" && h.Fingerprint != "", h)
	// Tool call replaced placeholder with completed result and stripped Created At / Completed At headers.
	require.That(t, len(span.Items) == 3 && len(span.ItemEntries) == 3, span.Items)
	toolItem := span.Items[2]
	require.That(t, toolItem.Role == "tool" && toolItem.ToolID == "call-1" && toolItem.HasResult && !toolItem.Error && toolItem.Text == "ok\n", toolItem)

	shmAfter, err := os.Stat(shmPath)
	require.NoError(t, err)
	require.That(t, shmBefore.ModTime().Equal(shmAfter.ModTime()), "read-only WAL access modified -shm mtime")

	// Verify Span{Through: "step-0"} returns ONLY step-0 (never leaks step-1),
	// and Span{Through: "step-1-text"} retains trailing tool call-1 without dropping it.
	prefix0, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{Through: "step-0"}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(prefix0.Items) == 1 && prefix0.Items[0].ID == "step-0", prefix0.Items)
	fp0 := prefix0.History.Fingerprint

	prefix1, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{Through: "step-1-text"}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(prefix1.Items) == 3 && prefix1.Items[2].ID == "call-1" && prefix1.Items[2].HasResult, prefix1.Items)
	fp1 := prefix1.History.Fingerprint

	// Append compaction + second user turn + assistant reply while WAL is still live,
	// verify incremental ReadProjectedSpan(After, Through) partitions disjointly:
	// Turn 2 must include user + assistant WITHOUT duplicating Turn 1's call-1!
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 23, 3, ?)`, makeCompactionStep("summary"))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (4, 14, 3, ?)`, makeUserStep("second turn"))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (5, 15, 3, ?)`, makePlannerStep("", "second reply"))
	require.NoError(t, err)

	deltaSpan, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{After: "step-1-text", Through: "step-5-text"}, session.TimelinePreparation())
	require.NoError(t, err)
	delta := deltaSpan.History
	require.That(t, delta.Compacted && len(delta.Records) == 2 && delta.Records[0].ID == "step-4" && delta.Records[0].Parent == "step-1-text" && delta.Records[1].ID == "step-5-text", delta)
	require.That(t, len(deltaSpan.Items) == 2 &&
		deltaSpan.Items[0].Role == "user" && deltaSpan.Items[0].ID == "step-4" &&
		deltaSpan.Items[1].Role == "assistant" && deltaSpan.Items[1].ID == "step-5-text", deltaSpan.Items)

	// Incremental decode fingerprint must match full decode bit-for-bit,
	// and prefix fingerprints for step-0 / step-1-text must stay immutable across compaction & appends.
	fullAfter, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, delta.Fingerprint == fullAfter.History.Fingerprint, delta.Fingerprint, fullAfter.History.Fingerprint)
	require.That(t, len(prefix1.Items)+len(deltaSpan.Items) == len(fullAfter.Items), prefix1.Items, deltaSpan.Items, fullAfter.Items)

	check0, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{Through: "step-0", Fingerprint: fp0}, session.TimelinePreparation())
	require.NoError(t, err)
	check1, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{Through: "step-1-text", Fingerprint: fp1}, session.TimelinePreparation())
	require.NoError(t, err)
	checkEmpty, err := st.ReadProjectedSpan(t.Context(), key1, driver.Span{After: "step-1-text", Through: "step-1-text", Fingerprint: fp1}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(check0.Items) == 1 && len(check1.Items) == 3 &&
		len(checkEmpty.Items) == 0 && checkEmpty.History.Through == "step-1-text", check0, check1, checkEmpty)

	// Verify SanitizeJSON strips JSON-escaped ANSI and bidi control characters.
	san := store.SanitizeJSON([]byte(`{"cmd":"echo \u001b[31mred\u001b[0m \u202ehidden"}`), 4096)
	require.That(t, string(san) == `{"cmd":"echo red hidden"}`, string(san))

	// Close writer so WAL checkpoints cleanly, chmod conversations/ to 0500, verify immutable read creates ZERO files.
	require.NoError(t, wdb.Close())
	convDir := filepath.Join(root, "conversations")
	require.NoError(t, os.Chmod(convDir, 0500))
	t.Cleanup(func() { _ = os.Chmod(convDir, 0700) })
	closedHist, err := st.ReadHistory(t.Context(), key1, driver.Span{})
	require.NoError(t, err)
	require.That(t, len(closedHist.Records) == 4 && closedHist.Through == "step-5-text", closedHist)
	_, walErr := os.Stat(filepath.Join(convDir, "conv-1.db-wal"))
	_, shmErr := os.Stat(shmPath)
	require.That(t, os.IsNotExist(walErr) && os.IsNotExist(shmErr), "immutable read created sidecar files")

	// Orphaned -wal without -shm must fail closed with ErrHistory and create ZERO -shm file.
	require.NoError(t, os.Chmod(convDir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(convDir, "conv-1.db-wal"), []byte("orphan"), 0600))
	_, err = st.ReadHistory(t.Context(), key1, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)
	_, shmErr = os.Stat(shmPath)
	require.That(t, os.IsNotExist(shmErr), "orphan WAL read must not create -shm")
}

func TestStoreColdTitles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)
	var reqs []driver.TitleRequest
	for _, id := range []string{"missing", "empty", "preview", "named", "wrong", "duplicate", "mismatch", "desktop", "late", "large"} {
		db := createConvDB(t, root, id, "/proj", 17, true)
		idx := 1
		if id == "late" {
			idx = 10000
		}
		prompt := "first \x1b[31mprompt\x1b[0m"
		if id == "large" {
			prompt = strings.Repeat("x", 1<<20)
		}
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, step_payload) VALUES
			(0, 15, ?), (?, 14, ?), (?, 14, ?)`,
			makePlannerStep("private", "answer"), idx, makeUserStep(prompt), idx+1, makeUserStep("later"))
		require.NoError(t, err)
		if id == "mismatch" {
			_, err = db.Exec("UPDATE trajectory_meta SET cascade_id = 'other'")
			require.NoError(t, err)
		}
		require.NoError(t, db.Close())
		key, err := sc.Key(id)
		require.NoError(t, err)
		if id != "wrong" {
			reqs = append(reqs, driver.TitleRequest{Key: key, CWD: "/proj"})
		}
		if id == "wrong" || id == "duplicate" {
			reqs = append(reqs, driver.TitleRequest{Key: key, CWD: "/other"})
		}
	}
	db := createSummariesDB(t, root)
	_, err = db.Exec(`INSERT INTO conversation_summaries(conversation_id, preview, source) VALUES
		('empty', ' ', '17'), ('preview', 'mutable preview', '17'), ('wrong', 'private', '17'),
		('duplicate', 'private', '17'), ('desktop', 'private', '1');
		INSERT INTO conversation_summaries(conversation_id, title, preview, source) VALUES
		('named', 'Native title', 'mutable preview', '17')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	got := st.ReadTitles(t.Context(), reqs)
	require.That(t, len(got) == 4 && got[reqs[0].Key] == driver.DisplayTitle("", "first prompt") &&
		got[reqs[1].Key] == got[reqs[0].Key] && got[reqs[2].Key] == got[reqs[0].Key] &&
		got[reqs[3].Key].Name == "Native title", got)
}

func TestStoreColdTitleMetadata(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)
	var reqs []driver.TitleRequest
	for _, id := range []string{"placeholder", "broken", "oversized", "summary"} {
		db := createConvDB(t, root, id, "/proj", 17, true)
		switch id {
		case "placeholder":
			_, err = db.Exec(`INSERT INTO steps(idx, step_type, step_payload) VALUES(0, 14, ?)`, makeUserStep("actual prompt"))
		case "broken":
			_, err = db.Exec(`ALTER TABLE trajectory_metadata_blob RENAME COLUMN data TO other`)
		case "oversized":
			_, err = db.Exec(`UPDATE trajectory_metadata_blob SET data = zeroblob(2097152)`)
		}
		require.NoError(t, err)
		require.NoError(t, db.Close())
		key, err := sc.Key(id)
		require.NoError(t, err)
		reqs = append(reqs, driver.TitleRequest{Key: key, CWD: "/proj"})
	}
	db := createSummariesDB(t, root)
	_, err = db.Exec(`INSERT INTO conversation_summaries(conversation_id, title, preview, workspace_uris, raw_summary) VALUES
		('placeholder', 'New session', 'placeholder', '', NULL),
		('broken', 'not verified', '', '["file:///proj"]', NULL),
		('oversized', 'not verified', '', '["file:///proj"]', NULL),
		('summary', 'not verified', '', '', zeroblob(2097152))`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	got := st.ReadTitles(t.Context(), reqs)
	require.That(t, len(got) == 1 && got[reqs[0].Key] == driver.DisplayTitle("", "actual prompt"), got)
	span, err := st.ReadProjectedSpan(t.Context(), reqs[0].Key, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, span.Name == "", span.Name)
	name, err := st.VerifySession(t.Context(), reqs[0].Key, "/proj")
	require.NoError(t, err)
	require.That(t, name == "", name)
}

func TestStoreDiscoveryTitlesDesktopRejectionAndErrors(t *testing.T) {
	// Desktop root (~/.gemini/antigravity) must be rejected.
	_, err := store.NewScope(filepath.Join(t.TempDir(), "antigravity"))
	require.That(t, errors.Is(err, store.ErrDesktopStore), err)

	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	// Seed 2 CLI conversations, 1 subagent child, 1 desktop-source DB, 1 corrupt DB.
	createConvDB(t, root, "cli-a", "/proj/a", 17, false)
	createConvDB(t, root, "cli-b", "/proj/b", 17, false)
	createConvDB(t, root, "child-c", "/proj/a", 17, false)
	createConvDB(t, root, "desk-d", "/proj/d", 1, false)
	require.NoError(t, os.WriteFile(filepath.Join(root, "conversations", "corrupt-e.db"), []byte("not-sqlite"), 0600))

	sdb := createSummariesDB(t, root)
	_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, preview, workspace_uris, parent_conversation_id, not_fully_idle) VALUES
		('cli-a', 'Alpha Title', 'alpha preview', '["file:///proj/a"]', '', 0),
		('cli-b', '', 'beta preview', '["file:///proj/b"]', '', 1),
		('child-c', 'Subagent', '', '["file:///proj/a"]', 'cli-a', 0),
		('desk-d', 'Desktop With Summary', '', '["file:///proj/d"]', '', 0),
		('corrupt-e', 'Corrupt With Summary', '', '["file:///proj/e"]', '', 0),
		('remote-desktop-only', 'Desktop Only', '', '["file:///proj/x"]', '', 0)
	`)
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	page, err := st.Discover(t.Context(), "")
	require.NoError(t, err)
	var ids []string
	for _, e := range page.Entries {
		ids = append(ids, e.Key.ID)
	}
	// Only CLI conversations with local DBs (excluding subagent child, desktop source, corrupt DB, and summary-only rows).
	require.That(t, strings.Join(ids, ",") == "cli-a,cli-b", ids)

	// Titles and BackgroundIdle.
	ka, _ := sc.Key("cli-a")
	kb, _ := sc.Key("cli-b")
	foreign := ka
	foreign.Namespace += "-other"
	reqs := []driver.TitleRequest{{Key: foreign}, {Key: ka}, {Key: kb}, {Key: foreign}}
	for _, id := range []string{"child-c", "desk-d", "corrupt-e", "remote-desktop-only"} {
		key, err := sc.Key(id)
		require.NoError(t, err)
		reqs = append(reqs, driver.TitleRequest{Key: key})
	}
	titles := st.ReadTitles(t.Context(), reqs)
	require.That(t, len(titles) == 2, "foreign key shared a title", titles)
	require.That(t, titles[ka].Name == "Alpha Title" && titles[kb].FirstMessage == "beta preview", titles)

	idleA, err := st.CheckBackgroundIdle(t.Context(), ka)
	require.NoError(t, err)
	require.That(t, idleA, "cli-a should be background idle")
	idleB, err := st.CheckBackgroundIdle(t.Context(), kb)
	require.NoError(t, err)
	require.That(t, !idleB, "cli-b has not_fully_idle=1 and must not report background idle")

	// Desktop-source DB must be rejected on ReadHistory.
	kd, _ := sc.Key("desk-d")
	_, err = st.ReadHistory(t.Context(), kd, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrNotFound), err)

	// Corrupt DB must return ErrHistory.
	ke, _ := sc.Key("corrupt-e")
	_, err = st.ReadHistory(t.Context(), ke, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	// Canceled context must immediately return context.Canceled.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = st.Discover(canceled, "")
	require.That(t, errors.Is(err, context.Canceled), err)
	_, err = st.ReadHistory(canceled, ka, driver.Span{})
	require.That(t, errors.Is(err, context.Canceled), err)
}

func TestStoreBackgroundIdleFailClosed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)
	k, err := sc.Key("conv-idle")
	require.NoError(t, err)

	// 1. Missing conversation_summaries.db -> fail closed with ErrHistory (never idle).
	idle, err := st.CheckBackgroundIdle(t.Context(), k)
	require.That(t, !idle && errors.Is(err, driver.ErrHistory), idle, err)

	// 2. Empty DB missing conversation_summaries table -> fail closed with ErrHistory.
	require.NoError(t, os.MkdirAll(root, 0o700))
	sumPath := filepath.Join(root, "conversation_summaries.db")
	db, err := sql.Open("sqlite", sumPath)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE other (id text PRIMARY KEY)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	idle, err = st.CheckBackgroundIdle(t.Context(), k)
	require.That(t, !idle && errors.Is(err, driver.ErrHistory), idle, err)

	// 3. Table exists but missing not_fully_idle column -> fail closed with ErrHistory.
	require.NoError(t, os.Remove(sumPath))
	db, err = sql.Open("sqlite", sumPath)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE conversation_summaries (conversation_id text PRIMARY KEY, source text)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO conversation_summaries VALUES ('conv-idle', '17')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	idle, err = st.CheckBackgroundIdle(t.Context(), k)
	require.That(t, !idle && errors.Is(err, driver.ErrHistory), idle, err)

	// 4. Schema valid: missing row -> false, nil; NULL -> false, nil; 1 -> false, nil; Desktop -> ErrNotFound; 0 -> true, nil.
	require.NoError(t, os.Remove(sumPath))
	db, err = sql.Open("sqlite", sumPath)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE conversation_summaries (conversation_id text PRIMARY KEY, source text, not_fully_idle integer)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO conversation_summaries VALUES
		('conv-null', '17', NULL),
		('conv-busy', '17', 1),
		('conv-desk', '1', 0),
		('conv-ok', '17', 0)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	idle, err = st.CheckBackgroundIdle(t.Context(), k)
	require.That(t, !idle && err == nil, idle, err)

	kNull, _ := sc.Key("conv-null")
	idle, err = st.CheckBackgroundIdle(t.Context(), kNull)
	require.That(t, !idle && err == nil, idle, err)

	kBusy, _ := sc.Key("conv-busy")
	idle, err = st.CheckBackgroundIdle(t.Context(), kBusy)
	require.That(t, !idle && err == nil, idle, err)

	kDesk, _ := sc.Key("conv-desk")
	idle, err = st.CheckBackgroundIdle(t.Context(), kDesk)
	require.That(t, !idle && errors.Is(err, driver.ErrNotFound), idle, err)

	kOK, _ := sc.Key("conv-ok")
	idle, err = st.CheckBackgroundIdle(t.Context(), kOK)
	require.That(t, idle && err == nil, idle, err)
}

func TestStoreUnifiedIdentityCWDWalkAndInterruptedCursor(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	// Valid conversation with aborted mid-tool Turn 1 (no assistant answer) + Turn 2.
	db := createConvDB(t, root, "conv-abort", "/proj/ok", 17, true)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("run tool"))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 3, ?)`,
		makePlannerStep("let me try", "", makeToolCallMeta("t1", "run_command", `{"cmd":"sleep"}`)))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 132, 6, ?)`,
		makeToolStep("t1", "run_command", `{"cmd":"sleep"}`, "cancelled", 6))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 14, 3, ?)`, makeUserStep("try again"))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (4, 15, 3, ?)`, makePlannerStep("", "recovered"))
	require.NoError(t, err)
	require.NoError(t, db.Close())

	kAbort, _ := sc.Key("conv-abort")
	part1, err := st.ReadProjectedSpan(t.Context(), kAbort, driver.Span{Through: "step-0"}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(part1.Items) == 3 &&
		part1.Items[0].ID == "step-0" &&
		part1.Items[1].Thinking == "let me try" &&
		part1.Items[2].ID == "t1" && part1.Items[2].Error, part1.Items)

	part2, err := st.ReadProjectedSpan(t.Context(), kAbort, driver.Span{After: "step-0"}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(part2.Items) == 2 &&
		part2.Items[0].ID == "step-3" &&
		part2.Items[1].ID == "step-4-text", part2.Items)

	// Missing trajectory_meta row, mismatched cascade_id, wrong source, and CWD conflict must all fail closed.
	dbNoMeta := createConvDB(t, root, "conv-nometa", "/proj/ok", 17, true)
	_, err = dbNoMeta.Exec(`DELETE FROM trajectory_meta`)
	require.NoError(t, err)
	require.NoError(t, dbNoMeta.Close())
	kNoMeta, _ := sc.Key("conv-nometa")
	_, err = st.ReadHistory(t.Context(), kNoMeta, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	dbBadID := createConvDB(t, root, "conv-badid", "/proj/ok", 17, true)
	_, err = dbBadID.Exec(`UPDATE trajectory_meta SET cascade_id = 'other-id'`)
	require.NoError(t, err)
	require.NoError(t, dbBadID.Close())
	kBadID, _ := sc.Key("conv-badid")
	_, err = st.VerifySession(t.Context(), kBadID, "/proj/ok")
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	createConvDB(t, root, "conv-badsrc", "/proj/ok", 99, false)
	kBadSrc, _ := sc.Key("conv-badsrc")
	err = st.ProbeMetadata(t.Context(), kBadSrc)
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	// Late tool step resolving a tool declared before span.After must not duplicate
	// during incremental Span{After: ...} reads.
	dbLate := createConvDB(t, root, "conv-late-tool", "/proj/ok", 17, true)
	_, err = dbLate.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("turn 1"))
	require.NoError(t, err)
	_, err = dbLate.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 3, ?)`,
		makePlannerStep("", "", makeToolCallMeta("c-pre", "run_command", `{"cmd":"ls"}`)))
	require.NoError(t, err)
	_, err = dbLate.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 3, ?)`, makePlannerStep("", "working"))
	require.NoError(t, err)
	_, err = dbLate.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 14, 3, ?)`, makeUserStep("turn 2"))
	require.NoError(t, err)
	_, err = dbLate.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (4, 132, 3, ?)`,
		makeToolStep("c-pre", "run_command", "", "late-done", 3))
	require.NoError(t, err)
	require.NoError(t, dbLate.Close())

	kLate, _ := sc.Key("conv-late-tool")
	incLate, err := st.ReadProjectedSpan(t.Context(), kLate, driver.Span{After: "step-2-text"}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(incLate.Items) == 1 && incLate.Items[0].ID == "step-3", incLate.Items)

	// Child present only in conversation_parents (without conversation_summaries row) must be filtered out.
	createConvDB(t, root, "conv-parent-only", "/proj/ok", 17, false)
	createConvDB(t, root, "conv-conflict", "/proj/blob", 17, false)
	sdb := createSummariesDB(t, root)
	_, err = sdb.Exec(`CREATE TABLE conversation_parents (conversation_id text PRIMARY KEY, parent_id text)`)
	require.NoError(t, err)
	_, err = sdb.Exec(`INSERT INTO conversation_parents VALUES ('conv-parent-only', 'conv-abort')`)
	require.NoError(t, err)
	_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, not_fully_idle) VALUES
		('conv-abort', 'Abort Title', '["file:///proj/ok"]', '17', 0),
		('conv-conflict', 'Bad CWD', '["file:///proj/other"]', '17', 0)`)
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	kParentOnly, _ := sc.Key("conv-parent-only")
	require.That(t, errors.Is(st.ProbeMetadata(t.Context(), kParentOnly), driver.ErrNotFound), "parent-only child must be ErrNotFound")

	kConflict, _ := sc.Key("conv-conflict")
	_, err = st.ReadHistory(t.Context(), kConflict, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	// VerifySession enforces expected CWD and returns title when consistent.
	title, err := st.VerifySession(t.Context(), kAbort, "/proj/ok")
	require.NoError(t, err)
	require.That(t, title == "Abort Title", title)
	_, err = st.VerifySession(t.Context(), kAbort, "/proj/wrong")
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	// WalkMetadata visits only valid top-level CLI conversations and ProbeMetadata matches.
	var walked []string
	err = st.WalkMetadata(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
		walked = append(walked, m.Key.ID)
		return nil
	})
	require.NoError(t, err)
	require.That(t, strings.Join(walked, ",") == "conv-abort,conv-late-tool", walked)
	require.NoError(t, st.ProbeMetadata(t.Context(), kAbort))
	require.That(t, errors.Is(st.ProbeMetadata(t.Context(), kConflict), driver.ErrHistory), "conflict probe must fail")
}

func TestStoreUserImagesAndSidecarSecurity(t *testing.T) {
	pngRaw, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	require.NoError(t, err)
	gifRaw, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	require.NoError(t, err)
	jpegRaw := []byte{0xff, 0xd8, 0xff, 0xd9}
	webpRaw := []byte{'R', 'I', 'F', 'F', 4, 0, 0, 0, 'W', 'E', 'B', 'P'}

	for _, tc := range []struct {
		mime string
		raw  []byte
		ok   bool
	}{
		{"image/png", pngRaw, true},
		{"image/gif", gifRaw, true},
		{"image/jpeg", jpegRaw, true},
		{"image/webp", webpRaw, true},
		{"image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), false},
		{"image/png", jpegRaw, false},
		{"text/plain", pngRaw, false},
	} {
		b64 := base64.StdEncoding.EncodeToString(tc.raw)
		require.That(t, store.ValidEncodedImage(tc.mime, b64) == tc.ok, tc.mime, tc.ok)
	}
	require.That(t, !store.ValidEncodedImage("image/png", "not-base64!"), "invalid base64 accepted")

	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	writeSidecar := func(convID, name string, data []byte) string {
		dir := filepath.Join(sc.Root(), "brain", convID, ".user_uploaded")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, data, 0o600))
		return p
	}

	convID := "conv-images"
	pngPath := writeSidecar(convID, "uploaded_0.png", pngRaw)
	webpPath := writeSidecar(convID, "uploaded_1.webp", webpRaw)
	// Relocated prefix (e.g. restored backup from another HOME) must still resolve strictly inside sc.Root().
	relocatedGIFPath := filepath.Join("/old/home/.gemini/antigravity-cli/brain", convID, ".user_uploaded", "uploaded_2.gif")
	_ = writeSidecar(convID, "uploaded_2.gif", gifRaw)

	// Prepare adversarial sidecars to ensure none can be read or leaked.
	otherPath := writeSidecar("other-conv", "other.png", pngRaw)
	outsideFile := filepath.Join(sc.Root(), "outside.png")
	require.NoError(t, os.WriteFile(outsideFile, pngRaw, 0o600))
	symlinkPath := filepath.Join(sc.Root(), "brain", convID, ".user_uploaded", "link.png")
	require.NoError(t, os.Symlink(outsideFile, symlinkPath))
	svgPath := writeSidecar(convID, "vector.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	badMagicPath := writeSidecar(convID, "fake.png", jpegRaw)

	db := createConvDB(t, root, convID, "/work/img", 17, true)
	// Turn 1: text + PNG + WebP + relocated GIF.
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`,
		makeUserMediaStep("check screenshots",
			makeUserMediaEntry("image/png", pngPath),
			makeUserMediaEntry("image/webp", webpPath),
			makeUserMediaEntry("image/gif", relocatedGIFPath),
		))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 3, ?)`,
		makePlannerStep("", "looks good"))
	require.NoError(t, err)

	// Turn 2: image-only user turn (empty text).
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 14, 3, ?)`,
		makeUserMediaStep("", makeUserMediaEntry("image/png", pngPath)))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 15, 3, ?)`,
		makePlannerStep("", "image-only reply"))
	require.NoError(t, err)

	// Turn 3: adversarial & degraded media entries must all degrade to [image unavailable] without leaking paths.
	_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (4, 14, 3, ?)`,
		makeUserMediaStep("security check",
			makeUserMediaEntry("image/png", filepath.Join(sc.Root(), "brain", convID, ".user_uploaded", "missing.png")),
			makeUserMediaEntry("image/png", otherPath),
			makeUserMediaEntry("image/png", outsideFile),
			makeUserMediaEntry("image/png", filepath.Join(sc.Root(), "brain", convID, ".user_uploaded", "..", "..", "other-conv", ".user_uploaded", "other.png")),
			makeUserMediaEntry("image/png", symlinkPath),
			makeUserMediaEntry("image/svg+xml", svgPath),
			makeUserMediaEntry("image/png", badMagicPath),
		))
	require.NoError(t, err)
	require.NoError(t, db.Close())

	key, err := sc.Key(convID)
	require.NoError(t, err)
	span, err := st.ReadProjectedSpan(t.Context(), key, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(span.Items) == 5 && span.MessageCount == 5 && len(span.History.Records) == 5, span)

	// Turn 1 assertions.
	u1 := span.Items[0]
	require.That(t, u1.Role == "user" && u1.Text == "check screenshots" && len(u1.Images) == 3, u1)
	require.That(t, u1.Images[0].MimeType == "image/png" && u1.Images[0].Data == base64.StdEncoding.EncodeToString(pngRaw), u1.Images[0])
	require.That(t, u1.Images[1].MimeType == "image/webp" && u1.Images[1].Data == base64.StdEncoding.EncodeToString(webpRaw), u1.Images[1])
	require.That(t, u1.Images[2].MimeType == "image/gif" && u1.Images[2].Data == base64.StdEncoding.EncodeToString(gifRaw), u1.Images[2])
	require.That(t, span.History.Records[0].Text == "check screenshots", span.History.Records[0])

	// Turn 2 (image-only) assertions.
	u2 := span.Items[2]
	require.That(t, u2.Role == "user" && u2.Text == "" && len(u2.Images) == 1 && u2.Images[0].MimeType == "image/png", u2)
	require.That(t, span.History.Records[2].ID == "step-2" && span.History.Records[2].Role == "user" && span.History.Records[2].Text == "", span.History.Records[2])

	// Turn 3 (adversarial & degraded) assertions: zero images attached, 7 markers, plain Record.Text, zero path leak.
	u3 := span.Items[4]
	wantDegraded := "security check" + strings.Repeat("\n[image unavailable]", 7)
	require.That(t, len(u3.Images) == 0 && u3.Text == wantDegraded, u3)
	require.That(t, span.History.Records[4].Text == "security check", span.History.Records[4])
	require.That(t, !strings.Contains(u3.Text, sc.Root()) && !strings.Contains(u3.Text, ".user_uploaded"), u3.Text)
}

func TestStoreIncrementalWalkCacheInvalidationAndReadTitles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	createConvDB(t, root, "conv-a", "/proj/a", 17, false)
	createConvDB(t, root, "conv-b", "/proj/b", 17, false)
	createConvDB(t, root, "conv-c", "/proj/c", 17, false)
	// Oversized metadata blob (>1 MiB): valid for discovery, must still be rejected by ReadTitles.
	dbBig := createConvDB(t, root, "conv-big", "/proj/big", 17, true)
	_, err = dbBig.Exec(`UPDATE trajectory_metadata_blob SET data = zeroblob(1500000)`)
	require.NoError(t, err)
	require.NoError(t, dbBig.Close())

	sdb := createSummariesDB(t, root)
	_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle) VALUES
		('conv-a', 'Title A', '["file:///proj/a"]', '17', '', 0),
		('conv-b', 'Title B', '["file:///proj/b"]', '17', '', 0),
		('conv-c', 'Title C', '["file:///proj/c"]', '17', '', 0),
		('conv-big', 'Title Big', '["file:///proj/big"]', '17', '', 0)`)
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	var forgotten []string
	walk := st.NewMetadataWalk(func(k driver.NativeKey) { forgotten = append(forgotten, k.ID) })
	collect := func() map[string]string {
		t.Helper()
		got := map[string]string{}
		err := walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			got[m.Key.ID] = m.CWD
			return nil
		})
		require.NoError(t, err)
		return got
	}

	// Pass 1 (cold) & Pass 2 (warm cache hit).
	got1 := collect()
	require.That(t, len(got1) == 4 && got1["conv-a"] == "/proj/a" && got1["conv-b"] == "/proj/b" && got1["conv-c"] == "/proj/c" && got1["conv-big"] == "/proj/big", got1)
	require.That(t, len(forgotten) == 0, forgotten)

	got2 := collect()
	require.That(t, len(got2) == 4 && got2["conv-a"] == "/proj/a", got2)
	require.That(t, len(forgotten) == 0, forgotten)

	// ReadTitles reuses verified metadata for conv-a, still rejects conv-big (>1 MiB metadata blob).
	ka, _ := sc.Key("conv-a")
	kbig, _ := sc.Key("conv-big")
	titles := st.ReadTitles(t.Context(), []driver.TitleRequest{
		{Key: ka, CWD: "/proj/a"},
		{Key: kbig, CWD: "/proj/big"},
	})
	require.That(t, len(titles) == 1 && titles[ka].Name == "Title A", titles)

	// Modify conv-b CWD on disk (and summary) -> cache invalidates and fires onChanged.
	dbB, err := sql.Open("sqlite", filepath.Join(root, "conversations", "conv-b.db"))
	require.NoError(t, err)
	_, err = dbB.Exec(`UPDATE trajectory_metadata_blob SET data = ? WHERE id = 'main'`, []byte(makeMetaBlob("file:///proj/b-new")))
	require.NoError(t, err)
	require.NoError(t, dbB.Close())
	sdb, err = sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(t, err)
	_, err = sdb.Exec(`UPDATE conversation_summaries SET workspace_uris = '["file:///proj/b-new"]' WHERE conversation_id = 'conv-b'`)
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	got3 := collect()
	require.That(t, got3["conv-b"] == "/proj/b-new", got3)
	require.That(t, len(forgotten) == 1 && forgotten[0] == "conv-b", forgotten)

	// Delete conv-c -> removed from walk and fires onChanged.
	forgotten = nil
	require.NoError(t, os.Remove(filepath.Join(root, "conversations", "conv-c.db")))
	got4 := collect()
	_, hasC := got4["conv-c"]
	require.That(t, !hasC && len(forgotten) == 1 && forgotten[0] == "conv-c", got4, forgotten)

	// Active WAL conversation is discovered live without closing its writer.
	wdb := createConvDB(t, root, "conv-live", "/proj/live", 17, true)
	defer wdb.Close()
	got5 := collect()
	require.That(t, got5["conv-live"] == "/proj/live", got5)

	// Summary parent update hides conv-a even when conv-a.db itself is unchanged.
	sdb, err = sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(t, err)
	_, err = sdb.Exec(`UPDATE conversation_summaries SET parent_conversation_id = 'conv-b' WHERE conversation_id = 'conv-a'`)
	require.NoError(t, err)
	require.NoError(t, sdb.Close())
	got6 := collect()
	_, hasA := got6["conv-a"]
	require.That(t, !hasA, got6)

	// Tampered conv-b (mismatched cascade_id) is rejected by ReadTitles despite prior verification.
	dbB, err = sql.Open("sqlite", filepath.Join(root, "conversations", "conv-b.db"))
	require.NoError(t, err)
	_, err = dbB.Exec(`UPDATE trajectory_meta SET cascade_id = 'hijacked'`)
	require.NoError(t, err)
	require.NoError(t, dbB.Close())
	kb, _ := sc.Key("conv-b")
	tampered := st.ReadTitles(t.Context(), []driver.TitleRequest{{Key: kb, CWD: "/proj/b-new"}})
	require.That(t, len(tampered) == 0, tampered)
}

func TestStoreImagesNewestFirstDeferredAndSpanFingerprints(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	convID := "conv-big-images"
	upDir := filepath.Join(sc.Root(), "brain", convID, ".user_uploaded")
	require.NoError(t, os.MkdirAll(upDir, 0o700))

	makePNG := func(size int, tag byte) []byte {
		buf := make([]byte, size)
		copy(buf, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
		buf[8], buf[size-1] = tag, ^tag
		return buf
	}

	// Turns 1..16 total 63 MiB. Turn 17 fills the eager budget exactly;
	// turn 0 makes the prefix before turn 17 exceed it by one byte.
	db := createConvDB(t, root, convID, "/work/bigimg", 17, true)
	var firstPath string
	middlePNG := makePNG(4<<20, 1)
	extraPNG := makePNG(300<<10, 99)
	endpoints := map[int][]byte{
		0:  makePNG(1<<20+1, 0),
		17: makePNG(1<<20-len(extraPNG), 17),
	}
	extraPath := filepath.Join(upDir, "img_extra.png")
	require.NoError(t, os.WriteFile(extraPath, extraPNG, 0o600))

	idx := 0
	for turn := range 18 {
		p := filepath.Join(upDir, fmt.Sprintf("img_%02d.png", turn))
		if turn == 0 {
			firstPath = p
		}
		data := endpoints[turn]
		if data == nil {
			data = middlePNG
			if turn == 16 {
				data = data[:3<<20]
			}
			data[8] = byte(turn)
		}
		require.NoError(t, os.WriteFile(p, data, 0o600))

		entries := []pb{makeUserMediaEntry("image/png", p)}
		if turn == 17 {
			entries = append(entries, makeUserMediaEntry("image/png", extraPath))
		}
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 14, 3, ?)`,
			idx, makeUserMediaStep(fmt.Sprintf("turn %d", turn), entries...))
		require.NoError(t, err)
		idx++
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 15, 3, ?)`,
			idx, makePlannerStep("think", fmt.Sprintf("reply %d", turn), makeToolCallMeta(fmt.Sprintf("call-%d", turn), "read_file", `{"path":"a.go"}`)))
		require.NoError(t, err)
		idx++
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 132, 3, ?)`,
			idx, makeToolStep(fmt.Sprintf("call-%d", turn), "read_file", "", fmt.Sprintf("out %d", turn), 3))
		require.NoError(t, err)
		idx++
	}
	require.NoError(t, db.Close())

	key, err := sc.Key(convID)
	require.NoError(t, err)

	// 1. Direct (non-deferred) full read prioritizes newest images over oldest when exceeding 64 MiB.
	eager, err := st.ReadProjectedSpan(t.Context(), key, driver.Span{}, session.TimelinePreparation())
	require.NoError(t, err)
	var firstUser, secondUser, lastUser session.Item
	for _, it := range eager.Items {
		if it.ID == "step-0" {
			firstUser = it
		}
		if it.ID == "step-3" {
			secondUser = it
		}
		if it.ID == fmt.Sprintf("step-%d", 17*3) {
			lastUser = it
		}
	}
	require.That(t, len(lastUser.Images) == 2 && !strings.Contains(lastUser.Text, "[image unavailable]"), "newest turn must not be starved", len(lastUser.Images), lastUser.Text)
	require.That(t, len(secondUser.Images) == 1, "turn 1 must fit at exactly 64 MiB")
	require.That(t, len(firstUser.Images) == 0 && strings.Contains(firstUser.Text, "[image unavailable]"), "oldest turn should degrade when >64 MiB eager cap", len(firstUser.Images), firstUser.Text)

	// 2. Incremental span after turn 16 loads turn 17's images cleanly even though turns 0..16 exceed 64 MiB.
	afterID := fmt.Sprintf("step-%d-text", 16*3+1)
	inc, err := st.ReadProjectedSpan(t.Context(), key, driver.Span{After: afterID}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(inc.History.Records) == 2 && len(inc.Items) >= 2 && len(inc.Items[0].Images) == 2, inc)

	// 3. ReadHistory (lightweight, zero image reads) matches ReadProjectedSpan Fingerprint & Through
	// identically across full, tail-empty (After == last), After == Through, and mid-span Through reads.
	lastID := fmt.Sprintf("step-%d-text", 17*3+1)
	midID := fmt.Sprintf("step-%d-text", 5*3+1)
	var defSpan session.ProjectedSpan
	for _, sp := range []driver.Span{
		{},
		{After: afterID},
		{After: lastID},
		{After: midID, Through: midID},
		{Through: midID},
		{After: "step-0", Through: midID},
	} {
		proj, perr := st.ReadProjectedSpan(t.Context(), key, sp, session.TimelinePreparation().WithDeferLargeItems(256<<10))
		require.NoError(t, perr)
		if sp.After == "" && sp.Through == "" {
			defSpan = proj
		}
		hist, herr := st.ReadHistory(t.Context(), key, sp)
		require.NoError(t, herr)
		require.That(t, hist.Through == proj.History.Through && hist.Fingerprint == proj.History.Fingerprint && len(hist.Records) == len(proj.History.Records), sp, hist.Through, proj.History.Through, hist.Fingerprint, proj.History.Fingerprint)
		if sp.After == lastID && sp.Through == "" {
			require.That(t, hist.Through == lastID && len(hist.Records) == 0 && len(proj.Items) == 0, hist, proj)
		}
	}

	// 4. Deferred mode defers ALL 18 large turns with zero cross-turn 64 MiB starvation and exact ExtraBytes.
	require.That(t, len(defSpan.DeferredItems) == 18, len(defSpan.DeferredItems))
	for _, checkIdx := range []int{0, 17} {
		stepID := fmt.Sprintf("step-%d", checkIdx*3)
		def, ok := defSpan.DeferredItems[stepID]
		require.That(t, ok, "missing deferred entry", stepID)
		var base session.Item
		for _, it := range defSpan.Items {
			if it.ID == stepID {
				base = it
				break
			}
		}
		require.That(t, len(base.Images) == 0 && !strings.Contains(base.Text, "[image unavailable]"), base)
		// Simulate applyRouteHistory offsetting MessageIndex to verify ExtraBytes is invariant.
		base.MessageIndex += 1234
		baseRaw, err := json.Marshal(base)
		require.NoError(t, err)
		hydrated, err := def.Load(t.Context(), base)
		require.NoError(t, err)
		hydRaw, err := json.Marshal(hydrated)
		require.NoError(t, err)
		require.That(t, len(hydRaw) == len(baseRaw)+def.ExtraBytes, "ExtraBytes mismatch", len(hydRaw), len(baseRaw), def.ExtraBytes)
		require.That(t, hydrated.Images[0].Data == base64.StdEncoding.EncodeToString(endpoints[checkIdx]), "decoded image mismatch", checkIdx)
		if checkIdx == 17 {
			require.That(t, len(hydrated.Images) == 2 && hydrated.Images[1].Data == base64.StdEncoding.EncodeToString(extraPNG), len(hydrated.Images))
		}
	}

	// 5. Deferred loader fails closed when the underlying file changes or disappears.
	require.NoError(t, os.WriteFile(firstPath, makePNG(len(endpoints[0])+16, 7), 0o600))
	_, err = defSpan.DeferredItems["step-0"].Load(t.Context(), session.Item{ID: "step-0", Role: "user"})
	require.That(t, errors.Is(err, driver.ErrHistory), "changed sidecar must fail closed", err)
}

func TestSanitizeAndSanitizeJSONEdgeCases(t *testing.T) {
	// Clean UTF-8 fast path preserves text and truncates cleanly on multi-byte rune boundary.
	clean := "hello 世界 🚀"
	require.That(t, store.Sanitize(clean, 0) == clean)
	require.That(t, store.Sanitize(clean, 8) == "hello ", store.Sanitize(clean, 8))  // "世" is 3 bytes at offset 6..9 -> stops at 6
	require.That(t, store.Sanitize(clean, 9) == "hello 世", store.Sanitize(clean, 9)) // fits exact 9 bytes

	// ANSI, control chars, BiDi Cf, and invalid UTF-8 are stripped.
	dirty := "\x1b[31mred\x1b[0m\r\n\t\x00\x7f\u202ehidden\xffok"
	got := store.Sanitize(dirty, 0)
	require.That(t, got == "red\n\thidden\ufffdok", fmt.Sprintf("%q", got))

	// SanitizeJSON fast path for clean ASCII JSON, slow path for escapes / Unicode / long keys / deep nesting.
	cleanJSON := []byte(`{"path":"/work/a.go","lines":42,"ok":true,"arr":["a\nb\tc","\"quoted\""]}`)
	require.That(t, string(store.SanitizeJSON(cleanJSON, 4096)) == string(cleanJSON))

	// Escaped ANSI + BiDi in both key and value are sanitized.
	escJSON := []byte(`{"k\u202e":"v\u001b[32mgreen\u001b[0m\u202e"}`)
	require.That(t, string(store.SanitizeJSON(escJSON, 4096)) == `{"k":"vgreen"}`, string(store.SanitizeJSON(escJSON, 4096)))

	// Cleaning a string must not round large integer arguments.
	args := []byte(`{"id":9007199254740993,"name":"猫\u202e"}`)
	cleanArgs := store.SanitizeJSON(args, 4096)
	require.That(t, string(cleanArgs) == `{"id":9007199254740993,"name":"猫"}`, string(cleanArgs))
	require.That(t, store.SanitizeJSON(append(args, ' ', '0'), 4096) == nil)

	// Key > 256 bytes is truncated via slow path.
	longKey := strings.Repeat("a", 300)
	longKeyJSON := []byte(`{"` + longKey + `":"ok"}`)
	outLongKey := store.SanitizeJSON(longKeyJSON, 4096)
	var m map[string]string
	require.NoError(t, json.Unmarshal(outLongKey, &m))
	require.That(t, len(m) == 1 && m[strings.Repeat("a", 256)] == "ok", m)

	// Depth > 32 collapses nested value to null via slow path.
	deep := strings.Repeat("[", 35) + `"x"` + strings.Repeat("]", 35)
	outDeep := store.SanitizeJSON([]byte(deep), 4096)
	require.That(t, len(outDeep) > 0 && !strings.Contains(string(outDeep), `"x"`), string(outDeep))

	// Invalid JSON rejected.
	require.That(t, store.SanitizeJSON([]byte(`{"broken":`), 4096) == nil)
	require.That(t, store.SanitizeJSON([]byte(`}{`), 4096) == nil)
}

func TestStoreNullWorkspaceURIsFallsBackToRawSummary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	// Conversation DB has no trajectory_metadata_blob CWD; summary row has
	// workspace_uris = NULL and raw_summary containing field 9 -> field 1 URI.
	db := createConvDB(t, root, "conv-null-ws", "", 17, true)
	_, err = db.Exec(`DELETE FROM trajectory_metadata_blob`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	rawSummary := pb{}.msg(9, pb{}.str(1, "file:///proj/from-raw-summary"))

	sdb, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(t, err)
	_, err = sdb.Exec(`CREATE TABLE conversation_summaries (
		conversation_id text PRIMARY KEY, title text, preview text, workspace_uris text,
		source text, parent_conversation_id text, not_fully_idle integer, raw_summary blob
	)`)
	require.NoError(t, err)
	_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle, raw_summary) VALUES
		('conv-null-ws', 'Null WS', NULL, '17', '', 0, ?)`, []byte(rawSummary))
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	walk := st.NewMetadataWalk(nil)
	var walkedCWD string
	require.NoError(t, walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
		if m.Key.ID == "conv-null-ws" {
			walkedCWD = m.CWD
		}
		return nil
	}))
	require.That(t, walkedCWD == "/proj/from-raw-summary", walkedCWD)

	k, err := sc.Key("conv-null-ws")
	require.NoError(t, err)
	hist, err := st.ReadHistory(t.Context(), k, driver.Span{})
	require.NoError(t, err)
	require.That(t, hist.CWD == "/proj/from-raw-summary", hist.CWD)
}

func TestStoreCrossSpanToolResultsPreserved(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	// Exact review reproduction:
	// Step 0: user message
	// Step 1: assistant answer with pending tool call "call-1" (status=2 running)
	// Step 2: another assistant answer
	// Step 3: completed tool result for "call-1" (status=3, no args repeated)
	t.Run("completed_tool_spans_through_and_after", func(t *testing.T) {
		db := createConvDB(t, root, "conv-xspan-ok", "/proj/x", 17, true)
		_, err := db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("u1"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 2, ?)`,
			makePlannerStep("", "a1", makeToolCallMeta("call-1", "run_command", `{"cmd":"ls"}`)))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 3, ?)`, makePlannerStep("", "a2"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 132, 3, ?)`,
			makeToolStep("call-1", "run_command", "", "ls-output-ok", 3))
		require.NoError(t, err)
		require.NoError(t, db.Close())

		k, err := sc.Key("conv-xspan-ok")
		require.NoError(t, err)

		full, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{}, session.TimelinePreparation())
		require.NoError(t, err)
		part1, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{Through: "step-1-text"}, session.TimelinePreparation())
		require.NoError(t, err)
		part2, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: "step-1-text"}, session.TimelinePreparation())
		require.NoError(t, err)

		combined := append(append([]session.Item(nil), part1.Items...), part2.Items...)
		require.That(t, len(combined) == len(full.Items), len(combined), len(full.Items))
		require.That(t, part1.MessageCount+part2.MessageCount == full.MessageCount, part1.MessageCount, part2.MessageCount, full.MessageCount)
		require.That(t, part2.History.Through == full.History.Through && part2.History.Fingerprint == full.History.Fingerprint, part2.History, full.History)

		var fullTool, combinedTool session.Item
		seen := map[string]int{}
		for _, it := range full.Items {
			if it.ID == "call-1" {
				fullTool = it
			}
		}
		for _, it := range combined {
			seen[it.ID]++
			if it.ID == "call-1" {
				combinedTool = it
			}
		}
		require.That(t, seen["call-1"] == 1, "duplicate or missing call-1", seen)
		require.That(t, !fullTool.Running && fullTool.HasResult && !fullTool.Error && fullTool.Text == "ls-output-ok", fullTool)
		require.Thatf(t, !combinedTool.Running && combinedTool.HasResult && !combinedTool.Error && combinedTool.Text == "ls-output-ok" && string(combinedTool.Arguments) == `{"cmd":"ls"}`,
			"lost tool result across Through/After split: got %+v want %+v", combinedTool, fullTool)
	})

	// Failed tool result with error_details spanning Through/After.
	t.Run("failed_tool_spans_through_and_after", func(t *testing.T) {
		db := createConvDB(t, root, "conv-xspan-fail", "/proj/x", 17, true)
		_, err := db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("u1"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 2, ?)`,
			makePlannerStep("", "a1", makeToolCallMeta("call-err", "run_command", `{"cmd":"false"}`)))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 3, ?)`, makePlannerStep("", "a2"))
		require.NoError(t, err)
		errProto := pb{}.str(2, "exit status 1")
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload, error_details) VALUES (3, 132, 6, ?, ?)`,
			makeToolStep("call-err", "run_command", "", "stderr msg", 6), []byte(errProto))
		require.NoError(t, err)
		require.NoError(t, db.Close())

		k, err := sc.Key("conv-xspan-fail")
		require.NoError(t, err)
		part1, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{Through: "step-1-text"}, session.TimelinePreparation())
		require.NoError(t, err)
		part2, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: "step-1-text"}, session.TimelinePreparation())
		require.NoError(t, err)
		require.That(t, len(part2.Items) == 1 && part2.Items[0].ID == "step-2-text", part2.Items)

		var tool session.Item
		for _, it := range part1.Items {
			if it.ID == "call-err" {
				tool = it
			}
		}
		require.That(t, !tool.Running && tool.HasResult && tool.Error && strings.Contains(tool.Text, "exit status 1") && string(tool.Arguments) == `{"cmd":"false"}`, tool)
	})

	// Interleaved multiple tool calls spanning three incremental reads.
	t.Run("interleaved_tools_across_three_spans", func(t *testing.T) {
		db := createConvDB(t, root, "conv-xspan-interleaved", "/proj/x", 17, true)
		_, err := db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("u1"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 2, ?)`,
			makePlannerStep("", "a1",
				makeToolCallMeta("call-a", "read_file", `{"path":"a.go"}`),
				makeToolCallMeta("call-b", "read_file", `{"path":"b.go"}`)))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 2, ?)`,
			makePlannerStep("", "a2", makeToolCallMeta("call-c", "run_command", `{"cmd":"go test"}`)))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 132, 6, ?)`,
			makeToolStep("call-b", "read_file", "", "not found", 6))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (4, 14, 3, ?)`, makeUserStep("u2"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (5, 132, 3, ?)`,
			makeToolStep("call-a", "read_file", "", "contents-a", 3))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (6, 132, 3, ?)`,
			makeToolStep("call-c", "run_command", "", "PASS", 3))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (7, 15, 3, ?)`, makePlannerStep("", "a3"))
		require.NoError(t, err)
		require.NoError(t, db.Close())

		k, err := sc.Key("conv-xspan-interleaved")
		require.NoError(t, err)

		full, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{}, session.TimelinePreparation())
		require.NoError(t, err)
		s1, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{Through: "step-1-text"}, session.TimelinePreparation())
		require.NoError(t, err)
		s2, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: "step-1-text", Through: "step-2-text"}, session.TimelinePreparation())
		require.NoError(t, err)
		s3, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: "step-2-text"}, session.TimelinePreparation())
		require.NoError(t, err)

		var combined []session.Item
		combined = append(combined, s1.Items...)
		combined = append(combined, s2.Items...)
		combined = append(combined, s3.Items...)
		require.That(t, len(combined) == len(full.Items), len(combined), len(full.Items))
		for i := range full.Items {
			got, want := combined[i], full.Items[i]
			require.Thatf(t, got.ID == want.ID && got.Role == want.Role && got.Running == want.Running &&
				got.HasResult == want.HasResult && got.Error == want.Error && got.Text == want.Text &&
				string(got.Arguments) == string(want.Arguments),
				"item %d mismatch: got %+v want %+v", i, got, want)
		}
	})

	t.Run("late_call_before_next_message", func(t *testing.T) {
		db := createConvDB(t, root, "conv-late", "/proj/x", 17, true)
		defer db.Close()
		k, err := sc.Key("conv-late")
		require.NoError(t, err)
		add := func(idx, kind, status int, payload []byte) {
			t.Helper()
			_, err := db.Exec("INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, ?, ?, ?)", idx, kind, status, payload)
			require.NoError(t, err)
		}
		read := func(after string) session.ProjectedSpan {
			t.Helper()
			row, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: after}, session.TimelinePreparation())
			require.NoError(t, err)
			return row
		}
		add(0, 14, 3, makeUserStep("go"))
		after := read("").History.Through
		const args = `{"cmd":"pwd"}`
		// A native tool ID can also be a public record ID.
		call := makeToolCallMeta("step-0", "run_command", args)
		add(1, 15, 2, makePlannerStep("", "", call))
		first := read("")
		require.That(t, len(first.Items) == 2 && first.Items[1].ToolID == "step-0" && first.Items[1].ID != first.Items[0].ID, first.Items)
		pending := read(after)
		require.That(t, len(pending.Items) == 0 && len(pending.UpdatedItems) == 1 && pending.UpdatedItems[0].Running, pending)

		add(2, 15, 3, makePlannerStep("", "answer"))
		add(3, 132, 3, makeToolStep("step-0", "run_command", "{ }", "/proj/x", 3))
		add(4, 15, 2, makePlannerStep("", "", call))
		tail, full := read(after), read("")
		require.That(t, len(tail.Items) == 1 && len(tail.UpdatedItems) == 1 && len(full.Items) == 3, tail, full)
		for _, tool := range []session.Item{tail.UpdatedItems[0], full.Items[1]} {
			require.That(t, tool.ID == first.Items[1].ID && tool.HasResult && !tool.Running && tool.Text == "/proj/x" && string(tool.Arguments) == args, tool)
		}
	})

	// Live two-stage DB growth: Read 1 occurs while call-1 is still pending,
	// then Step 2 and Step 3 are written and Read 2 reads Span{After: "step-1-text"}
	// carrying the completed tool state in UpdatedItems without duplicating Items.
	t.Run("live_incremental_growth_emits_updated_items", func(t *testing.T) {
		db := createConvDB(t, root, "conv-xspan-live", "/proj/x", 17, true)
		_, err := db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("u1"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 2, ?)`,
			makePlannerStep("", "a1", makeToolCallMeta("call-live", "run_command", `{"cmd":"pwd"}`)))
		require.NoError(t, err)

		k, err := sc.Key("conv-xspan-live")
		require.NoError(t, err)
		stage1, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{}, session.TimelinePreparation())
		require.NoError(t, err)
		require.That(t, len(stage1.Items) == 3 && stage1.Items[2].ID == "call-live" && stage1.Items[2].Running, stage1.Items)

		// Stage 2: append step-2 answer and step-3 tool completion.
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 3, ?)`, makePlannerStep("", "a2"))
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 132, 3, ?)`,
			makeToolStep("call-live", "run_command", "", "/proj/x", 3))
		require.NoError(t, err)
		require.NoError(t, db.Close())

		stage2, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: stage1.History.Through}, session.TimelinePreparation())
		require.NoError(t, err)
		require.That(t, len(stage2.Items) == 1 && stage2.Items[0].ID == "step-2-text", stage2.Items)
		require.That(t, len(stage2.UpdatedItems) == 1 && stage2.UpdatedItems[0].ID == "call-live" &&
			!stage2.UpdatedItems[0].Running && stage2.UpdatedItems[0].HasResult && stage2.UpdatedItems[0].Text == "/proj/x", stage2.UpdatedItems)
	})
}

func TestStoreRawSummaryWorkspaceFallbackAllCases(t *testing.T) {
	cases := []struct {
		name string
		ws   any // nil for SQL NULL, or string value
	}{
		{"whitespace_array", "[ ]"},
		{"json_null", "null"},
		{"empty_entry_array", `[""]`},
		{"invalid_json", "{not-json"},
		{"unsupported_scheme", `["https://example.com/repo"]`},
		{"sql_null", nil},
		{"empty_string", ""},
		{"compact_empty_array", "[]"},
	}

	root := filepath.Join(t.TempDir(), "antigravity-cli")
	require.NoError(t, os.MkdirAll(root, 0o700))
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	rawSummary := pb{}.msg(9, pb{}.str(1, "file:///work/fallback"))

	sdb, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(t, err)
	_, err = sdb.Exec(`CREATE TABLE conversation_summaries (
		conversation_id text PRIMARY KEY, title text, preview text, workspace_uris text,
		source text, parent_conversation_id text, not_fully_idle integer, raw_summary blob
	)`)
	require.NoError(t, err)

	for i, tc := range cases {
		id := fmt.Sprintf("conv-fb-%d", i)
		db := createConvDB(t, root, id, "", 17, true)
		_, err = db.Exec(`DELETE FROM trajectory_metadata_blob`)
		require.NoError(t, err)
		require.NoError(t, db.Close())

		_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle, raw_summary) VALUES (?, ?, ?, '17', '', 0, ?)`,
			id, tc.name, tc.ws, []byte(rawSummary))
		require.NoError(t, err)
	}
	// Conflict case: blob CWD disagrees with raw_summary fallback under "[ ]".
	createConvDB(t, root, "conv-fb-conflict", "/work/other", 17, false)
	_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle, raw_summary) VALUES ('conv-fb-conflict', 'conflict', '[ ]', '17', '', 0, ?)`, []byte(rawSummary))
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	// Discover (summaryWalk) must resolve "/work/fallback" for every case and reject the conflict.
	page, err := st.Discover(t.Context(), "")
	require.NoError(t, err)
	discovered := map[string]string{}
	for _, m := range page.Entries {
		discovered[m.Key.ID] = m.CWD
	}
	var reqs []driver.TitleRequest
	for i, tc := range cases {
		id := fmt.Sprintf("conv-fb-%d", i)
		require.Thatf(t, discovered[id] == "/work/fallback", "Discover case %s (%v): got %q want /work/fallback", tc.name, tc.ws, discovered[id])
		k, err := sc.Key(id)
		require.NoError(t, err)
		reqs = append(reqs, driver.TitleRequest{Key: k, CWD: "/work/fallback"})
		hist, err := st.ReadHistory(t.Context(), k, driver.Span{})
		require.NoError(t, err)
		require.Thatf(t, hist.CWD == "/work/fallback", "ReadHistory case %s (%v): got %q want /work/fallback", tc.name, tc.ws, hist.CWD)
	}
	_, hasConflict := discovered["conv-fb-conflict"]
	require.That(t, !hasConflict, "CWD conflict should be excluded from Discover")
	kConf, err := sc.Key("conv-fb-conflict")
	require.NoError(t, err)
	_, err = st.ReadHistory(t.Context(), kConf, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), "CWD conflict must fail ReadHistory", err)

	titles := st.ReadTitles(t.Context(), append(reqs, driver.TitleRequest{Key: kConf, CWD: "/work/other"}))
	require.That(t, len(titles) == len(cases), "CWD conflict must not return a title", titles)
	for i, tc := range cases {
		require.That(t, titles[reqs[i].Key].Name == tc.name, tc.name, titles)
	}
}

func TestStoreCachedSummaryWalkRevalidation(t *testing.T) {
	t.Run("parent_updated_during_cached_walk", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "antigravity-cli")
		sc, err := store.NewScope(root)
		require.NoError(t, err)
		st := store.New(sc)

		createConvDB(t, root, "conv-a", "/proj/a", 17, false)
		sdb := createSummariesDB(t, root)
		_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle) VALUES
			('conv-a', 'Title A', '["file:///proj/a"]', '17', '', 0)`)
		require.NoError(t, err)
		require.NoError(t, sdb.Close())

		walk := st.NewMetadataWalk(nil)
		// Walk 1 populates cached summaries and conversation metadata.
		var seen1 []string
		require.NoError(t, walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			seen1 = append(seen1, m.Key.ID)
			return nil
		}))
		require.That(t, len(seen1) == 1 && seen1[0] == "conv-a", seen1)

		// Walk 2 reuses cached summaries; inside visitor callback, mutate parent_conversation_id.
		mutated := false
		err = walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			if !mutated {
				mutated = true
				db, oerr := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
				require.NoError(t, oerr)
				_, oerr = db.Exec(`UPDATE conversation_summaries SET parent_conversation_id = 'parent-1' WHERE conversation_id = 'conv-a'`)
				require.NoError(t, oerr)
				require.NoError(t, db.Close())
			}
			return nil
		})
		require.Thatf(t, errors.Is(err, driver.ErrHistory), "cached walk must reject summary mutation during scan, got %v", err)

		// Walk 3 must see fresh summaries (not stale cached state) and hide conv-a.
		var seen3 []string
		require.NoError(t, walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			seen3 = append(seen3, m.Key.ID)
			return nil
		}))
		require.That(t, len(seen3) == 0, "walk 3 should exclude newly parented conv-a", seen3)
	})

	t.Run("summaries_wal_appears_during_cached_walk", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "antigravity-cli")
		sc, err := store.NewScope(root)
		require.NoError(t, err)
		st := store.New(sc)

		createConvDB(t, root, "conv-a", "/proj/a", 17, false)
		sdb := createSummariesDB(t, root)
		_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle) VALUES
			('conv-a', 'Title A', '["file:///proj/a"]', '17', '', 0)`)
		require.NoError(t, err)
		require.NoError(t, sdb.Close())

		walk := st.NewMetadataWalk(nil)
		require.NoError(t, walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error { return nil }))

		var liveDB *sql.DB
		defer func() {
			if liveDB != nil {
				_ = liveDB.Close()
			}
		}()
		err = walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
			if liveDB == nil {
				var oerr error
				liveDB, oerr = sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
				require.NoError(t, oerr)
				_, oerr = liveDB.Exec(`PRAGMA journal_mode=WAL; UPDATE conversation_summaries SET parent_conversation_id = 'p-wal' WHERE conversation_id = 'conv-a'`)
				require.NoError(t, oerr)
			}
			return nil
		})
		require.Thatf(t, errors.Is(err, driver.ErrHistory), "cached walk must reject concurrent WAL transition, got %v", err)

		var seen3 []string
		require.NoError(t, walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			seen3 = append(seen3, m.Key.ID)
			return nil
		}))
		require.That(t, len(seen3) == 0, seen3)
	})

	t.Run("summaries_disappear_during_cached_walk", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "antigravity-cli")
		sc, err := store.NewScope(root)
		require.NoError(t, err)
		st := store.New(sc)

		createConvDB(t, root, "conv-a", "/proj/a", 17, false)
		sdb := createSummariesDB(t, root)
		require.NoError(t, sdb.Close())

		walk := st.NewMetadataWalk(nil)
		require.NoError(t, walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error { return nil }))

		err = walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
			require.NoError(t, os.Remove(filepath.Join(root, "conversation_summaries.db")))
			return nil
		})
		require.Thatf(t, errors.Is(err, driver.ErrHistory), "cached walk must reject deleted summaries DB, got %v", err)
	})

	t.Run("missing_summaries_created_during_cached_walk", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "antigravity-cli")
		sc, err := store.NewScope(root)
		require.NoError(t, err)
		st := store.New(sc)

		createConvDB(t, root, "conv-a", "/proj/a", 17, false)
		walk := st.NewMetadataWalk(nil)
		require.NoError(t, walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error { return nil }))

		err = walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
			sdb := createSummariesDB(t, root)
			_, oerr := sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle) VALUES
				('conv-a', 'Child', '["file:///proj/a"]', '17', 'parent-new', 0)`)
			require.NoError(t, oerr)
			require.NoError(t, sdb.Close())
			return nil
		})
		require.Thatf(t, errors.Is(err, driver.ErrHistory), "cached walk must reject newly created summaries DB, got %v", err)

		var seen3 []string
		require.NoError(t, walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			seen3 = append(seen3, m.Key.ID)
			return nil
		}))
		require.That(t, len(seen3) == 0, seen3)
	})

	t.Run("summaries_replaced_during_cached_walk", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "antigravity-cli")
		sc, err := store.NewScope(root)
		require.NoError(t, err)
		st := store.New(sc)

		createConvDB(t, root, "conv-a", "/proj/a", 17, false)
		sdb := createSummariesDB(t, root)
		_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle) VALUES
			('conv-a', 'Title A', '["file:///proj/a"]', '17', '', 0)`)
		require.NoError(t, err)
		require.NoError(t, sdb.Close())

		walk := st.NewMetadataWalk(nil)
		require.NoError(t, walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error { return nil }))

		// Replace conversation_summaries.db atomically with a new inode marking conv-a as child.
		err = walk(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
			altDir := t.TempDir()
			altDB := createSummariesDB(t, altDir)
			_, oerr := altDB.Exec(`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle) VALUES
				('conv-a', 'Title A', '["file:///proj/a"]', '17', 'parent-rep', 0)`)
			require.NoError(t, oerr)
			require.NoError(t, altDB.Close())
			require.NoError(t, os.Rename(filepath.Join(altDir, "conversation_summaries.db"), filepath.Join(root, "conversation_summaries.db")))
			return nil
		})
		require.Thatf(t, errors.Is(err, driver.ErrHistory), "cached walk must reject atomically replaced summaries DB, got %v", err)

		var seen3 []string
		require.NoError(t, walk(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
			seen3 = append(seen3, m.Key.ID)
			return nil
		}))
		require.That(t, len(seen3) == 0, seen3)
	})
}

func makeMultipartUserStep(parts ...string) []byte {
	var body pb
	for _, part := range parts {
		body = body.msg(3, pb{}.str(1, part))
	}
	return pb{}.uint(1, 14).uint(4, 3).msg(19, body)
}

func TestStoreFastPathRecordDetectionEquivalence(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	const maxToolTextBytes = 256 << 10
	cases := []struct {
		name         string
		step1Payload []byte
		step1Type    int
		wantRecords  int // excluding thinking-only step 2
	}{
		{
			name:         "spaces_256KiB_then_X",
			step1Payload: makeUserStep(strings.Repeat(" ", maxToolTextBytes) + "X"),
			step1Type:    14,
			wantRecords:  1,
		},
		{
			name:         "multipart_split_ansi_escape",
			step1Payload: makeMultipartUserStep("\x1b[", "31m"),
			step1Type:    14,
			wantRecords:  1,
		},
		{
			name:         "control_prefix_shifts_X_into_256KiB_window",
			step1Payload: makeUserStep("\x00" + strings.Repeat(" ", maxToolTextBytes-1) + "X"),
			step1Type:    14,
			wantRecords:  2,
		},
		{
			name:         "multipart_spaces_256KiB_then_X",
			step1Payload: makeMultipartUserStep(strings.Repeat(" ", maxToolTextBytes), "X"),
			step1Type:    14,
			wantRecords:  1,
		},
		{
			name:         "multipart_split_ansi_with_visible_text",
			step1Payload: makeMultipartUserStep("\x1b[3", "1mvisible\x1b[0m"),
			step1Type:    14,
			wantRecords:  2,
		},
		{
			name:         "bidi_and_control_only_user_step",
			step1Payload: makeUserStep("\u202e\x00\x7f   \t\n"),
			step1Type:    14,
			wantRecords:  1,
		},
		{
			name:         "ansi_only_planner_answer",
			step1Payload: makePlannerStep("still thinking", "\x1b[31m\x1b[0m"),
			step1Type:    15,
			wantRecords:  1,
		},
		{
			name:         "spaces_only_planner_answer_is_nonempty",
			step1Payload: makePlannerStep("", "   "),
			step1Type:    15,
			wantRecords:  2,
		},
		{
			name:         "invalid_utf8_user_step",
			step1Payload: pb{}.uint(1, 14).uint(4, 3).msg(19, pb{}.bytes(2, []byte{0xff, 0xfe, 'a'})),
			step1Type:    14,
			wantRecords:  1,
		},
		{
			name:         "multibyte_utf8_boundary_after_spaces",
			step1Payload: makeUserStep(strings.Repeat(" ", maxToolTextBytes-2) + "世"),
			step1Type:    14,
			wantRecords:  1,
		},
		{
			name:         "multibyte_utf8_fits_at_exact_boundary",
			step1Payload: makeUserStep(strings.Repeat(" ", maxToolTextBytes-3) + "世"),
			step1Type:    14,
			wantRecords:  2,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := fmt.Sprintf("conv-fp-eq-%d", i)
			db := createConvDB(t, root, id, "/proj/eq", 17, true)
			_, err := db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("hello"))
			require.NoError(t, err)
			_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, ?, 3, ?)`, tc.step1Type, tc.step1Payload)
			require.NoError(t, err)
			_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 3, ?)`, makePlannerStep("pondering", ""))
			require.NoError(t, err)
			// Also append a trailing normal user record (step 3) so fixed-span Through checks
			// both mid-conversation and post-Through fast-path detection.
			_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 14, 3, ?)`, makeUserStep("tail"))
			require.NoError(t, err)
			require.NoError(t, db.Close())

			k, err := sc.Key(id)
			require.NoError(t, err)

			// 1. Full projection vs full ReadHistory must match identically.
			full, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{}, session.TimelinePreparation())
			require.NoError(t, err)
			require.Thatf(t, len(full.History.Records) == tc.wantRecords+1, "full records=%d want %d", len(full.History.Records), tc.wantRecords+1)

			histFull, err := st.ReadHistory(t.Context(), k, driver.Span{})
			require.NoError(t, err)
			require.Thatf(t, histFull.Through == full.History.Through && histFull.Fingerprint == full.History.Fingerprint && len(histFull.Records) == len(full.History.Records),
				"ReadHistory mismatch: hist=(%s,%s,%d) full=(%s,%s,%d)",
				histFull.Through, histFull.Fingerprint, len(histFull.Records),
				full.History.Through, full.History.Fingerprint, len(full.History.Records))

			// 2. Fixed-span read using returned Through + Fingerprint (both full tip and step-0 prefix).
			fixedFull, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{Through: full.History.Through, Fingerprint: full.History.Fingerprint}, session.TimelinePreparation())
			require.NoError(t, err)
			require.That(t, fixedFull.History.Fingerprint == full.History.Fingerprint && len(fixedFull.History.Records) == len(full.History.Records), fixedFull.History)

			fixedHist, err := st.ReadHistory(t.Context(), k, driver.Span{Through: full.History.Through, Fingerprint: full.History.Fingerprint})
			require.NoError(t, err)
			require.That(t, fixedHist.Fingerprint == full.History.Fingerprint, fixedHist)

			// 3. Exact review reproduction without trailing step-3 (step-2 thinking-only is last step).
			idShort := fmt.Sprintf("conv-fp-short-%d", i)
			db2 := createConvDB(t, root, idShort, "/proj/eq", 17, true)
			_, err = db2.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("hello"))
			require.NoError(t, err)
			_, err = db2.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, ?, 3, ?)`, tc.step1Type, tc.step1Payload)
			require.NoError(t, err)
			_, err = db2.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 15, 3, ?)`, makePlannerStep("pondering", ""))
			require.NoError(t, err)
			require.NoError(t, db2.Close())

			kShort, err := sc.Key(idShort)
			require.NoError(t, err)
			shortFull, err := st.ReadProjectedSpan(t.Context(), kShort, driver.Span{}, session.TimelinePreparation())
			require.NoError(t, err)
			require.Thatf(t, len(shortFull.History.Records) == tc.wantRecords, "short records=%d want %d", len(shortFull.History.Records), tc.wantRecords)

			shortFixed, err := st.ReadProjectedSpan(t.Context(), kShort, driver.Span{Through: shortFull.History.Through, Fingerprint: shortFull.History.Fingerprint}, session.TimelinePreparation())
			require.NoError(t, err)
			require.That(t, shortFixed.History.Fingerprint == shortFull.History.Fingerprint && shortFixed.History.Through == shortFull.History.Through, shortFixed.History)

			// 4. Incremental read After step-0 must match full minus step-0.
			inc, err := st.ReadProjectedSpan(t.Context(), k, driver.Span{After: "step-0"}, session.TimelinePreparation())
			require.NoError(t, err)
			require.Thatf(t, len(inc.History.Records) == len(full.History.Records)-1 && inc.History.Fingerprint == full.History.Fingerprint,
				"inc mismatch: got (%d,%s) want (%d,%s)", len(inc.History.Records), inc.History.Fingerprint, len(full.History.Records)-1, full.History.Fingerprint)
		})
	}
}
