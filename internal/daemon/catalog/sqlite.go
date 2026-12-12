package catalog

import (
	"context"
	"database/sql/driver"
	"errors"

	"modernc.org/sqlite"
)

// Keep the workaround local to this index and its pinned driver.
type indexConnector string

func (d indexConnector) Driver() driver.Driver { return &sqlite.Driver{} }
func (d indexConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := d.Driver().Open(string(d))
	if err != nil {
		return nil, err
	}
	q, ok := c.(sqliteConn)
	if !ok {
		_ = c.Close()
		return nil, errors.New("unsupported SQLite connection")
	}
	return indexConn{q}, nil
}

type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.Validator
	driver.SessionResetter
}

type indexConn struct{ sqliteConn }

func (c indexConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// In v1.34.5 stmt.query can move pstmt into rows, then replace the
	// result with (nil, ctx.Err()) without closing those rows. An orphaned
	// statement can retain a file lock even after sqlite3_close_v2. Do not
	// interrupt that handoff. database/sql still uses the original context
	// for pool waits, row lifetime and transaction rollback.
	return c.sqliteConn.QueryContext(context.WithoutCancel(ctx), query, args)
}
