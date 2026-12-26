package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

var errImmutableRace = errors.New("concurrent database change during immutable read")

func sameFileVersion(a, b os.FileInfo) bool {
	return session.SameFileVersion(a, b) && a.Mode() == b.Mode()
}

func sqliteURI(path, query string) string {
	var b strings.Builder
	b.WriteString("file:")
	for i := range len(path) {
		c := path[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '/' || c == ':' || c == '-' || c == '_' || c == '.' || c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	b.WriteByte('?')
	b.WriteString(query)
	return b.String()
}

type roDB struct {
	*sql.DB
	owner     *Store
	tables    map[string]bool
	immutable bool
	path      string
	walPath   string
	info      os.FileInfo
}

func (r *roDB) Close() error {
	err := r.DB.Close()
	if r.owner != nil {
		r.owner.EndUse()
		r.owner = nil
	}
	return err
}

// verify re-checks after immutable queries that neither a -wal file appeared
// nor the main database file was replaced or modified mid-read.
func (r *roDB) verify() error {
	if !r.immutable {
		return nil
	}
	if _, err := os.Lstat(r.walPath); !os.IsNotExist(err) {
		return fmt.Errorf("%w: %w: concurrent wal appeared during immutable read", driver.ErrHistory, errImmutableRace)
	}
	after, err := os.Lstat(r.path)
	if err != nil || !sameFileVersion(r.info, after) {
		return fmt.Errorf("%w: %w: database changed during immutable read", driver.ErrHistory, errImmutableRace)
	}
	return nil
}

// openReadOnly opens an existing SQLite database strictly read-only without
// creating, modifying, or deleting the database or its -wal/-shm sidecars.
//
// When no -wal exists, it uses immutable=1 (zero locks, zero file creation) and
// re-checks that no -wal appeared during open or query. When a -wal exists, it
// requires a matching regular -shm file (refusing orphaned WALs rather than
// creating a -shm) and opens with mode=ro&readonly_shm=1.
//
// The initial sqlite_master query simultaneously validates the database header
// and populates roDB.tables for wantTables, avoiding a second sqlite_master scan.
func (s *Store) openReadOnly(ctx context.Context, path string, wantTables ...string) (*roDB, error) {
	if !s.TryUse() {
		return nil, driver.ErrBusy
	}
	db, err := openSQLite(ctx, path, false, wantTables...)
	if err != nil {
		s.EndUse()
		return nil, err
	}
	db.owner = s
	return db, nil
}

func openSQLite(ctx context.Context, path string, immutableOnly bool, wantTables ...string) (*roDB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := checkRegularOwned(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	walPath := path + "-wal"
	shmPath := path + "-shm"

	openWith := func(query string) (*sql.DB, map[string]bool, error) {
		db, err := sql.Open("sqlite", sqliteURI(path, query))
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		// Force schema read immediately so corrupt headers or refused WALs surface here,
		// and collect the requested table names in the same single sqlite_master scan.
		var tables map[string]bool
		if len(wantTables) > 0 {
			tables, err = queryTables(ctx, db, wantTables...)
		} else {
			var count int
			err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&count)
		}
		if err != nil {
			_ = db.Close()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, nil, err
			}
			return nil, nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		return db, tables, nil
	}

	_, walErr := os.Lstat(walPath)
	if os.IsNotExist(walErr) {
		db, tables, err := openWith("mode=ro&immutable=1&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)")
		if err == nil {
			if _, walAfter := os.Lstat(walPath); os.IsNotExist(walAfter) {
				return &roDB{DB: db, tables: tables, immutable: true, path: path, walPath: walPath, info: info}, nil
			}
			// A writer created -wal concurrently while opening immutable; reopen via WAL mode.
			_ = db.Close()
		} else {
			if _, walAfter := os.Lstat(walPath); os.IsNotExist(walAfter) {
				return nil, err
			}
			// A writer created -wal mid-open; fall through to WAL mode.
		}
	} else if walErr != nil {
		return nil, fmt.Errorf("%w: stat wal: %v", driver.ErrHistory, walErr)
	}

	if immutableOnly {
		return nil, ErrOwnership
	}
	// Active WAL present: verify -wal and -shm are regular owned files before opening.
	if _, err := checkRegularOwned(walPath); err != nil {
		return nil, fmt.Errorf("%w: invalid wal sidecar: %v", driver.ErrHistory, err)
	}
	if _, err := checkRegularOwned(shmPath); err != nil {
		return nil, fmt.Errorf("%w: wal present without valid shm sidecar", driver.ErrHistory)
	}
	db, tables, err := openWith("mode=ro&readonly_shm=1&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)&_pragma=busy_timeout(250)")
	if err != nil {
		return nil, err
	}
	return &roDB{DB: db, tables: tables, path: path, walPath: walPath, info: info}, nil
}

func queryTables(ctx context.Context, db *sql.DB, names ...string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	args := make([]any, len(names))
	ph := make([]string, len(names))
	for i, n := range names {
		args[i], ph[i] = n, "?"
	}
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ("+strings.Join(ph, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool, len(names))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

func colSet(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}
