package store_test

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The parts of the connection strings that the tests of Open make up. None of
// them may reach an error text.
const (
	dsnUser     = "zz-user-7f3a"
	dsnPassword = "k9Xq2LwZ7vTn"
	dsnDatabase = "zz-db-5e2b"
)

// closedPortURL returns a connection URL for a loopback port on which nothing
// listens, and that port. A refused connection on the loopback interface is
// not the network.
func closedPortURL(t *testing.T) (dsn, port string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a loopback port: %v", err)
	}
	port = strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	if err := l.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	return "postgres://" + dsnUser + ":" + dsnPassword + "@127.0.0.1:" + port + "/" + dsnDatabase +
		"?sslmode=disable&connect_timeout=5", port
}

// checkOpenFailure asserts what Open returns when it fails: a nil pool and an
// error that is the sentinel and whose text holds none of the given parts of
// the connection string.
func checkOpenFailure(t *testing.T, db *sql.DB, err, sentinel error, absent ...string) {
	t.Helper()
	if db != nil {
		t.Errorf("Open returned a pool together with its error, want a nil pool")
		_ = db.Close() // the pool must not exist; closing it only tidies up
	}
	if err == nil {
		t.Fatalf("Open returned a nil error, want one that is %q", sentinel)
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("errors.Is(err, %q) is false for the %T of Open", sentinel, err)
	}
	text := err.Error()
	for _, part := range absent {
		if strings.Contains(text, part) {
			t.Errorf("the error text of Open contains %q, a part of the connection string or of the options: %q", part, text)
		}
	}
}

// urlWithSearchPath returns the test DSN with the query parameter search_path
// set to path.
func urlWithSearchPath(t *testing.T, path string) string {
	t.Helper()
	u, err := url.Parse(storetest.DSN(t))
	if err != nil {
		t.Fatal("MARIGOLD_TEST_DSN is not a URL")
	}
	q := u.Query()
	q.Set("search_path", path)
	u.RawQuery = q.Encode()
	return u.String()
}

// AC-01-10: every connection of a pool that Open returns starts with the
// search path of Options.SearchPath: SHOW search_path returns the option as
// given and current_schemas(false) its schemas that exist, in order.
func TestOpenSetsTheSearchPathOfEveryConnection(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	path := schema + ",public"
	db := openPool(t, store.Options{SearchPath: path, MaxOpenConns: 3})
	ctx := t.Context()

	// Three connections held at the same time are three sessions.
	conns := make([]*sql.Conn, 3)
	for i := range conns {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("take connection %d of the pool: %v", i+1, err)
		}
		defer conn.Close()
		conns[i] = conn
	}
	pids := make(map[int]bool)
	for i, conn := range conns {
		var shown string
		if err := conn.QueryRowContext(ctx, "SHOW search_path").Scan(&shown); err != nil {
			t.Fatalf("connection %d: SHOW search_path: %v", i+1, err)
		}
		if shown != path {
			t.Errorf("connection %d: SHOW search_path = %q, want the option %q", i+1, shown, path)
		}
		var schemas []string
		if err := conn.QueryRowContext(ctx, "SELECT current_schemas(false)").Scan(&schemas); err != nil {
			t.Fatalf("connection %d: SELECT current_schemas(false): %v", i+1, err)
		}
		if want := []string{schema, "public"}; !slices.Equal(schemas, want) {
			t.Errorf("connection %d: current_schemas(false) = %q, want %q", i+1, schemas, want)
		}
		var pid int
		if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			t.Fatalf("connection %d: SELECT pg_backend_pid(): %v", i+1, err)
		}
		pids[pid] = true
	}
	if len(pids) != len(conns) {
		t.Fatalf("test error: %d connections held at once are %d sessions", len(conns), len(pids))
	}
}

// AC-01-10: a connection of the pool resolves a name without a schema in the
// search path of the option: a table created that way lands in the private
// schema.
func TestOpenResolvesUnqualifiedNamesInTheSearchPath(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	db := openPool(t, store.Options{SearchPath: schema + ",public", MaxOpenConns: 3})
	ctx := t.Context()

	if got := currentSchema(t, db); got != schema {
		t.Fatalf("current_schema() = %q, want the private schema %q", got, schema)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE open_probe (id int)"); err != nil {
		t.Fatalf("create a table without a schema name: %v", err)
	}
	if !tableExistsIn(t, db, schema, "open_probe") {
		t.Errorf("a table created without a schema name is not in the private schema %s", schema)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO open_probe VALUES (1)"); err != nil {
		t.Errorf("insert into the table without a schema name: %v", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+quoteIdent(schema)+".open_probe").Scan(&n); err != nil {
		t.Fatalf("count the rows of the table by its full name: %v", err)
	}
	if n != 1 {
		t.Errorf("the table of the private schema holds %d rows, want the 1 inserted without a schema name", n)
	}
}

// AC-01-10: db.Stats().MaxOpenConnections is Options.MaxOpenConns when that is
// above 0 and 0, no limit, otherwise.
func TestOpenLimitsOpenConnectionsToMaxOpenConns(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	tests := []struct {
		name string
		max  int
		want int
	}{
		{"three", 3, 3},
		{"one", 1, 1},
		{"zero means no limit", 0, 0},
		{"a negative number means no limit", -1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := openPool(t, store.Options{SearchPath: schema + ",public", MaxOpenConns: tc.max})
			if got := db.Stats().MaxOpenConnections; got != tc.want {
				t.Errorf("MaxOpenConns %d: db.Stats().MaxOpenConnections = %d, want %d", tc.max, got, tc.want)
			}
		})
	}
}

// AC-01-10: Options.MaxIdleConns above 0 is the number of idle connections the
// pool keeps, and database/sql's default of 2 stays otherwise.
func TestOpenKeepsMaxIdleConnsIdleConnections(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	tests := []struct {
		name     string
		maxIdle  int
		wantIdle int
	}{
		{"one", 1, 1},
		{"three", 3, 3},
		{"zero keeps the default of two", 0, 2},
		{"a negative number keeps the default of two", -1, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := openPool(t, store.Options{SearchPath: schema + ",public", MaxIdleConns: tc.maxIdle})
			ctx := t.Context()
			conns := make([]*sql.Conn, 3)
			for i := range conns {
				conn, err := db.Conn(ctx)
				if err != nil {
					t.Fatalf("take connection %d of the pool: %v", i+1, err)
				}
				if err := conn.PingContext(ctx); err != nil {
					t.Fatalf("ping connection %d of the pool: %v", i+1, err)
				}
				conns[i] = conn
			}
			for i, conn := range conns {
				if err := conn.Close(); err != nil {
					t.Fatalf("return connection %d to the pool: %v", i+1, err)
				}
			}
			stats := db.Stats()
			if stats.Idle != tc.wantIdle {
				t.Errorf("MaxIdleConns %d: the pool keeps %d of 3 returned connections idle, want %d", tc.maxIdle, stats.Idle, tc.wantIdle)
			}
			if want := int64(3 - tc.wantIdle); stats.MaxIdleClosed != want {
				t.Errorf("MaxIdleConns %d: the pool closed %d connections for the idle limit, want %d", tc.maxIdle, stats.MaxIdleClosed, want)
			}
		})
	}
}

// AC-01-10: Options.ConnMaxLifetime above 0 is the age at which a connection
// is closed; otherwise no connection is closed for its age.
func TestOpenClosesConnectionsAtConnMaxLifetime(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	ctx := t.Context()

	t.Run("a lifetime of one nanosecond", func(t *testing.T) {
		db := openPool(t, store.Options{SearchPath: schema + ",public", ConnMaxLifetime: time.Nanosecond})
		// The connection of the ping in Open is older than its lifetime when
		// the pool is asked again.
		for i := range 3 {
			if err := db.PingContext(ctx); err != nil {
				t.Fatalf("ping %d: %v", i+1, err)
			}
		}
		if got := db.Stats().MaxLifetimeClosed; got == 0 {
			t.Errorf("the pool closed no connection for its age although ConnMaxLifetime is one nanosecond")
		}
	})

	t.Run("no lifetime", func(t *testing.T) {
		db := openPool(t, store.Options{SearchPath: schema + ",public"})
		for i := range 3 {
			if err := db.PingContext(ctx); err != nil {
				t.Fatalf("ping %d: %v", i+1, err)
			}
		}
		if got := db.Stats().MaxLifetimeClosed; got != 0 {
			t.Errorf("the pool closed %d connections for their age although ConnMaxLifetime is zero", got)
		}
	})
}

// AC-01-10: the pool is a *sql.DB on the database/sql driver of pgx: Raw hands
// its callback a *stdlib.Conn and a server error is a *pgconn.PgError.
func TestOpenReturnsAPoolOnThePgxDriver(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	db := openPool(t, store.Options{SearchPath: schema + ",public", MaxOpenConns: 3})
	ctx := t.Context()

	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping the pool that Open returned: %v", err)
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("take a connection of the pool: %v", err)
	}
	called := false
	err = conn.Raw(func(driverConn any) error {
		called = true
		if _, ok := driverConn.(*stdlib.Conn); !ok {
			t.Errorf("Raw handed its callback a %T, want a *stdlib.Conn", driverConn)
		}
		return nil
	})
	if err != nil {
		t.Errorf("Raw returned the error %v", err)
	}
	if !called {
		t.Errorf("Raw did not call its callback")
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("return the connection to the pool: %v", err)
	}

	_, err = db.ExecContext(ctx, "SELECT 1/0")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("errors.As finds no *pgconn.PgError in the %T of a division by zero: %v", err, err)
	}
	if pgErr.Code != "22012" {
		t.Errorf("the server error of a division by zero has the code %q, want 22012", pgErr.Code)
	}
}

// AC-01-10: with an empty Options.SearchPath the parameters of the DSN are
// used unchanged: a search_path in the URL applies, and the zero Options give
// a pool without a limit.
func TestOpenKeepsTheSearchPathOfTheDSN(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	path := schema + ",public"
	ctx := t.Context()

	db := openPoolOn(t, urlWithSearchPath(t, path), store.Options{})

	if got := currentSchema(t, db); got != schema {
		t.Errorf("current_schema() = %q, want %q: the search_path of the URL", got, schema)
	}
	var shown string
	if err := db.QueryRowContext(ctx, "SHOW search_path").Scan(&shown); err != nil {
		t.Fatalf("SHOW search_path: %v", err)
	}
	if shown != path {
		t.Errorf("SHOW search_path = %q, want the search_path of the URL, %q", shown, path)
	}
	if got := db.Stats().MaxOpenConnections; got != 0 {
		t.Errorf("db.Stats().MaxOpenConnections = %d with the zero Options, want 0", got)
	}
}

// AC-01-10: a search path in Options replaces the one the DSN carries.
func TestOpenSearchPathOptionReplacesTheOneOfTheDSN(t *testing.T) {
	schema := currentSchema(t, storetest.EmptyDB(t))
	ctx := t.Context()

	db := openPoolOn(t, urlWithSearchPath(t, schema+",public"), store.Options{SearchPath: "public"})

	if got := currentSchema(t, db); got != "public" {
		t.Errorf("current_schema() = %q, want %q: the option replaces the search_path of the URL", got, "public")
	}
	var shown string
	if err := db.QueryRowContext(ctx, "SHOW search_path").Scan(&shown); err != nil {
		t.Fatalf("SHOW search_path: %v", err)
	}
	if shown != "public" {
		t.Errorf("SHOW search_path = %q, want the option %q", shown, "public")
	}
}

// AC-01-11: Open returns a nil pool and ErrInvalidDSN for a DSN that is empty
// or does not parse, and its text holds no part of the DSN. It attempts no
// connection, so the answer is the same when the context has ended.
func TestOpenRejectsAnInvalidDSN(t *testing.T) {
	tests := []struct {
		name   string
		dsn    string
		absent []string // further parts of this DSN
	}{
		{"the empty string", "", nil},
		{"a port that is not a number", "postgres://" + dsnUser + ":" + dsnPassword + "@127.0.0.1:notaport/" + dsnDatabase, []string{"notaport"}},
		{"an sslmode that does not exist", "postgres://" + dsnUser + ":" + dsnPassword + "@127.0.0.1/" + dsnDatabase + "?sslmode=bogus", []string{"bogus"}},
		{"a URL of another database system", "mysql://" + dsnUser + ":" + dsnPassword + "@127.0.0.1/" + dsnDatabase, []string{"mysql"}},
	}
	for _, tc := range tests {
		absent := append([]string{dsnUser, dsnPassword, dsnDatabase, "127.0.0.1"}, tc.absent...)
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), testBound)
			defer cancel()
			db, err := store.Open(ctx, tc.dsn, store.Options{})
			checkOpenFailure(t, db, err, store.ErrInvalidDSN, absent...)
		})
		t.Run(tc.name+" with a context that has ended", func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			db, err := store.Open(ctx, tc.dsn, store.Options{SearchPath: "zz-path-41ab,public", MaxOpenConns: 2})
			checkOpenFailure(t, db, err, store.ErrInvalidDSN, append(absent, "zz-path-41ab")...)
		})
	}
}

// AC-01-11: when nothing listens where the DSN points, Open returns a nil pool
// and ErrUnavailable, and its text holds neither the user, the password, the
// database name, the host nor the port of the DSN.
func TestOpenFailsWithErrUnavailableWhenNothingListens(t *testing.T) {
	dsn, port := closedPortURL(t)
	ctx, cancel := context.WithTimeout(t.Context(), testBound)
	defer cancel()

	db, err := store.Open(ctx, dsn, store.Options{})
	checkOpenFailure(t, db, err, store.ErrUnavailable, dsnUser, dsnPassword, dsnDatabase, "127.0.0.1", port)
}

// AC-01-11: when the context has ended, the error of Open is ErrUnavailable
// and the context's error at once, and still holds no part of the DSN.
func TestOpenFailsWithTheContextsErrorWhenTheContextHasEnded(t *testing.T) {
	tests := []struct {
		name string
		ctx  func(t *testing.T) context.Context
		want error
	}{
		{"cancelled", func(t *testing.T) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx
		}, context.Canceled},
		{"past its deadline", func(t *testing.T) context.Context {
			ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
			t.Cleanup(cancel)
			return ctx
		}, context.DeadlineExceeded},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dsn, port := closedPortURL(t)
			ctx := tc.ctx(t)
			if !errors.Is(ctx.Err(), tc.want) {
				t.Fatalf("test error: the context has the error %v, want %v", ctx.Err(), tc.want)
			}
			db, err := store.Open(ctx, dsn, store.Options{})
			checkOpenFailure(t, db, err, store.ErrUnavailable, dsnUser, dsnPassword, dsnDatabase, "127.0.0.1", port)
			if !errors.Is(err, tc.want) {
				t.Errorf("errors.Is(err, %v) is false for the error of Open with a context that has ended: %v", tc.want, err)
			}
		})
	}
}

// AC-01-11: when the server refuses the session, for a database that does not
// exist, for a user it does not accept or for a search path it rejects, Open
// returns a nil pool and ErrUnavailable, and its text holds neither the
// database name, the user, the password nor the search path, which the
// server's own message repeats.
func TestOpenFailsWithErrUnavailableWhenTheServerRefusesTheSession(t *testing.T) {
	t.Run("a database that does not exist", func(t *testing.T) {
		u, err := url.Parse(storetest.DSN(t))
		if err != nil {
			t.Fatal("MARIGOLD_TEST_DSN is not a URL")
		}
		u.Path = "/" + dsnDatabase
		u.RawPath = ""
		ctx, cancel := context.WithTimeout(t.Context(), testBound)
		defer cancel()

		db, err := store.Open(ctx, u.String(), store.Options{})
		checkOpenFailure(t, db, err, store.ErrUnavailable, dsnDatabase)
	})

	t.Run("a user the server does not accept", func(t *testing.T) {
		// Whether the server asks for a password or trusts its clients, it
		// refuses a role that does not exist and names it in its message.
		u, err := url.Parse(storetest.DSN(t))
		if err != nil {
			t.Fatal("MARIGOLD_TEST_DSN is not a URL")
		}
		u.User = url.UserPassword(dsnUser, dsnPassword)
		ctx, cancel := context.WithTimeout(t.Context(), testBound)
		defer cancel()

		db, err := store.Open(ctx, u.String(), store.Options{})
		checkOpenFailure(t, db, err, store.ErrUnavailable, dsnUser, dsnPassword)
	})

	t.Run("a search path the server rejects", func(t *testing.T) {
		// An unbalanced quote is not a list of identifiers: the server ends
		// the start-up with SQLSTATE 22023 and repeats the value.
		const rejected = `"zz-path-41ab`
		ctx, cancel := context.WithTimeout(t.Context(), testBound)
		defer cancel()

		db, err := store.Open(ctx, storetest.DSN(t), store.Options{SearchPath: rejected})
		checkOpenFailure(t, db, err, store.ErrUnavailable, rejected, "zz-path-41ab")
	})
}
