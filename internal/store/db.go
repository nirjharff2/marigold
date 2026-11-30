// Package store is Marigold's PostgreSQL layer: the connection pool, transactions
// with retry, the embedded migrator, the sealer for stored secrets and the
// repositories. Repositories deal in rows and import no package of the core plane.
package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	// The database/sql driver of pgx: Open connects through it.
	_ "github.com/jackc/pgx/v5/stdlib"
)

// DBTX is the query surface that *sql.DB, *sql.Tx and *sql.Conn share. Repository
// methods take a DBTX, so the same code runs inside or outside a transaction.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Options configures the pool that Open returns. The zero value is a pool without
// limits whose connections use the search path of the DSN.
type Options struct {
	MaxOpenConns    int           // above 0: at most that many open connections; otherwise no limit
	MaxIdleConns    int           // above 0: at most that many idle connections are kept; otherwise database/sql's default of 2
	ConnMaxLifetime time.Duration // above 0: a connection is closed at that age; otherwise never for its age
	SearchPath      string        // not empty: the search_path run-time parameter of every connection, replacing the DSN's
}

// ErrInvalidDSN is the error of Open for a DSN that is empty or does not parse.
var ErrInvalidDSN = errors.New("store: invalid DSN")

// ErrUnavailable is the error of Open when the first ping of the database fails.
var ErrUnavailable = errors.New("store: database unavailable")

// Open returns a connection pool on the PostgreSQL database that dsn names: a URL
// (postgres://, postgresql://) or a keyword/value string. It applies o, pings once
// with ctx and returns the pool, which the caller closes.
//
// An empty or unparsable dsn is ErrInvalidDSN. A ping that fails is ErrUnavailable,
// joined with ctx.Err() when ctx has ended. The text of either error is constant:
// it never holds any part of dsn.
func Open(ctx context.Context, dsn string, o Options) (*sql.DB, error) {
	panic("harness:stub phase-01")
}
