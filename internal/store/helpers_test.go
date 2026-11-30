package store_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// testBound limits every call that would hang on a wrong implementation.
const testBound = 30 * time.Second

// errBoom is the error a test function returns to fail on purpose.
var errBoom = errors.New("store_test: boom")

// The three repositories. They have no state, so one value of each serves
// every test.
var (
	usersRepo    = store.Users{}
	projectsRepo = store.Projects{}
	membersRepo  = store.Members{}
)

// bounded returns a context that ends with the test and at the latest after
// testBound.
func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testBound)
	t.Cleanup(cancel)
	return ctx
}

// currentSchema returns the current schema of q: the private schema of a pool
// that storetest made.
func currentSchema(t *testing.T, q store.DBTX) string {
	t.Helper()
	var schema string
	if err := q.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read the current schema: %v", err)
	}
	if schema == "" {
		t.Fatal("the current schema is empty")
	}
	return schema
}

// quoteIdent quotes a schema name for use in the SQL text of a test.
func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// tableExists reports whether the current schema of q holds the table. It asks
// the catalogue for that schema and never the search path, because public may
// hold a table of the same name.
func tableExists(t *testing.T, q store.DBTX, table string) bool {
	t.Helper()
	var exists bool
	err := q.QueryRowContext(t.Context(),
		"SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_tables WHERE schemaname = current_schema() AND tablename = $1)",
		table).Scan(&exists)
	if err != nil {
		t.Fatalf("look for the table %s: %v", table, err)
	}
	return exists
}

// tableExistsIn reports whether the named schema holds the table.
func tableExistsIn(t *testing.T, q store.DBTX, schema, table string) bool {
	t.Helper()
	var exists bool
	err := q.QueryRowContext(t.Context(),
		"SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_tables WHERE schemaname = $1 AND tablename = $2)",
		schema, table).Scan(&exists)
	if err != nil {
		t.Fatalf("look for the table %s.%s: %v", schema, table, err)
	}
	return exists
}

// tablesOf returns the names of the tables of the current schema of q, sorted
// byte by byte, whatever the collation of the database.
func tablesOf(t *testing.T, q store.DBTX) []string {
	t.Helper()
	rows, err := q.QueryContext(t.Context(),
		"SELECT tablename::text FROM pg_catalog.pg_tables WHERE schemaname = current_schema()")
	if err != nil {
		t.Fatalf("list the tables of the current schema: %v", err)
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
		t.Fatalf("list the tables of the current schema: %v", err)
	}
	slices.Sort(names)
	return names
}

// checkTables asserts which of the named tables the current schema of q holds.
func checkTables(t *testing.T, q store.DBTX, want bool, tables ...string) {
	t.Helper()
	for _, table := range tables {
		if got := tableExists(t, q, table); got != want {
			t.Errorf("table %s exists in the private schema: %v, want %v", table, got, want)
		}
	}
}

// openPool opens a pool on the test database with store.Open and closes it
// when the test ends.
func openPool(t *testing.T, o store.Options) *sql.DB {
	t.Helper()
	return openPoolOn(t, storetest.DSN(t), o)
}

// openPoolOn opens a pool with store.Open on dsn, a variant of the DSN of the
// test database, and closes it when the test ends.
func openPoolOn(t *testing.T, dsn string, o store.Options) *sql.DB {
	t.Helper()
	db, err := store.Open(t.Context(), dsn, o)
	if err != nil {
		t.Fatalf("store.Open on the test database with the options %+v: %v", o, err)
	}
	if db == nil {
		t.Fatalf("store.Open on the test database returned a nil pool and a nil error")
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the pool: %v", err)
		}
	})
	return db
}

// appliedRow is one row of the bookkeeping table.
type appliedRow struct {
	Version int
	Name    string
}

// appliedRows returns the rows of the bookkeeping table of the current schema
// of db in ascending order of version. The table is named with its schema, so
// that a table of the same name behind it in the search path can never answer.
// It may be called only after Up has created the table.
func appliedRows(t *testing.T, db *sql.DB) []appliedRow {
	t.Helper()
	schema := currentSchema(t, db)
	rows, err := db.QueryContext(t.Context(),
		"SELECT version, name FROM "+quoteIdent(schema)+".schema_migrations ORDER BY version")
	if err != nil {
		t.Fatalf("read the bookkeeping table of %s: %v", schema, err)
	}
	defer rows.Close()
	var out []appliedRow
	for rows.Next() {
		var r appliedRow
		if err := rows.Scan(&r.Version, &r.Name); err != nil {
			t.Fatalf("scan a bookkeeping row: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the bookkeeping table of %s: %v", schema, err)
	}
	return out
}

// rowsOf returns the bookkeeping rows that a schema holds when exactly the
// migrations ms are applied.
func rowsOf(ms []store.Migration) []appliedRow {
	out := make([]appliedRow, 0, len(ms))
	for _, m := range ms {
		out = append(out, appliedRow{Version: m.Version, Name: m.Name})
	}
	return out
}

// checkApplied asserts that the bookkeeping table of db holds exactly the rows
// of ms.
func checkApplied(t *testing.T, db *sql.DB, ms []store.Migration) {
	t.Helper()
	got, want := appliedRows(t, db), rowsOf(ms)
	if !slices.Equal(got, want) {
		t.Errorf("the bookkeeping table holds %v, want %v", got, want)
	}
}

// versionsOf returns the versions of ms in order.
func versionsOf(ms []store.Migration) []int {
	out := make([]int, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Version)
	}
	return out
}

// descending returns the versions from n down to 1.
func descending(n int) []int {
	out := make([]int, 0, n)
	for v := n; v >= 1; v-- {
		out = append(out, v)
	}
	return out
}

// checkVersions compares the versions a call returned with the expected ones.
// A nil and an empty slice are the same: the contract does not tell them apart.
func checkVersions(t *testing.T, call string, got, want []int) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s returned the versions %v, want %v", call, got, want)
	}
}

// checkRecorded asserts the recorded version of the current schema of m's pool.
func checkRecorded(t *testing.T, m *store.Migrator, want int) {
	t.Helper()
	got, err := m.Version(t.Context())
	if err != nil {
		t.Fatalf("Version returned the error %v, want %d", err, want)
	}
	if got != want {
		t.Errorf("Version = %d, want %d", got, want)
	}
}

// embedded returns the embedded migrations and fails the test when there is
// none.
func embedded(t *testing.T) []store.Migration {
	t.Helper()
	ms, err := store.Migrations()
	if err != nil {
		t.Fatalf("store.Migrations returned the error %v", err)
	}
	if len(ms) == 0 {
		t.Fatal("store.Migrations returned no migration")
	}
	return ms
}

// The tables of the test migrations. No real migration uses these names.
const (
	tableOne   = "mig_one"
	tableTwo   = "mig_two"
	tableThree = "mig_three"
)

// threeMigrations returns a valid set of three migrations. Migration k creates
// a table of its own and its Down drops it.
func threeMigrations() []store.Migration {
	return []store.Migration{
		{Version: 1, Name: "one", Up: "CREATE TABLE mig_one (id int);", Down: "DROP TABLE mig_one;"},
		{Version: 2, Name: "two", Up: "CREATE TABLE mig_two (id int);", Down: "DROP TABLE mig_two;"},
		{Version: 3, Name: "three", Up: "CREATE TABLE mig_three (id int);", Down: "DROP TABLE mig_three;"},
	}
}

// raise returns a statement that makes the server fail with the SQLSTATE code.
func raise(code string) string {
	return "DO $$ BEGIN RAISE EXCEPTION 'synthetic' USING ERRCODE = '" + code + "'; END $$"
}

// The statements that take and release an advisory lock of the current schema.
// With store.MigrationLockKey as $1 they are the migration lock of the
// contract.
const (
	lockSQL    = "SELECT pg_advisory_lock($1, hashtext(current_schema()))"
	tryLockSQL = "SELECT pg_try_advisory_lock($1, hashtext(current_schema()))"
	unlockSQL  = "SELECT pg_advisory_unlock($1, hashtext(current_schema()))"
)

// gateLockKey is the first key of an advisory lock of the tests' own: a test
// migration waits for it with pg_advisory_xact_lock while the test holds it.
const gateLockKey int32 = 725001

// holdLock takes the advisory lock (key, hashtext(current_schema())) on a
// connection of db of its own and returns the function that releases it and
// closes the connection. A session-level lock survives the return of a
// connection to the pool, so the caller defers the release: a cleanup would
// run after the context of the test has ended. The release may be called more
// than once.
func holdLock(t *testing.T, db *sql.DB, key int32) (release func()) {
	t.Helper()
	hold, err := db.Conn(t.Context())
	if err != nil {
		t.Fatalf("take a connection to hold the advisory lock %d: %v", key, err)
	}
	if _, err := hold.ExecContext(t.Context(), lockSQL, key); err != nil {
		_ = hold.Close() // the lock was not taken; the failure below is what matters
		t.Fatalf("take the advisory lock %d: %v", key, err)
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), testBound)
		defer cancel()
		var held bool
		if err := hold.QueryRowContext(ctx, unlockSQL, key).Scan(&held); err != nil {
			t.Errorf("release the advisory lock %d: %v", key, err)
		} else if !held {
			t.Errorf("pg_advisory_unlock returned false: the connection of the test did not hold the advisory lock %d", key)
		}
		if err := hold.Close(); err != nil {
			t.Errorf("close the connection that held the advisory lock %d: %v", key, err)
		}
	}
}

// holdMigrationLock holds the migration lock of the current schema of db, as
// another process that migrates the schema would.
func holdMigrationLock(t *testing.T, db *sql.DB) (release func()) {
	t.Helper()
	return holdLock(t, db, store.MigrationLockKey)
}

// awaitLockWaiter returns true as soon as a session waits for the advisory
// lock (key, hashtext(current_schema())) of the current schema of db, and
// false when done is closed first: the call under test returned without
// waiting. It asks the server in a loop and never sleeps; ctx bounds it.
func awaitLockWaiter(ctx context.Context, t *testing.T, db *sql.DB, key int32, done <-chan struct{}) bool {
	t.Helper()
	// pg_locks shows the two int4 keys of an advisory lock as the unsigned
	// classid and objid, with objsubid 2.
	const waiters = `SELECT count(*) FROM pg_catalog.pg_locks
WHERE locktype = 'advisory' AND NOT granted AND objsubid = 2
  AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
  AND classid::bigint = $1
  AND objid::bigint = (hashtext(current_schema())::bigint & 4294967295)`
	for {
		var n int
		if err := db.QueryRowContext(ctx, waiters, int64(key)).Scan(&n); err != nil {
			t.Fatalf("look for a session that waits for the advisory lock %d: %v", key, err)
		}
		if n > 0 {
			return true
		}
		select {
		case <-done:
			return false
		default:
		}
	}
}

// lockIsFree reports whether another session can take the migration lock of
// the current schema of db at once. It takes the lock on one connection and
// releases it there again: asking the pool twice could reach two sessions.
func lockIsFree(t *testing.T, db *sql.DB) bool {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatalf("take a connection to try the migration lock: %v", err)
	}
	defer conn.Close()
	var got bool
	if err := conn.QueryRowContext(t.Context(), tryLockSQL, store.MigrationLockKey).Scan(&got); err != nil {
		t.Fatalf("try the migration lock: %v", err)
	}
	if got {
		if _, err := conn.ExecContext(t.Context(), unlockSQL, store.MigrationLockKey); err != nil {
			t.Fatalf("release the migration lock after trying it: %v", err)
		}
	}
	return got
}
