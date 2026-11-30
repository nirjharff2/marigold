package storetest_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The two variables that storetest reads from the process environment.
const (
	envDSN     = "MARIGOLD_TEST_DSN"
	envRequire = "MARIGOLD_REQUIRE_DB"
)

// schemaName is the form of the name of a private schema.
var schemaName = regexp.MustCompile(`^test_[0-9a-f]{16}$`)

// schemaOf returns the current schema of a pool.
func schemaOf(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("SELECT current_schema(): %v", err)
	}
	return schema
}

// tablesIn returns the names of the tables of the named schema, sorted.
func tablesIn(t *testing.T, db *sql.DB, schema string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		"SELECT tablename::text FROM pg_catalog.pg_tables WHERE schemaname = $1 ORDER BY tablename", schema)
	if err != nil {
		t.Fatalf("list the tables of %s: %v", schema, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan a table name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list the tables of %s: %v", schema, err)
	}
	return names
}

// schemasNamed returns how many of the named schemas exist in the database.
func schemasNamed(t *testing.T, db *sql.DB, names []string) int {
	t.Helper()
	var n int
	err := db.QueryRowContext(t.Context(),
		"SELECT count(*) FROM pg_catalog.pg_namespace WHERE nspname::text = ANY($1::text[])", names).Scan(&n)
	if err != nil {
		t.Fatalf("count the schemas %q: %v", names, err)
	}
	return n
}

// checkPrivatePool asserts what DB and EmptyDB promise of their pool: a schema
// named test_ and 16 hexadecimal digits that is the current schema, followed
// by public in the search path, and no limit on open connections. It returns
// the name of the schema.
func checkPrivatePool(t *testing.T, db *sql.DB) string {
	t.Helper()
	if db == nil {
		t.Fatal("the helper returned a nil pool")
	}
	ctx := t.Context()
	schema := schemaOf(t, db)
	if !schemaName.MatchString(schema) {
		t.Errorf("current_schema() = %q, want a name that matches %s", schema, schemaName)
	}
	var schemas []string
	if err := db.QueryRowContext(ctx, "SELECT current_schemas(false)").Scan(&schemas); err != nil {
		t.Fatalf("SELECT current_schemas(false): %v", err)
	}
	if want := []string{schema, "public"}; !slices.Equal(schemas, want) {
		t.Errorf("current_schemas(false) = %q, want %q", schemas, want)
	}
	var path string
	if err := db.QueryRowContext(ctx, "SHOW search_path").Scan(&path); err != nil {
		t.Fatalf("SHOW search_path: %v", err)
	}
	if want := schema + ",public"; path != want {
		t.Errorf("SHOW search_path = %q, want %q", path, want)
	}
	if got := db.Stats().MaxOpenConnections; got != 0 {
		t.Errorf("db.Stats().MaxOpenConnections = %d, want 0: the only option of the pool is its search path", got)
	}
	if n := schemasNamed(t, db, []string{schema}); n != 1 {
		t.Errorf("the schema %s exists %d times in the database, want once", schema, n)
	}
	return schema
}

// AC-01-26: DB returns a pool on a private schema named test_ and 16
// hexadecimal digits, with that schema and public as its search path and every
// embedded migration applied in it.
func TestDBReturnsAPoolOnAPrivateSchemaWithEveryMigrationApplied(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	schema := checkPrivatePool(t, db)

	got, err := store.NewMigrator(db).Version(ctx)
	if err != nil {
		t.Fatalf("Version on the pool of DB returned the error %v", err)
	}
	if got != store.LatestVersion() {
		t.Errorf("the recorded version of the schema is %d, want store.LatestVersion(), %d", got, store.LatestVersion())
	}
	tables := tablesIn(t, db, schema)
	for _, table := range []string{"users", "projects", "project_members", "schema_migrations"} {
		if !slices.Contains(tables, table) {
			t.Errorf("the private schema holds the tables %q, want %s among them", tables, table)
		}
	}

	// The pool works: a repository writes into the private schema.
	u, err := store.Users{}.Create(ctx, db, "owner-1@example.test", "")
	if err != nil {
		t.Fatalf("Users.Create on the pool of DB: %v", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "`+schema+`".users WHERE id = $1`, u.ID).Scan(&n); err != nil {
		t.Fatalf("count the users of the private schema: %v", err)
	}
	if n != 1 {
		t.Errorf("the table users of the private schema holds %d rows with the id of the new user, want 1", n)
	}
}

// AC-01-26: EmptyDB returns a pool on a private schema of the same kind in
// which nothing is applied: no table, no bookkeeping, recorded version 0.
func TestEmptyDBReturnsAPoolOnAPrivateSchemaWithNothingApplied(t *testing.T) {
	db := storetest.EmptyDB(t)
	schema := checkPrivatePool(t, db)

	if tables := tablesIn(t, db, schema); len(tables) != 0 {
		t.Errorf("the schema of EmptyDB holds the tables %q, want none", tables)
	}
	got, err := store.NewMigrator(db).Version(t.Context())
	if err != nil {
		t.Fatalf("Version on the pool of EmptyDB returned the error %v", err)
	}
	if got != 0 {
		t.Errorf("the recorded version of the schema of EmptyDB is %d, want 0", got)
	}
	if tables := tablesIn(t, db, schema); len(tables) != 0 {
		t.Errorf("the schema of EmptyDB holds the tables %q after Version, want none", tables)
	}
}

// AC-01-26: each call of DB and EmptyDB creates a schema of its own: the names
// differ, and what is written through one pool does not exist for another.
func TestEveryCallReturnsAPoolOnASchemaOfItsOwn(t *testing.T) {
	ctx := t.Context()
	pools := []*sql.DB{storetest.DB(t), storetest.DB(t), storetest.EmptyDB(t), storetest.EmptyDB(t)}
	schemas := make([]string, len(pools))
	seen := make(map[string]bool)
	for i, db := range pools {
		schemas[i] = schemaOf(t, db)
		if seen[schemas[i]] {
			t.Errorf("two calls returned pools on the schema %s, want a schema for each call", schemas[i])
		}
		seen[schemas[i]] = true
	}
	if n := schemasNamed(t, pools[0], schemas); n != len(pools) {
		t.Errorf("%d of the %d schemas exist, want all of them", n, len(pools))
	}

	if _, err := pools[0].ExecContext(ctx, "CREATE TABLE only_here (id int)"); err != nil {
		t.Fatalf("create a table through the first pool: %v", err)
	}
	if _, err := pools[2].ExecContext(ctx, "CREATE TABLE only_there (id int)"); err != nil {
		t.Fatalf("create a table through the third pool: %v", err)
	}
	for i, db := range pools {
		tables := tablesIn(t, db, schemas[i])
		if got, want := slices.Contains(tables, "only_here"), i == 0; got != want {
			t.Errorf("pool %d: the table of the first pool exists in its schema: %v, want %v", i+1, got, want)
		}
		if got, want := slices.Contains(tables, "only_there"), i == 2; got != want {
			t.Errorf("pool %d: the table of the third pool exists in its schema: %v, want %v", i+1, got, want)
		}
	}

	// Rows are as private as tables: the two migrated schemas each have a
	// table users.
	const contact = "owner-1@example.test"
	if _, err := (store.Users{}).Create(ctx, pools[0], contact, ""); err != nil {
		t.Fatalf("Users.Create through the first pool: %v", err)
	}
	if _, err := (store.Users{}).ByContact(ctx, pools[1], contact); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Users.ByContact through the second pool returned the error %v for a user of the first, want ErrNotFound", err)
	}
}

// AC-01-26: after a test and its cleanups have finished, its schemas are gone
// and its pools are closed, also when the test closed a pool itself: the drop
// uses a connection of the helper's own.
func TestCleanupDropsTheSchemaAlsoWhenTheTestClosedThePool(t *testing.T) {
	outer := storetest.EmptyDB(t)
	cases := []struct {
		name        string
		closeDB     bool // the test closes the pool of DB
		closeEmpty  bool // the test closes the pool of EmptyDB
		createTable bool // the test leaves a table of its own behind
	}{
		{"the test closes the pool of DB", true, false, false},
		{"the test closes the pool of EmptyDB", false, true, true},
		{"the test closes no pool", false, false, true},
		{"the test closes both pools", true, true, false},
	}
	for _, tc := range cases {
		var (
			schemas []string
			pools   []*sql.DB
		)
		passed := t.Run(tc.name, func(t *testing.T) {
			db := storetest.DB(t)
			empty := storetest.EmptyDB(t)
			schemas = []string{schemaOf(t, db), schemaOf(t, empty)}
			pools = []*sql.DB{db, empty}
			if n := schemasNamed(t, outer, schemas); n != 2 {
				t.Fatalf("%d of the 2 schemas exist while the test runs, want both", n)
			}
			if tc.createTable {
				if _, err := empty.ExecContext(t.Context(), "CREATE TABLE left_behind (id int)"); err != nil {
					t.Fatalf("create a table in the schema of EmptyDB: %v", err)
				}
			}
			if tc.closeDB {
				if err := db.Close(); err != nil {
					t.Fatalf("close the pool of DB: %v", err)
				}
			}
			if tc.closeEmpty {
				if err := empty.Close(); err != nil {
					t.Fatalf("close the pool of EmptyDB: %v", err)
				}
			}
		})
		if !passed {
			t.Fatalf("the test %q failed", tc.name)
		}
		if n := schemasNamed(t, outer, schemas); n != 0 {
			t.Errorf("%s: %d of its 2 schemas exist after the test and its cleanups, want none", tc.name, n)
		}
		for i, pool := range pools {
			if err := pool.PingContext(t.Context()); err == nil {
				t.Errorf("%s: pool %d is still open after the test and its cleanups, want it closed", tc.name, i+1)
			}
		}
	}
}

// recorder is a testing.TB that the tests of the helpers control. It embeds
// the real testing.TB, which supplies the unexported method of the interface,
// and records what a helper does to it: a skip, a failure, every message.
// Like the real one, the six methods that end a test end the goroutine.
type recorder struct {
	testing.TB

	mu       sync.Mutex
	skipped  bool
	failed   bool
	messages []string
	cleanups []func()
}

func (r *recorder) note(skipped, failed bool, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skipped = r.skipped || skipped
	r.failed = r.failed || failed
	if message != "" {
		r.messages = append(r.messages, message)
	}
}

func (r *recorder) Helper() {}

func (r *recorder) Skip(args ...any) {
	r.note(true, false, fmt.Sprintln(args...))
	runtime.Goexit()
}

func (r *recorder) Skipf(format string, args ...any) {
	r.note(true, false, fmt.Sprintf(format, args...))
	runtime.Goexit()
}

func (r *recorder) SkipNow() {
	r.note(true, false, "")
	runtime.Goexit()
}

func (r *recorder) Fatal(args ...any) {
	r.note(false, true, fmt.Sprintln(args...))
	runtime.Goexit()
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.note(false, true, fmt.Sprintf(format, args...))
	runtime.Goexit()
}

func (r *recorder) FailNow() {
	r.note(false, true, "")
	runtime.Goexit()
}

func (r *recorder) Error(args ...any) { r.note(false, true, fmt.Sprintln(args...)) }

func (r *recorder) Errorf(format string, args ...any) {
	r.note(false, true, fmt.Sprintf(format, args...))
}

func (r *recorder) Fail() { r.note(false, true, "") }

func (r *recorder) Log(args ...any) { r.note(false, false, fmt.Sprintln(args...)) }

func (r *recorder) Logf(format string, args ...any) {
	r.note(false, false, fmt.Sprintf(format, args...))
}

func (r *recorder) Output() io.Writer { return recorderOutput{r} }

func (r *recorder) Failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed
}

func (r *recorder) Skipped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.skipped
}

func (r *recorder) Cleanup(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanups = append(r.cleanups, fn)
}

// recorderOutput records what a helper writes to the output of its test.
type recorderOutput struct{ r *recorder }

func (o recorderOutput) Write(p []byte) (int, error) {
	o.r.note(false, false, string(p))
	return len(p), nil
}

// outcome is what a helper did to the testing.TB it was given.
type outcome struct {
	returned bool // the helper returned to its caller
	skipped  bool
	failed   bool
	messages []string
}

// observe calls helper with a recorder on a goroutine of its own, waits for
// the goroutine to end and runs the cleanups the helper registered, last
// first.
func observe(t *testing.T, helper func(tb testing.TB)) outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	rec := &recorder{TB: t}
	returned := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		helper(rec)
		returned = true
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the helper neither returned nor ended its test within 30 seconds")
	}

	rec.mu.Lock()
	cleanups := rec.cleanups
	rec.cleanups = nil
	rec.mu.Unlock()
	for _, fn := range slices.Backward(cleanups) {
		fn()
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	return outcome{returned: returned, skipped: rec.skipped, failed: rec.failed, messages: slices.Clone(rec.messages)}
}

// checkNoneContains asserts that no recorded message contains one of the
// texts.
func checkNoneContains(t *testing.T, what string, out outcome, absent ...string) {
	t.Helper()
	for _, message := range out.messages {
		for _, text := range absent {
			if strings.Contains(message, text) {
				t.Errorf("%s: a message of the helper contains %q: %q", what, text, message)
			}
		}
	}
}

// helpers are the three functions of the package, each called for its effect
// on the testing.TB.
var helpers = []struct {
	name string
	call func(tb testing.TB)
}{
	{"DSN", func(tb testing.TB) { storetest.DSN(tb) }},
	{"DB", func(tb testing.TB) { storetest.DB(tb) }},
	{"EmptyDB", func(tb testing.TB) { storetest.EmptyDB(tb) }},
}

// AC-01-27: without MARIGOLD_TEST_DSN, DSN, DB and EmptyDB skip the test and
// do not return, whatever MARIGOLD_REQUIRE_DB holds other than exactly 1.
func TestHelpersSkipWithoutADSN(t *testing.T) {
	for _, require := range []string{"", "0", "true", "yes", "01", "1 ", "11"} {
		for _, h := range helpers {
			t.Run(fmt.Sprintf("%s with %s=%q", h.name, envRequire, require), func(t *testing.T) {
				t.Setenv(envDSN, "")
				t.Setenv(envRequire, require)
				out := observe(t, h.call)
				if !out.skipped {
					t.Errorf("the helper did not skip the test")
				}
				if out.failed {
					t.Errorf("the helper failed the test, want a skip: %q", out.messages)
				}
				if out.returned {
					t.Errorf("the helper returned, want it to end the test through Skip, Skipf or SkipNow")
				}
			})
		}
	}
}

// AC-01-27: without MARIGOLD_TEST_DSN and with MARIGOLD_REQUIRE_DB=1, DSN, DB
// and EmptyDB fail the test instead of skipping it, and do not return.
func TestHelpersFailWithoutADSNWhenTheDatabaseIsRequired(t *testing.T) {
	for _, h := range helpers {
		t.Run(h.name, func(t *testing.T) {
			t.Setenv(envDSN, "")
			t.Setenv(envRequire, "1")
			out := observe(t, h.call)
			if !out.failed {
				t.Errorf("the helper did not fail the test")
			}
			if out.skipped {
				t.Errorf("the helper skipped the test although the database is required")
			}
			if out.returned {
				t.Errorf("the helper returned, want it to end the test through Fatal, Fatalf or FailNow")
			}
		})
	}
}

// AC-01-27: a MARIGOLD_TEST_DSN that is not a postgres:// or postgresql:// URL
// fails the test, whatever MARIGOLD_REQUIRE_DB holds, and the message does not
// contain the value.
func TestHelpersFailForADSNThatIsNoPostgreSQLURL(t *testing.T) {
	const secret = "k9Xq2LwZ7vTn"
	values := []struct {
		name string
		dsn  string
	}{
		{"a keyword/value string", "host=localhost user=marigold"},
		{"a URL of another scheme", "mysql://u:p@h/db"},
		{"a URL of another scheme with a password", "mysql://zz-user-7f3a:" + secret + "@127.0.0.1/zz-db-5e2b"},
		{"a URL without a scheme", "//zz-user-7f3a:" + secret + "@127.0.0.1/zz-db-5e2b"},
		{"a scheme that only begins with postgres", "postgresqls://zz-user-7f3a:" + secret + "@127.0.0.1/zz-db-5e2b"},
		{"a PostgreSQL URL that does not parse", "postgres://zz-user-7f3a:" + secret + "@127.0.0.1:port/zz-db-5e2b"},
		{"a PostgreSQL URL after a space", " postgres://zz-user-7f3a:" + secret + "@127.0.0.1/zz-db-5e2b"},
	}
	for _, v := range values {
		for _, require := range []string{"", "1"} {
			for _, h := range helpers {
				t.Run(fmt.Sprintf("%s: %s with %s=%q", v.name, h.name, envRequire, require), func(t *testing.T) {
					t.Setenv(envDSN, v.dsn)
					t.Setenv(envRequire, require)
					out := observe(t, h.call)
					if !out.failed {
						t.Errorf("the helper did not fail the test")
					}
					if out.skipped {
						t.Errorf("the helper skipped the test, want a failure")
					}
					if out.returned {
						t.Errorf("the helper returned, want it to end the test through Fatal, Fatalf or FailNow")
					}
					checkNoneContains(t, h.name, out, v.dsn, secret)
				})
			}
		}
	}
}

// AC-01-27: a MARIGOLD_TEST_DSN that is a postgres:// or postgresql:// URL is
// returned by DSN unchanged, whatever MARIGOLD_REQUIRE_DB holds, without a
// skip and without a failure. DSN connects to nothing.
func TestDSNReturnsAPostgreSQLURLUnchanged(t *testing.T) {
	urls := []string{
		"postgresql://u:p@127.0.0.1:1/db?sslmode=disable",
		"postgres://u:p@127.0.0.1:1/db",
		"POSTGRES://U:P@127.0.0.1:1/DB?sslmode=disable&search_path=a%2Cpublic",
	}
	for i, dsn := range urls {
		for _, require := range []string{"", "1", "0"} {
			t.Run(fmt.Sprintf("URL %d with %s=%q", i+1, envRequire, require), func(t *testing.T) {
				t.Setenv(envDSN, dsn)
				t.Setenv(envRequire, require)
				var got string
				out := observe(t, func(tb testing.TB) { got = storetest.DSN(tb) })
				if !out.returned {
					t.Fatalf("DSN did not return; skipped %v, failed %v", out.skipped, out.failed)
				}
				if got != dsn {
					t.Errorf("DSN returned a value that is not the variable, unchanged")
				}
				if out.skipped || out.failed {
					t.Errorf("DSN skipped (%v) or failed (%v) the test for a PostgreSQL URL", out.skipped, out.failed)
				}
			})
		}
	}
}

// AC-01-27: when the database of the URL cannot be reached, DB and EmptyDB
// fail the test, also when MARIGOLD_REQUIRE_DB is not set, and no message
// contains the DSN or its password.
func TestDBAndEmptyDBFailWhenTheDatabaseCannotBeReached(t *testing.T) {
	const password = "k9Xq2LwZ7vTn"
	// A loopback port on which nothing listens: a refused connection there
	// is not the network.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a loopback port: %v", err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	if err := l.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	dsn := "postgres://zz-user-7f3a:" + password + "@127.0.0.1:" + port + "/zz-db-5e2b?sslmode=disable&connect_timeout=5"

	for _, require := range []string{"", "1"} {
		for _, h := range helpers[1:] {
			t.Run(fmt.Sprintf("%s with %s=%q", h.name, envRequire, require), func(t *testing.T) {
				t.Setenv(envDSN, dsn)
				t.Setenv(envRequire, require)
				out := observe(t, h.call)
				if !out.failed {
					t.Errorf("the helper did not fail the test")
				}
				if out.skipped {
					t.Errorf("the helper skipped the test, want a failure: the database is configured and cannot be reached")
				}
				if out.returned {
					t.Errorf("the helper returned, want it to end the test through Fatal, Fatalf or FailNow")
				}
				checkNoneContains(t, h.name, out, dsn, password)
			})
		}
	}

	t.Run("DSN connects to nothing", func(t *testing.T) {
		t.Setenv(envDSN, dsn)
		t.Setenv(envRequire, "")
		var got string
		out := observe(t, func(tb testing.TB) { got = storetest.DSN(tb) })
		if !out.returned || got != dsn || out.failed || out.skipped {
			t.Errorf("DSN did not return the URL of an unreachable database unchanged: returned %v, failed %v, skipped %v", out.returned, out.failed, out.skipped)
		}
	})
}
