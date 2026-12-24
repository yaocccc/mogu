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
)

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
	immutable bool
	walPath   string
}

// verify re-checks after immutable queries that no concurrent writer created a
// -wal file mid-read (which could cause stale or inconsistent pages).
func (r *roDB) verify() error {
	if !r.immutable {
		return nil
	}
	if _, err := os.Lstat(r.walPath); !os.IsNotExist(err) {
		return fmt.Errorf("%w: concurrent wal appeared during immutable read", driver.ErrHistory)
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
func openReadOnly(ctx context.Context, path string) (*roDB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := checkRegularOwned(path); err != nil {
		if os.IsNotExist(err) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
	}
	walPath := path + "-wal"
	shmPath := path + "-shm"

	openWith := func(query string) (*sql.DB, error) {
		db, err := sql.Open("sqlite", sqliteURI(path, query))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		// Force schema read immediately so corrupt headers or refused WALs surface here.
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&count); err != nil {
			_ = db.Close()
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %v", driver.ErrHistory, err)
		}
		return db, nil
	}

	_, walErr := os.Lstat(walPath)
	if os.IsNotExist(walErr) {
		db, err := openWith("mode=ro&immutable=1&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)")
		if err != nil {
			return nil, err
		}
		if _, walAfter := os.Lstat(walPath); os.IsNotExist(walAfter) {
			return &roDB{DB: db, immutable: true, walPath: walPath}, nil
		}
		// A writer created -wal concurrently while opening immutable; reopen via WAL mode.
		_ = db.Close()
	} else if walErr != nil {
		return nil, fmt.Errorf("%w: stat wal: %v", driver.ErrHistory, walErr)
	}

	// Active WAL present: verify -wal and -shm are regular owned files before opening.
	if _, err := checkRegularOwned(walPath); err != nil {
		return nil, fmt.Errorf("%w: invalid wal sidecar: %v", driver.ErrHistory, err)
	}
	if _, err := checkRegularOwned(shmPath); err != nil {
		return nil, fmt.Errorf("%w: wal present without valid shm sidecar", driver.ErrHistory)
	}
	db, err := openWith("mode=ro&readonly_shm=1&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)&_pragma=busy_timeout(50)")
	if err != nil {
		return nil, err
	}
	return &roDB{DB: db, walPath: walPath}, nil
}

func hasTable(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&n)
	return n > 0, err
}

func hasColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&n)
	return n > 0, err
}
