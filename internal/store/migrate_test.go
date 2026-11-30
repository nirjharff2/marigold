package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The names of the contract for migration files and for the name part of one.
var (
	migrationFileName = regexp.MustCompile(`^[0-9]{4}_[a-z0-9_]+\.(up|down)\.sql$`)
	migrationName     = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// identityTables are the tables of migration 0001_identity.
var identityTables = []string{"users", "projects", "project_members"}

// AC-01-13: Migrations returns the embedded files as a set that is contiguous
// from version 1 and starts with identity, one element per pair of files, with
// the SQL of the files byte for byte.
func TestMigrationsReturnsTheEmbeddedFilesInOrder(t *testing.T) {
	ms, err := store.Migrations()
	if err != nil {
		t.Fatalf("Migrations returned the error %v, want nil", err)
	}
	if len(ms) == 0 {
		t.Fatal("Migrations returned no migration, want at least 0001_identity")
	}
	if ms[0].Version != 1 || ms[0].Name != "identity" {
		t.Errorf("the first migration is version %d, name %q, want version 1, name %q", ms[0].Version, ms[0].Name, "identity")
	}

	var wantFiles []string
	for i, m := range ms {
		if m.Version != i+1 {
			t.Errorf("element %d has the version %d, want %d", i, m.Version, i+1)
		}
		if !migrationName.MatchString(m.Name) {
			t.Errorf("element %d has the name %q, want one of [a-z0-9_]+", i, m.Name)
		}
		if m.Up == "" {
			t.Errorf("migration %d has an empty Up", m.Version)
		}
		if m.Down == "" {
			t.Errorf("migration %d has an empty Down", m.Version)
		}
		base := fmt.Sprintf("%04d_%s", m.Version, m.Name)
		for _, half := range []struct{ suffix, sql string }{{".up.sql", m.Up}, {".down.sql", m.Down}} {
			name := base + half.suffix
			wantFiles = append(wantFiles, name)
			file, err := os.ReadFile(filepath.Join("migrations", name))
			if err != nil {
				t.Errorf("read the file of migration %d: %v", m.Version, err)
				continue
			}
			if half.sql != string(file) {
				t.Errorf("migration %d does not hold the bytes of migrations/%s:\n got %q\nwant %q", m.Version, name, half.sql, file)
			}
		}
	}

	// Every embedded file belongs to a pair: the directory holds no other
	// .sql file than those of the migrations returned.
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read the directory migrations: %v", err)
	}
	var files []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		if !migrationFileName.MatchString(entry.Name()) {
			t.Errorf("the file migrations/%s does not match %s", entry.Name(), migrationFileName)
		}
		files = append(files, entry.Name())
	}
	slices.Sort(files)
	slices.Sort(wantFiles)
	if !slices.Equal(files, wantFiles) {
		t.Errorf("the directory migrations holds the SQL files %q, want exactly those of the migrations returned: %q", files, wantFiles)
	}
}

// AC-01-13: every call of Migrations returns a new slice: changing an element
// of one result does not change the next result.
func TestMigrationsReturnsANewSliceOnEveryCall(t *testing.T) {
	first, err := store.Migrations()
	if err != nil || len(first) == 0 {
		t.Fatalf("Migrations returned %d migrations and the error %v, want at least one and nil", len(first), err)
	}
	want := slices.Clone(first)
	for i := range first {
		first[i] = store.Migration{Version: -1, Name: "changed", Up: "SELECT 1/0", Down: "SELECT 1/0"}
	}

	second, err := store.Migrations()
	if err != nil {
		t.Fatalf("the second call of Migrations returned the error %v", err)
	}
	if !slices.Equal(second, want) {
		t.Errorf("changing the first result changed the second: got %v, want %v", second, want)
	}
	if len(second) > 0 && &second[0] == &first[0] {
		t.Errorf("two calls of Migrations returned the same slice, want a new one on every call")
	}
}

// AC-01-13: LatestVersion is the number of embedded migrations.
func TestMigrationsLatestVersionIsTheirNumber(t *testing.T) {
	ms := embedded(t)
	if got := store.LatestVersion(); got != len(ms) {
		t.Errorf("LatestVersion() = %d, want %d, the length of Migrations()", got, len(ms))
	}
	if last := ms[len(ms)-1].Version; store.LatestVersion() != last {
		t.Errorf("LatestVersion() = %d, want %d, the version of the newest migration", store.LatestVersion(), last)
	}
}

// AC-01-1: Up on an empty schema applies every embedded migration in ascending
// order, returns their versions, creates the tables and records one row per
// migration in the bookkeeping table of that schema.
func TestMigratorUpAppliesEveryEmbeddedMigrationInOrder(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := embedded(t)
	m := store.NewMigrator(db)
	before := db.Stats().InUse

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up on an empty schema returned the error %v, want nil", err)
	}
	checkVersions(t, "Up on an empty schema", applied, versionsOf(ms))
	checkRecorded(t, m, store.LatestVersion())
	checkTables(t, db, true, identityTables...)
	checkTables(t, db, true, "schema_migrations")
	checkApplied(t, db, ms)
	checkInUse(t, db, before)
}

// appliedAt returns the applied_at of every bookkeeping row of the current
// schema of db as text, in ascending order of version.
func appliedAt(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		"SELECT applied_at::text FROM "+quoteIdent(currentSchema(t, db))+".schema_migrations ORDER BY version")
	if err != nil {
		t.Fatalf("read applied_at of the bookkeeping table: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			t.Fatalf("scan applied_at: %v", err)
		}
		out = append(out, at)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read applied_at of the bookkeeping table: %v", err)
	}
	return out
}

// AC-01-1: a second Up applies nothing: it returns no version and a nil error
// and leaves the bookkeeping rows as they were.
func TestMigratorUpAppliesNothingTheSecondTime(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := embedded(t)
	m := store.NewMigrator(db)

	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("the first Up returned the error %v", err)
	}
	stamps := appliedAt(t, db)

	callers := []struct {
		name string
		m    *store.Migrator
	}{
		{"the same migrator", m},
		{"another migrator on the pool", store.NewMigrator(db)},
	}
	for _, c := range callers {
		applied, err := c.m.Up(ctx)
		if err != nil {
			t.Errorf("a second Up by %s returned the error %v, want nil", c.name, err)
		}
		checkVersions(t, "a second Up by "+c.name, applied, nil)
		checkApplied(t, db, ms)
		if got := appliedAt(t, db); !slices.Equal(got, stamps) {
			t.Errorf("a second Up by %s changed applied_at of the bookkeeping rows: %q, before %q", c.name, got, stamps)
		}
	}
	checkRecorded(t, m, store.LatestVersion())
	checkTables(t, db, true, identityTables...)
}

// AC-01-2: Down with the number of applied migrations reverts every embedded
// migration from the latest down to 1; none of the tables of the migration
// exists afterwards, the bookkeeping table stays, empty, and Up restores
// everything.
func TestMigratorDownRevertsEveryEmbeddedMigrationAndUpRestoresThem(t *testing.T) {
	db := storetest.DB(t)
	ctx := bounded(t)
	ms := embedded(t)
	m := store.NewMigrator(db)
	latest := store.LatestVersion()
	checkTables(t, db, true, identityTables...)

	reverted, err := m.Down(ctx, latest)
	if err != nil {
		t.Fatalf("Down(%d) returned the error %v, want nil", latest, err)
	}
	checkVersions(t, fmt.Sprintf("Down(%d)", latest), reverted, descending(latest))
	checkRecorded(t, m, 0)
	checkTables(t, db, false, identityTables...)
	checkTables(t, db, true, "schema_migrations")
	if rows := appliedRows(t, db); len(rows) != 0 {
		t.Errorf("the bookkeeping table holds %v after everything was reverted, want no row", rows)
	}

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up after Down returned the error %v, want nil", err)
	}
	checkVersions(t, "Up after Down", applied, versionsOf(ms))
	checkRecorded(t, m, latest)
	checkTables(t, db, true, identityTables...)
	checkApplied(t, db, ms)
}

// AC-01-2: Down(n) reverts the newest n applied migrations in descending
// order, each with its bookkeeping row, and an Up afterwards applies them
// again in ascending order.
func TestMigratorDownRevertsTheNewestStepsInDescendingOrder(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	m := store.NewMigratorFrom(db, ms)

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}
	checkVersions(t, "Up", applied, []int{1, 2, 3})
	checkTables(t, db, true, tableOne, tableTwo, tableThree)

	reverted, err := m.Down(ctx, 2)
	if err != nil {
		t.Fatalf("Down(2) returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(2)", reverted, []int{3, 2})
	checkRecorded(t, m, 1)
	checkTables(t, db, true, tableOne)
	checkTables(t, db, false, tableTwo, tableThree)
	checkApplied(t, db, ms[:1])

	applied, err = m.Up(ctx)
	if err != nil {
		t.Fatalf("Up after Down(2) returned the error %v, want nil", err)
	}
	checkVersions(t, "Up after Down(2)", applied, []int{2, 3})
	checkRecorded(t, m, 3)
	checkTables(t, db, true, tableOne, tableTwo, tableThree)
	checkApplied(t, db, ms)

	reverted, err = m.Down(ctx, 1)
	if err != nil {
		t.Fatalf("Down(1) returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(1)", reverted, []int{3})
	checkRecorded(t, m, 2)
	checkTables(t, db, true, tableOne, tableTwo)
	checkTables(t, db, false, tableThree)
	checkApplied(t, db, ms[:2])
}

// column is one column of a table as information_schema.columns describes it.
type column struct {
	Name     string
	Type     string
	Nullable string
}

// columnsOf returns the columns of a table of the current schema of q in the
// order of their definition.
func columnsOf(t *testing.T, q store.DBTX, table string) []column {
	t.Helper()
	rows, err := q.QueryContext(t.Context(),
		`SELECT column_name::text, data_type::text, is_nullable::text
FROM information_schema.columns
WHERE table_schema = current_schema() AND table_name = $1
ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatalf("read the columns of %s: %v", table, err)
	}
	defer rows.Close()
	var out []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.Name, &c.Type, &c.Nullable); err != nil {
			t.Fatalf("scan a column of %s: %v", table, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the columns of %s: %v", table, err)
	}
	return out
}

// AC-01-2: migration 0001_identity holds the statements of the contract.
// Applied alone to an empty schema, its up creates exactly the tables users,
// projects and project_members with the columns and defaults of the DDL and
// the index project_members_user_id; its down removes all of them.
func TestMigrationIdentityCreatesAndDropsTheTablesOfTheContract(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	first := embedded(t)[:1]
	m := store.NewMigratorFrom(db, first)

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up of migration 1 alone returned the error %v, want nil", err)
	}
	checkVersions(t, "Up of migration 1 alone", applied, []int{1})

	wantTables := []string{"project_members", "projects", "schema_migrations", "users"}
	if got := tablesOf(t, db); !slices.Equal(got, wantTables) {
		t.Errorf("after migration 1 the schema holds the tables %q, want exactly %q", got, wantTables)
	}

	const timestamptz = "timestamp with time zone"
	wantColumns := map[string][]column{
		"users": {
			{"id", "uuid", "NO"},
			{"contact", "text", "NO"},
			{"locale", "text", "NO"},
			{"auth", "jsonb", "NO"},
			{"created_at", timestamptz, "NO"},
		},
		"projects": {
			{"id", "uuid", "NO"},
			{"owner_id", "uuid", "NO"},
			{"title", "text", "NO"},
			{"tradition", "text", "NO"},
			{"wedding_date", "date", "YES"},
			{"retention_until", timestamptz, "NO"},
			{"created_at", timestamptz, "NO"},
		},
		"project_members": {
			{"project_id", "uuid", "NO"},
			{"user_id", "uuid", "NO"},
			{"role", "text", "NO"},
		},
	}
	for _, table := range identityTables {
		if got, want := columnsOf(t, db, table), wantColumns[table]; !slices.Equal(got, want) {
			t.Errorf("the table %s has the columns (name, type, nullable)\n %v\nwant\n %v", table, got, want)
		}
	}

	// The column defaults, asked of the database itself.
	userID, projectID := uuid.NewV7(), uuid.NewV7()
	var (
		locale, auth string
		userCreated  bool
	)
	err = db.QueryRowContext(ctx,
		"INSERT INTO users (id, contact) VALUES ($1, $2) RETURNING locale, auth::text, created_at <= now()",
		userID, "defaults-1@example.test").Scan(&locale, &auth, &userCreated)
	if err != nil {
		t.Fatalf("insert a user with the column defaults: %v", err)
	}
	if locale != "en" || auth != "{}" || !userCreated {
		t.Errorf("the defaults of users are locale %q, auth %s, created_at set %v; want locale %q, auth {} and now()", locale, auth, userCreated, "en")
	}
	var (
		tradition      string
		noDay, created bool
	)
	err = db.QueryRowContext(ctx,
		`INSERT INTO projects (id, owner_id, title, retention_until) VALUES ($1, $2, 'Card A', now())
RETURNING tradition, wedding_date IS NULL, created_at <= now()`,
		projectID, userID).Scan(&tradition, &noDay, &created)
	if err != nil {
		t.Fatalf("insert a project with the column defaults: %v", err)
	}
	if tradition != "" || !noDay || !created {
		t.Errorf("the defaults of projects are tradition %q, wedding_date NULL %v, created_at set %v; want an empty tradition, NULL and now()", tradition, noDay, created)
	}

	// The one index that backs no constraint.
	rows, err := db.QueryContext(ctx, `SELECT c.relname::text
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conindid = i.indexrelid)
ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("list the indexes of the schema: %v", err)
	}
	var indexes []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan an index name: %v", err)
		}
		indexes = append(indexes, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatalf("list the indexes of the schema: %v", err)
	}
	if want := []string{"project_members_user_id"}; !slices.Equal(indexes, want) {
		t.Errorf("the indexes that back no constraint are %q, want exactly %q", indexes, want)
	}
	var indexTable, indexDef string
	err = db.QueryRowContext(ctx,
		"SELECT tablename::text, indexdef FROM pg_catalog.pg_indexes WHERE schemaname = current_schema() AND indexname = 'project_members_user_id'").
		Scan(&indexTable, &indexDef)
	if err != nil {
		t.Fatalf("read the definition of project_members_user_id: %v", err)
	}
	if indexTable != "project_members" || !strings.HasSuffix(indexDef, "(user_id)") {
		t.Errorf("project_members_user_id is defined on %s as %q, want an index on project_members (user_id)", indexTable, indexDef)
	}

	reverted, err := m.Down(ctx, 1)
	if err != nil {
		t.Fatalf("Down of migration 1 returned the error %v, want nil", err)
	}
	checkVersions(t, "Down of migration 1", reverted, []int{1})
	if got, want := tablesOf(t, db), []string{"schema_migrations"}; !slices.Equal(got, want) {
		t.Errorf("after the down of migration 1 the schema holds the tables %q, want only %q", got, want)
	}
	var left int
	err = db.QueryRowContext(ctx,
		"SELECT count(*) FROM pg_catalog.pg_indexes WHERE schemaname = current_schema() AND indexname = 'project_members_user_id'").Scan(&left)
	if err != nil {
		t.Fatalf("look for project_members_user_id after the down: %v", err)
	}
	if left != 0 {
		t.Errorf("the index project_members_user_id exists after the down of migration 1")
	}
}

// AC-01-3: a migration whose SQL fails is rolled back: none of its statements
// has an effect, no bookkeeping row is written for it, the recorded version is
// that of the migration before it, and Up returns the versions it committed
// together with an error that wraps the driver's.
func TestMigratorUpRollsBackAFailingMigration(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	ms[1].Up = "CREATE TABLE mig_two (id int); INSERT INTO mig_two VALUES (1); SELECT 1/0;"
	m := store.NewMigratorFrom(db, ms)

	for attempt := 1; attempt <= 2; attempt++ {
		applied, err := m.Up(ctx)
		if attempt == 1 {
			checkVersions(t, "Up with a failing second migration", applied, []int{1})
		} else {
			// The first migration is committed; the second fails again.
			checkVersions(t, "a second Up with a failing second migration", applied, nil)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("attempt %d: errors.As finds no *pgconn.PgError in the error of Up: %v", attempt, err)
		}
		if pgErr.Code != "22012" {
			t.Errorf("attempt %d: the error of Up has the SQLSTATE %q, want 22012", attempt, pgErr.Code)
		}
		checkRecorded(t, m, 1)
		checkTables(t, db, true, tableOne)
		checkTables(t, db, false, tableTwo, tableThree)
		checkApplied(t, db, ms[:1])
	}
}

// AC-01-3: a migration whose Down SQL fails is rolled back and stays applied
// and recorded; Down stops there and returns the versions it reverted before,
// together with an error that wraps the driver's.
func TestMigratorDownKeepsAMigrationWhoseDownFails(t *testing.T) {
	t.Run("the only migration", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		ctx := bounded(t)
		ms := []store.Migration{
			{Version: 1, Name: "one", Up: "CREATE TABLE mig_one (id int);", Down: "DROP TABLE mig_one; SELECT 1/0;"},
		}
		m := store.NewMigratorFrom(db, ms)
		if _, err := m.Up(ctx); err != nil {
			t.Fatalf("Up returned the error %v, want nil", err)
		}

		reverted, err := m.Down(ctx, 1)
		checkVersions(t, "Down(1) with a failing Down SQL", reverted, nil)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("errors.As finds no *pgconn.PgError in the error of Down: %v", err)
		}
		if pgErr.Code != "22012" {
			t.Errorf("the error of Down has the SQLSTATE %q, want 22012", pgErr.Code)
		}
		checkRecorded(t, m, 1)
		checkTables(t, db, true, tableOne)
		checkApplied(t, db, ms)
	})

	t.Run("the second of three", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		ctx := bounded(t)
		ms := threeMigrations()
		ms[1].Down = "DROP TABLE mig_two; SELECT 1/0;"
		m := store.NewMigratorFrom(db, ms)
		if _, err := m.Up(ctx); err != nil {
			t.Fatalf("Up returned the error %v, want nil", err)
		}

		reverted, err := m.Down(ctx, 3)
		checkVersions(t, "Down(3) with a failing Down SQL of migration 2", reverted, []int{3})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("errors.As finds no *pgconn.PgError in the error of Down: %v", err)
		}
		if pgErr.Code != "22012" {
			t.Errorf("the error of Down has the SQLSTATE %q, want 22012", pgErr.Code)
		}
		checkRecorded(t, m, 2)
		checkTables(t, db, true, tableOne, tableTwo)
		checkTables(t, db, false, tableThree)
		checkApplied(t, db, ms[:2])
	})
}

// AC-01-3: the SQL of a migration is sent as one command, so every one of its
// statements runs, in the migration's transaction; a semicolon inside a
// literal or a dollar-quoted body ends no statement. An empty SQL text does
// nothing and is not an error: the migration is recorded all the same.
func TestMigratorRunsEveryStatementOfAMigrationAndAcceptsEmptySQL(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := []store.Migration{
		{
			Version: 1,
			Name:    "several",
			Up: `CREATE TABLE mig_one (note text);
INSERT INTO mig_one VALUES ('a;b'), ('costs $1'); -- a comment; with a semicolon
DO $$ BEGIN INSERT INTO mig_one VALUES ('from a block'); PERFORM 1; END $$;
CREATE TABLE mig_two (note text);
INSERT INTO mig_two SELECT note FROM mig_one;`,
			Down: "DROP TABLE mig_two;\nDROP TABLE mig_one;",
		},
		{Version: 2, Name: "empty", Up: "", Down: ""},
		{Version: 3, Name: "three", Up: "CREATE TABLE mig_three (id int);", Down: "DROP TABLE mig_three;"},
	}
	m := store.NewMigratorFrom(db, ms)

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}
	checkVersions(t, "Up", applied, []int{1, 2, 3})
	checkApplied(t, db, ms)
	checkTables(t, db, true, tableOne, tableTwo, tableThree)

	schema := quoteIdent(currentSchema(t, db))
	rows, err := db.QueryContext(ctx, "SELECT note FROM "+schema+".mig_two ORDER BY note")
	if err != nil {
		t.Fatalf("read the rows the last statement of migration 1 copied: %v", err)
	}
	var notes []string
	for rows.Next() {
		var note string
		if err := rows.Scan(&note); err != nil {
			t.Fatalf("scan a note: %v", err)
		}
		notes = append(notes, note)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatalf("read the rows the last statement of migration 1 copied: %v", err)
	}
	if want := []string{"a;b", "costs $1", "from a block"}; !slices.Equal(notes, want) {
		t.Errorf("the statements of migration 1 left the notes %q, want %q", notes, want)
	}

	reverted, err := m.Down(ctx, 3)
	if err != nil {
		t.Fatalf("Down(3) returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(3)", reverted, []int{3, 2, 1})
	checkRecorded(t, m, 0)
	checkTables(t, db, false, tableOne, tableTwo, tableThree)
}

// upResult is what one call of Up returned.
type upResult struct {
	applied []int
	err     error
}

// concurrentUps starts n goroutines behind a barrier, each calling Up on the
// migrator that migrator(i) returns, and waits for all of them.
func concurrentUps(ctx context.Context, n int, migrator func(i int) *store.Migrator) []upResult {
	start := make(chan struct{})
	results := make([]upResult, n)
	var wg sync.WaitGroup
	for i := range n {
		m := migrator(i)
		wg.Go(func() {
			<-start
			applied, err := m.Up(ctx)
			results[i] = upResult{applied: applied, err: err}
		})
	}
	close(start)
	wg.Wait()
	return results
}

// checkConcurrentUps asserts that every call returned a nil error and that the
// results together hold every version of want exactly once.
func checkConcurrentUps(t *testing.T, results []upResult, want []int) {
	t.Helper()
	var all []int
	for i, r := range results {
		if r.err != nil {
			t.Errorf("call %d of Up returned the error %v, want nil", i, r.err)
		}
		if !slices.IsSorted(r.applied) {
			t.Errorf("call %d of Up returned the versions %v, want them in ascending order", i, r.applied)
		}
		all = append(all, r.applied...)
	}
	slices.Sort(all)
	if !slices.Equal(all, want) {
		t.Errorf("together the %d calls of Up applied the versions %v, want every one of %v exactly once", len(results), all, want)
	}
}

// AC-01-4: two Up calls that run at the same time against one empty schema,
// each from a migrator of its own, apply every embedded migration exactly
// once and both return a nil error.
func TestMigratorConcurrentUpAppliesEachEmbeddedMigrationOnce(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := embedded(t)
	before := db.Stats().InUse

	results := concurrentUps(ctx, 2, func(int) *store.Migrator { return store.NewMigrator(db) })

	checkConcurrentUps(t, results, versionsOf(ms))
	checkApplied(t, db, ms)
	checkRecorded(t, store.NewMigrator(db), store.LatestVersion())
	checkTables(t, db, true, identityTables...)
	checkInUse(t, db, before)
}

// AC-01-4: four Up calls on one migrator and a pool of two connections, made
// to overlap by a migration that sleeps, apply each migration exactly once and
// all return a nil error.
func TestMigratorConcurrentUpOnASmallPoolAppliesEachMigrationOnce(t *testing.T) {
	observer := storetest.EmptyDB(t)
	ctx := bounded(t)
	pool := openPool(t, store.Options{MaxOpenConns: 2, SearchPath: currentSchema(t, observer) + ",public"})
	ms := threeMigrations()
	ms[0].Up += " SELECT pg_sleep(0.2);"
	m := store.NewMigratorFrom(pool, ms)

	results := concurrentUps(ctx, 4, func(int) *store.Migrator { return m })

	checkConcurrentUps(t, results, []int{1, 2, 3})
	checkApplied(t, observer, ms)
	checkRecorded(t, m, 3)
	checkTables(t, observer, true, tableOne, tableTwo, tableThree)
	checkInUse(t, pool, 0)
}

// AC-01-14: Version returns 0 on a schema where nothing is applied and only
// reads: it creates no table there.
func TestMigratorVersionIsZeroOnAnEmptySchemaAndCreatesNothing(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	migrators := []struct {
		name string
		m    *store.Migrator
	}{
		{"over the embedded migrations", store.NewMigrator(db)},
		{"over a set of the test", store.NewMigratorFrom(db, threeMigrations())},
	}
	for _, tc := range migrators {
		for call := 1; call <= 2; call++ {
			got, err := tc.m.Version(ctx)
			if err != nil {
				t.Fatalf("call %d of Version %s returned the error %v, want nil", call, tc.name, err)
			}
			if got != 0 {
				t.Errorf("call %d of Version %s = %d on an empty schema, want 0", call, tc.name, got)
			}
		}
	}
	if tables := tablesOf(t, db); len(tables) != 0 {
		t.Errorf("after Version the schema holds the tables %q, want none: Version creates nothing", tables)
	}
}

// AC-01-14: after Up the bookkeeping table holds one row per migration with
// its version, its name as given, which the migrator does not validate, and
// the database's now() as applied_at.
func TestMigratorUpRecordsOneRowPerMigration(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	ms[1].Name = "Two, with spaces; 'quotes' and UPPER case"
	ms[2].Name = ""
	m := store.NewMigratorFrom(db, ms)

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}
	checkVersions(t, "Up", applied, []int{1, 2, 3})
	want := []appliedRow{{1, "one"}, {2, "Two, with spaces; 'quotes' and UPPER case"}, {3, ""}}
	if got := appliedRows(t, db); !slices.Equal(got, want) {
		t.Errorf("the bookkeeping table holds %v, want %v", got, want)
	}
	checkRecorded(t, m, 3)

	var missing, implausible int
	err = db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE applied_at IS NULL),
       count(*) FILTER (WHERE applied_at > now() OR applied_at < now() - interval '1 hour')
FROM `+quoteIdent(currentSchema(t, db))+".schema_migrations").Scan(&missing, &implausible)
	if err != nil {
		t.Fatalf("read applied_at of the bookkeeping table: %v", err)
	}
	if missing != 0 {
		t.Errorf("%d bookkeeping rows have no applied_at, want the database's now() in every row", missing)
	}
	if implausible != 0 {
		t.Errorf("%d bookkeeping rows have an applied_at that is not the database's now() of a moment ago", implausible)
	}
}

// AC-01-14: an Up that fails returns the versions it committed before the
// failure, and the recorded version is that of the last committed migration.
func TestMigratorUpReturnsTheVersionsCommittedBeforeAFailure(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	ms[2].Up = "SELECT 1/0"
	m := store.NewMigratorFrom(db, ms)

	applied, err := m.Up(ctx)
	if err == nil {
		t.Fatalf("Up with a failing third migration returned a nil error")
	}
	if code := sqlState(err); code != "22012" {
		t.Errorf("the error of Up holds the SQLSTATE %q, want 22012 of the driver's error: %v", code, err)
	}
	checkVersions(t, "Up with a failing third migration", applied, []int{1, 2})
	checkRecorded(t, m, 2)
	checkApplied(t, db, ms[:2])
	checkTables(t, db, true, tableOne, tableTwo)
	checkTables(t, db, false, tableThree)
}

// AC-01-14: Version takes no lock: it does not wait while another session
// holds the migration lock of the schema.
func TestMigratorVersionDoesNotWaitForTheMigrationLock(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	m := store.NewMigratorFrom(db, ms)

	versionWhileLocked := func(want int) {
		t.Helper()
		release := holdMigrationLock(t, db)
		defer release()
		got, err := m.Version(ctx)
		if err != nil {
			t.Fatalf("Version returned the error %v while another session held the migration lock, want %d", err, want)
		}
		if got != want {
			t.Errorf("Version = %d while another session held the migration lock, want %d", got, want)
		}
	}

	versionWhileLocked(0)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}
	versionWhileLocked(3)
}

// AC-01-15: Down on a schema where nothing is applied reverts nothing and
// returns a nil error.
func TestMigratorDownOnAnEmptySchemaRevertsNothing(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	m := store.NewMigratorFrom(db, threeMigrations())

	for _, steps := range []int{1, 10} {
		reverted, err := m.Down(ctx, steps)
		if err != nil {
			t.Errorf("Down(%d) on an empty schema returned the error %v, want nil", steps, err)
		}
		checkVersions(t, fmt.Sprintf("Down(%d) on an empty schema", steps), reverted, nil)
	}
	checkRecorded(t, m, 0)
	checkTables(t, db, false, tableOne, tableTwo, tableThree)
}

// AC-01-15: Down reverts nothing for steps below 1, reverts everything for
// steps above what is applied, and reverts nothing once the recorded version
// is 0; Up then applies everything again, and nothing the time after.
func TestMigratorDownRevertsNothingBelowOneStepAndEverythingAboveWhatIsApplied(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	m := store.NewMigratorFrom(db, ms)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}

	for _, steps := range []int{0, -1, math.MinInt} {
		reverted, err := m.Down(ctx, steps)
		if err != nil {
			t.Errorf("Down(%d) returned the error %v, want nil", steps, err)
		}
		checkVersions(t, fmt.Sprintf("Down(%d)", steps), reverted, nil)
		checkRecorded(t, m, 3)
	}
	checkTables(t, db, true, tableOne, tableTwo, tableThree)

	reverted, err := m.Down(ctx, 10)
	if err != nil {
		t.Fatalf("Down(10) returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(10) with three applied", reverted, []int{3, 2, 1})
	checkRecorded(t, m, 0)
	checkTables(t, db, false, tableOne, tableTwo, tableThree)

	reverted, err = m.Down(ctx, 1)
	if err != nil {
		t.Errorf("Down(1) at version 0 returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(1) at version 0", reverted, nil)

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up after Down(10) returned the error %v, want nil", err)
	}
	checkVersions(t, "Up after Down(10)", applied, []int{1, 2, 3})

	applied, err = m.Up(ctx)
	if err != nil {
		t.Errorf("one more Up returned the error %v, want nil", err)
	}
	checkVersions(t, "one more Up", applied, nil)
	checkRecorded(t, m, 3)
	checkApplied(t, db, ms)
}

// AC-01-15: on a schema whose recorded version is above the last version of
// the migrator's set, Up applies nothing and Down fails with ErrUnknownVersion
// without reverting anything.
func TestMigratorDownFailsWithErrUnknownVersionOutsideItsSet(t *testing.T) {
	sets := []struct {
		name string
		size int // the first size migrations of the applied set
	}{
		{"the first two of three applied", 2},
		{"the empty set", 0},
	}
	for _, tc := range sets {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.EmptyDB(t)
			ctx := bounded(t)
			ms := threeMigrations()
			if _, err := store.NewMigratorFrom(db, ms).Up(ctx); err != nil {
				t.Fatalf("Up of the full set returned the error %v, want nil", err)
			}
			short := store.NewMigratorFrom(db, ms[:tc.size])
			checkRecorded(t, short, 3)

			applied, err := short.Up(ctx)
			if err != nil {
				t.Errorf("Up at a version above the set returned the error %v, want nil", err)
			}
			checkVersions(t, "Up at a version above the set", applied, nil)

			for _, steps := range []int{1, 3} {
				reverted, err := short.Down(ctx, steps)
				if !errors.Is(err, store.ErrUnknownVersion) {
					t.Errorf("Down(%d) returned the error %v, want one that is ErrUnknownVersion", steps, err)
				}
				checkVersions(t, fmt.Sprintf("Down(%d) of a version outside the set", steps), reverted, nil)
				checkRecorded(t, short, 3)
			}
			checkTables(t, db, true, tableOne, tableTwo, tableThree)
			checkApplied(t, db, ms)
		})
	}
}

// AC-01-15: for a set that is not ascending and contiguous from version 1, Up
// and Down fail with ErrInvalidMigrations, return no version and do not use
// the database: the schema holds no table afterwards, and the calls fail the
// same way on a pool that is closed.
func TestMigratorRejectsASetThatIsNotContiguousFromOne(t *testing.T) {
	sets := []struct {
		name     string
		versions []int
	}{
		{"starts at 2", []int{2}},
		{"has a gap", []int{1, 3}},
		{"descends", []int{2, 1}},
		{"repeats a version", []int{1, 1}},
		{"starts at 0", []int{0, 1}},
	}
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	closed := openPool(t, store.Options{SearchPath: currentSchema(t, db) + ",public"})
	if err := closed.Close(); err != nil {
		t.Fatalf("close the pool: %v", err)
	}

	for _, tc := range sets {
		t.Run(tc.name, func(t *testing.T) {
			ms := make([]store.Migration, len(tc.versions))
			for i, v := range tc.versions {
				ms[i] = store.Migration{
					Version: v,
					Name:    fmt.Sprintf("invalid_%d", i),
					Up:      fmt.Sprintf("CREATE TABLE mig_invalid_%d (id int);", i),
					Down:    fmt.Sprintf("DROP TABLE mig_invalid_%d;", i),
				}
			}
			pools := []struct {
				name string
				db   *sql.DB
			}{
				{"an open pool", db},
				{"a closed pool", closed},
			}
			for _, p := range pools {
				m := store.NewMigratorFrom(p.db, ms)
				applied, err := m.Up(ctx)
				if !errors.Is(err, store.ErrInvalidMigrations) {
					t.Errorf("Up on %s returned the error %v, want one that is ErrInvalidMigrations", p.name, err)
				}
				checkVersions(t, "Up over an invalid set on "+p.name, applied, nil)

				reverted, err := m.Down(ctx, 1)
				if !errors.Is(err, store.ErrInvalidMigrations) {
					t.Errorf("Down(1) on %s returned the error %v, want one that is ErrInvalidMigrations", p.name, err)
				}
				checkVersions(t, "Down(1) over an invalid set on "+p.name, reverted, nil)
			}
			if tables := tablesOf(t, db); len(tables) != 0 {
				t.Errorf("after Up and Down over an invalid set the schema holds the tables %q, want none", tables)
			}
		})
	}
}

// AC-01-15: NewMigratorFrom copies its set: changing the caller's slice
// afterwards has no effect on the migrator.
func TestMigratorCopiesItsMigrationSet(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()[:2]
	want := slices.Clone(ms)
	m := store.NewMigratorFrom(db, ms)
	for i := range ms {
		ms[i] = store.Migration{Version: 7, Name: "changed", Up: "SELECT 1/0", Down: "SELECT 1/0"}
	}

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up returned the error %v after the caller changed its slice, want nil", err)
	}
	checkVersions(t, "Up after the caller changed its slice", applied, []int{1, 2})
	checkApplied(t, db, want)
	checkTables(t, db, true, tableOne, tableTwo)

	reverted, err := m.Down(ctx, 2)
	if err != nil {
		t.Fatalf("Down(2) returned the error %v after the caller changed its slice, want nil", err)
	}
	checkVersions(t, "Down(2) after the caller changed its slice", reverted, []int{2, 1})
	checkTables(t, db, false, tableOne, tableTwo)
}

// AC-01-15: the empty set is valid: Up applies nothing, Down reverts nothing
// and the recorded version is 0.
func TestMigratorAcceptsTheEmptySet(t *testing.T) {
	sets := []struct {
		name string
		ms   []store.Migration
	}{
		{"a nil slice", nil},
		{"an empty slice", []store.Migration{}},
	}
	for _, tc := range sets {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.EmptyDB(t)
			ctx := bounded(t)
			m := store.NewMigratorFrom(db, tc.ms)

			applied, err := m.Up(ctx)
			if err != nil {
				t.Errorf("Up over the empty set returned the error %v, want nil", err)
			}
			checkVersions(t, "Up over the empty set", applied, nil)

			reverted, err := m.Down(ctx, 1)
			if err != nil {
				t.Errorf("Down(1) over the empty set returned the error %v, want nil", err)
			}
			checkVersions(t, "Down(1) over the empty set", reverted, nil)
			checkRecorded(t, m, 0)
		})
	}
}

// AC-01-16: a migrator on a schema without bookkeeping reports version 0 and
// applies everything into that schema, although a later schema of the search
// path is fully migrated; the later schema is left as it was.
func TestMigratorUsesTheBookkeepingOfTheCurrentSchemaOnly(t *testing.T) {
	dbB := storetest.DB(t)
	dbA := storetest.EmptyDB(t)
	ctx := bounded(t)
	a, b := currentSchema(t, dbA), currentSchema(t, dbB)
	ms := embedded(t)
	latest := store.LatestVersion()
	identityAndBookkeeping := append(slices.Clone(identityTables), "schema_migrations")

	const kept = "kept-1@example.test"
	if _, err := usersRepo.Create(ctx, dbB, kept, ""); err != nil {
		t.Fatalf("create a user in the migrated schema: %v", err)
	}

	pool := openPool(t, store.Options{SearchPath: a + "," + b + ",public"})
	if got := currentSchema(t, pool); got != a {
		t.Fatalf("test error: the current schema of the pool is %q, want %q", got, a)
	}
	m := store.NewMigrator(pool)

	got, err := m.Version(ctx)
	if err != nil {
		t.Fatalf("Version returned the error %v, want 0", err)
	}
	if got != 0 {
		t.Errorf("Version = %d on a schema without bookkeeping, want 0: the table of a later schema of the search path does not count", got)
	}
	for _, table := range identityAndBookkeeping {
		if tableExistsIn(t, pool, a, table) {
			t.Errorf("the table %s exists in the schema %s after Version, want nothing created", table, a)
		}
	}

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}
	checkVersions(t, "Up on a schema in front of a migrated one", applied, versionsOf(ms))
	for _, table := range identityAndBookkeeping {
		if !tableExistsIn(t, pool, a, table) {
			t.Errorf("the table %s does not exist in the schema %s after Up", table, a)
		}
	}
	checkRecorded(t, m, latest)
	checkApplied(t, dbA, ms)

	// The schema behind is as it was.
	checkRecorded(t, store.NewMigrator(dbB), latest)
	checkApplied(t, dbB, ms)
	var inB, inA int
	if err := dbB.QueryRowContext(ctx, "SELECT count(*) FROM "+quoteIdent(b)+".users WHERE contact = $1", kept).Scan(&inB); err != nil {
		t.Fatalf("count the users of the migrated schema: %v", err)
	}
	if inB != 1 {
		t.Errorf("the migrated schema holds %d users with the contact of the test, want the 1 it held before", inB)
	}
	if err := dbA.QueryRowContext(ctx, "SELECT count(*) FROM "+quoteIdent(a)+".users").Scan(&inA); err != nil {
		t.Fatalf("count the users of the schema in front: %v", err)
	}
	if inA != 0 {
		t.Errorf("the new table users of the schema in front holds %d rows, want 0", inA)
	}
}

// AC-01-17: the first key of the migration lock is the constant of the
// contract, so that every binary that migrates a schema takes the same lock,
// and the statement of the contract takes it on the current schema.
func TestMigrationLockKeyIsTheConstantOfTheContract(t *testing.T) {
	var key int32 = store.MigrationLockKey
	if key != 1296518219 {
		t.Errorf("MigrationLockKey = %d, want 1296518219", key)
	}

	// While a migrator holds the lock, no other session gets the lock that
	// the contract spells out with the literal key.
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	ms[1].Up = fmt.Sprintf("CREATE TABLE mig_two (id int); SELECT pg_advisory_xact_lock(%d, hashtext(current_schema()));", gateLockKey)
	m := store.NewMigratorFrom(db, ms)
	openGate := holdLock(t, db, gateLockKey)
	defer openGate()

	var upErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, upErr = m.Up(ctx)
	}()
	if !awaitLockWaiter(ctx, t, db, gateLockKey, done) {
		t.Fatalf("Up returned the error %v before its second migration waited for the lock of the test", upErr)
	}
	// One connection tries the lock and, should it get it, releases it again.
	probe, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("take a connection to try the migration lock: %v", err)
	}
	defer probe.Close()
	var free bool
	if err := probe.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(1296518219, hashtext(current_schema()))").Scan(&free); err != nil {
		t.Fatalf("try the migration lock with the literal key: %v", err)
	}
	if free {
		t.Errorf("another session took pg_advisory_lock(1296518219, hashtext(current_schema())) while Up was at work: Up does not hold the lock of the contract")
		if _, err := probe.ExecContext(ctx, "SELECT pg_advisory_unlock(1296518219, hashtext(current_schema()))"); err != nil {
			t.Fatalf("release the migration lock after trying it: %v", err)
		}
	}

	openGate()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("Up did not return within %v after the lock of the test was released", testBound)
	}
	if upErr != nil {
		t.Fatalf("Up returned the error %v, want nil", upErr)
	}
	checkRecorded(t, m, 3)
}

// AC-01-17: while another session holds the migration lock of a schema, Up on
// another schema completes, and Up on that schema waits until its context ends
// and returns the context's error without having touched the schema. Once the
// lock is released the same call goes through.
func TestMigratorUpWaitsForTheMigrationLockUntilItsContextEnds(t *testing.T) {
	dbA := storetest.EmptyDB(t)
	dbB := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	mA := store.NewMigratorFrom(dbA, ms)
	release := holdMigrationLock(t, dbA)
	defer release()

	applied, err := store.NewMigratorFrom(dbB, ms).Up(ctx)
	if err != nil {
		t.Fatalf("Up on another schema returned the error %v while the lock of the first was held, want nil", err)
	}
	checkVersions(t, "Up on another schema", applied, []int{1, 2, 3})

	// The one deliberate wait of this phase.
	waitCtx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	applied, err = mA.Up(waitCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Up on the locked schema returned the error %v, want one that is context.DeadlineExceeded", err)
	}
	checkVersions(t, "Up on the locked schema", applied, nil)
	if tables := tablesOf(t, dbA); len(tables) != 0 {
		t.Errorf("the locked schema holds the tables %q after Up gave up, want none: the lock comes before the bookkeeping", tables)
	}

	release()
	applied, err = mA.Up(ctx)
	if err != nil {
		t.Fatalf("Up after the lock was released returned the error %v, want nil", err)
	}
	checkVersions(t, "Up after the lock was released", applied, []int{1, 2, 3})
	checkRecorded(t, mA, 3)
}

// AC-01-17: Down holds the same lock: while another session holds the
// migration lock of the schema it waits, and when its context ends it returns
// the context's error and has reverted nothing.
func TestMigratorDownWaitsForTheMigrationLockUntilItsContextEnds(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	m := store.NewMigratorFrom(db, ms)
	if _, err := m.Up(ctx); err != nil {
		t.Fatalf("Up returned the error %v, want nil", err)
	}
	release := holdMigrationLock(t, db)
	defer release()

	downCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		reverted []int
		downErr  error
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reverted, downErr = m.Down(downCtx, 1)
	}()
	if !awaitLockWaiter(ctx, t, db, store.MigrationLockKey, done) {
		t.Fatalf("Down returned %v and the error %v while another session held the migration lock, want it to wait", reverted, downErr)
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("Down did not return within %v after its context was cancelled", testBound)
	}

	if !errors.Is(downErr, context.Canceled) {
		t.Errorf("Down returned the error %v after its context was cancelled, want one that is context.Canceled", downErr)
	}
	checkVersions(t, "Down on the locked schema", reverted, nil)
	checkRecorded(t, m, 3)
	checkTables(t, db, true, tableOne, tableTwo, tableThree)

	release()
	again, err := m.Down(ctx, 1)
	if err != nil {
		t.Fatalf("Down after the lock was released returned the error %v, want nil", err)
	}
	checkVersions(t, "Down after the lock was released", again, []int{3})
	checkRecorded(t, m, 2)
}

// AC-01-17: when the context ends while a migration runs, Up returns the
// versions it committed and the context's error, and the migration in flight
// is rolled back. No session keeps the lock: a later Up finishes the work.
func TestMigratorUpRollsBackTheMigrationInFlightWhenItsContextEnds(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := threeMigrations()
	// The second migration creates its table and then waits, inside its
	// transaction, for a lock that the test holds.
	ms[1].Up = fmt.Sprintf("CREATE TABLE mig_two (id int); SELECT pg_advisory_xact_lock(%d, hashtext(current_schema()));", gateLockKey)
	m := store.NewMigratorFrom(db, ms)
	openGate := holdLock(t, db, gateLockKey)
	defer openGate()

	upCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		applied []int
		upErr   error
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		applied, upErr = m.Up(upCtx)
	}()
	if !awaitLockWaiter(ctx, t, db, gateLockKey, done) {
		t.Fatalf("Up returned %v and the error %v before its second migration waited for the lock of the test", applied, upErr)
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("Up did not return within %v after its context was cancelled", testBound)
	}

	if !errors.Is(upErr, context.Canceled) {
		t.Errorf("Up returned the error %v after its context was cancelled, want one that is context.Canceled", upErr)
	}
	checkVersions(t, "Up whose context ended during its second migration", applied, []int{1})
	checkRecorded(t, m, 1)
	checkTables(t, db, true, tableOne)
	checkTables(t, db, false, tableTwo, tableThree)
	checkApplied(t, db, ms[:1])

	openGate()
	again, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up after the cancelled one returned the error %v, want nil: no session may keep the migration lock", err)
	}
	checkVersions(t, "Up after the cancelled one", again, []int{2, 3})
	checkRecorded(t, m, 3)
	checkTables(t, db, true, tableOne, tableTwo, tableThree)
}

// AC-01-17: after Up or Down has returned, with or without an error, no
// session holds the migration lock on its behalf: a session of a second pool
// takes it at once. The connection of the call is back in the pool.
func TestMigratorReleasesTheMigrationLockWhenItReturns(t *testing.T) {
	failingLast := threeMigrations()
	failingLast[2].Up = "SELECT 1/0"
	failingDown := threeMigrations()
	failingDown[2].Down = "SELECT 1/0"

	up := func(ms []store.Migration) func(context.Context, *sql.DB) error {
		return func(ctx context.Context, db *sql.DB) error {
			_, err := store.NewMigratorFrom(db, ms).Up(ctx)
			return err
		}
	}
	down := func(ms []store.Migration, steps int) func(context.Context, *sql.DB) error {
		return func(ctx context.Context, db *sql.DB) error {
			_, err := store.NewMigratorFrom(db, ms).Down(ctx, steps)
			return err
		}
	}
	tests := []struct {
		name    string
		prepare func(context.Context, *sql.DB) error // nil: the schema stays empty
		call    func(context.Context, *sql.DB) error
		wantErr bool
	}{
		{"Up that applies everything", nil, up(threeMigrations()), false},
		{"Up whose last migration fails", nil, up(failingLast), true},
		{"Up that applies nothing", up(threeMigrations()), up(threeMigrations()), false},
		{"Down that reverts everything", up(threeMigrations()), down(threeMigrations(), 10), false},
		{"Down that reverts nothing", nil, down(threeMigrations(), 1), false},
		{"Down whose SQL fails", up(failingDown), down(failingDown, 1), true},
		{"Down of a version outside the set", up(threeMigrations()), down(threeMigrations()[:2], 1), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.EmptyDB(t)
			ctx := bounded(t)
			// A session can take its own advisory lock again, so the lock is
			// tried from a pool that the migrator never used.
			second := openPool(t, store.Options{SearchPath: currentSchema(t, db) + ",public"})
			if tc.prepare != nil {
				if err := tc.prepare(ctx, db); err != nil {
					t.Fatalf("prepare the schema: %v", err)
				}
			}
			before := db.Stats().InUse

			err := tc.call(ctx, db)
			if (err != nil) != tc.wantErr {
				t.Fatalf("the call returned the error %v, want an error: %v", err, tc.wantErr)
			}
			if !lockIsFree(t, second) {
				t.Errorf("another session cannot take the migration lock after the call returned: a session of the migrator still holds it")
			}
			checkInUse(t, db, before)
		})
	}
}

// AC-01-17: Up and Down do all their work on one connection: they complete on
// a pool limited to one connection, also when several calls run at once, and
// the connection is back in the pool afterwards.
func TestMigratorWorksOnAPoolOfOneConnection(t *testing.T) {
	observer := storetest.EmptyDB(t)
	ctx := bounded(t)
	db := openPool(t, store.Options{MaxOpenConns: 1, SearchPath: currentSchema(t, observer) + ",public"})
	ms := threeMigrations()
	m := store.NewMigratorFrom(db, ms)

	applied, err := m.Up(ctx)
	if err != nil {
		t.Fatalf("Up on a pool of one connection returned the error %v, want nil", err)
	}
	checkVersions(t, "Up on a pool of one connection", applied, []int{1, 2, 3})
	checkInUse(t, db, 0)
	checkRecorded(t, m, 3)

	reverted, err := m.Down(ctx, 10)
	if err != nil {
		t.Fatalf("Down(10) on a pool of one connection returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(10) on a pool of one connection", reverted, []int{3, 2, 1})
	checkInUse(t, db, 0)
	checkTables(t, observer, false, tableOne, tableTwo, tableThree)

	results := concurrentUps(ctx, 3, func(int) *store.Migrator { return m })
	checkConcurrentUps(t, results, []int{1, 2, 3})
	checkInUse(t, db, 0)
	checkApplied(t, observer, ms)
}
