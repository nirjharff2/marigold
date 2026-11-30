// Package store is Marigold's PostgreSQL layer: the connection pool, transactions
// with retry, the embedded migrator, the sealer for stored secrets and the
// repositories. Repositories deal in rows and import no package of the core plane.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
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
	// The driver parses an empty string too, into its defaults.
	if dsn == "" {
		return nil, ErrInvalidDSN
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		// The driver's error quotes the connection string: it is not kept.
		return nil, ErrInvalidDSN
	}
	if o.SearchPath != "" {
		// A run-time parameter travels in the start-up packet of every
		// connection, where it replaces the one the DSN carries.
		config.RuntimeParams["search_path"] = o.SearchPath
	}

	db := stdlib.OpenDB(*config)
	if o.MaxOpenConns > 0 {
		db.SetMaxOpenConns(o.MaxOpenConns)
	}
	if o.MaxIdleConns > 0 {
		db.SetMaxIdleConns(o.MaxIdleConns)
	}
	if o.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(o.ConnMaxLifetime)
	}

	if err := db.PingContext(ctx); err != nil {
		// The pool never held a connection that worked; the failed ping is
		// the error to report.
		_ = db.Close()
		return nil, unavailable(ctx, err)
	}
	return db, nil
}

// unavailable returns the error of Open for a ping that failed with cause. What
// the driver, the network and the server say about a refused session names the
// host, the user, the database and the parameters of the DSN, so none of it is
// kept: the text is ErrUnavailable, the SQLSTATE of the server when there is one,
// and the error of ctx when ctx has ended.
func unavailable(ctx context.Context, cause error) error {
	err := ErrUnavailable
	if state := sqlState(cause); isSQLState(state) {
		err = fmt.Errorf("%w (SQLSTATE %s)", ErrUnavailable, state)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = fmt.Errorf("%w: %w", err, ctxErr)
	}
	return err
}

// isSQLState reports whether s has the form of a SQLSTATE: five digits or
// upper-case letters. The code is the one field of a server's answer that reaches
// an error of Open, so a server cannot put other text there.
func isSQLState(s string) bool {
	if len(s) != 5 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}
