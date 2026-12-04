package store_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"uuid"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The tables, the indexes and the routine of migration 0002_ops.
var (
	opsTables  = []string{"audit_log", "idempotency_keys", "jobs", "outbox"}
	opsIndexes = []string{"jobs_claim", "jobs_dedupe", "outbox_unpublished"}
)

const opsTrigger = "audit_log_append_only"

// opsNames returns the text values of the one column a statement selects,
// sorted.
func opsNames(t *testing.T, q store.DBTX, statement string, args ...any) []string {
	t.Helper()
	rows, err := q.QueryContext(t.Context(), statement, args...)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("%s: scan: %v", statement, err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	slices.Sort(names)
	return names
}

// opsFreeIndexes returns the indexes of the current schema that back no
// constraint.
func opsFreeIndexes(t *testing.T, q store.DBTX) []string {
	t.Helper()
	return opsNames(t, q, `SELECT c.relname::text
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conindid = i.indexrelid)`)
}

// opsFunctions returns how many functions named audit_log_append_only the
// current schema holds.
func opsFunctions(t *testing.T, q store.DBTX) int {
	t.Helper()
	return countRows(t, q, `SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = current_schema() AND p.proname = 'audit_log_append_only'`)
}

// execErr executes a statement that is expected to fail and returns its error.
func execErr(db *sql.DB, ctx context.Context, statement string) error {
	_, err := db.ExecContext(ctx, statement)
	return err
}

// opsTriggers returns the names of the triggers of the current schema.
func opsTriggers(t *testing.T, q store.DBTX) []string {
	t.Helper()
	return opsNames(t, q, "SELECT DISTINCT trigger_name::text FROM information_schema.triggers WHERE trigger_schema = current_schema()")
}

// AC-02-12: migration 2 is named ops. Applied to a schema at version 1 it
// creates exactly the tables jobs, outbox, idempotency_keys and audit_log with
// the columns of the contract, the three indexes, the function and the
// trigger; its down removes all of them and keeps the tables of migration 1;
// Up restores them.
func TestMigrationOpsCreatesAndDropsTheTablesOfTheContract(t *testing.T) {
	db := storetest.EmptyDB(t)
	ctx := bounded(t)
	ms := embedded(t)
	if len(ms) < 2 {
		t.Fatalf("store.Migrations returned %d migrations, want at least 2: 0002_ops is missing", len(ms))
	}
	if ms[0].Version != 1 || ms[0].Name != "identity" {
		t.Errorf("migration 1 is (%d, %q), want it unchanged: (1, identity)", ms[0].Version, ms[0].Name)
	}
	if ms[1].Version != 2 || ms[1].Name != "ops" {
		t.Fatalf("the second migration is (%d, %q), want (2, ops)", ms[1].Version, ms[1].Name)
	}
	if ms[1].Up == "" || ms[1].Down == "" {
		t.Fatalf("migration 2 has an empty up or down")
	}
	if store.LatestVersion() < 2 {
		t.Errorf("store.LatestVersion() = %d, want at least 2", store.LatestVersion())
	}

	// A schema at version 1.
	first := store.NewMigratorFrom(db, ms[:1])
	applied, err := first.Up(ctx)
	if err != nil {
		t.Fatalf("Up of migration 1 returned the error %v, want nil", err)
	}
	checkVersions(t, "Up of migration 1", applied, []int{1})
	checkTables(t, db, false, opsTables...)
	identityOnly := tablesOf(t, db)

	m := store.NewMigratorFrom(db, ms[:2])
	applied, err = m.Up(ctx)
	if err != nil {
		t.Fatalf("Up of migration 2 returned the error %v, want nil", err)
	}
	checkVersions(t, "Up of migration 2", applied, []int{2})
	checkRecorded(t, m, 2)

	wantTables := []string{"audit_log", "idempotency_keys", "jobs", "outbox", "project_members", "projects", "schema_migrations", "users"}
	if got := tablesOf(t, db); !slices.Equal(got, wantTables) {
		t.Errorf("after migration 2 the schema holds the tables %q, want exactly %q", got, wantTables)
	}

	const timestamptz = "timestamp with time zone"
	wantColumns := map[string][]column{
		"jobs": {
			{"id", "uuid", "NO"},
			{"kind", "text", "NO"},
			{"queue", "text", "NO"},
			{"payload", "jsonb", "NO"},
			{"dedupe_key", "text", "YES"},
			{"state", "text", "NO"},
			{"priority", "integer", "NO"},
			{"run_at", timestamptz, "NO"},
			{"attempts", "integer", "NO"},
			{"max_attempts", "integer", "NO"},
			{"locked_by", "text", "YES"},
			{"locked_at", timestamptz, "YES"},
			{"last_error", "text", "YES"},
			{"created_at", timestamptz, "NO"},
			{"finished_at", timestamptz, "YES"},
		},
		"outbox": {
			{"id", "bigint", "NO"},
			{"topic", "text", "NO"},
			{"payload", "jsonb", "NO"},
			{"created_at", timestamptz, "NO"},
			{"published_at", timestamptz, "YES"},
		},
		"idempotency_keys": {
			{"key", "text", "NO"},
			{"scope", "text", "NO"},
			{"response", "jsonb", "YES"},
			{"created_at", timestamptz, "NO"},
			{"expires_at", timestamptz, "NO"},
		},
		"audit_log": {
			{"id", "bigint", "NO"},
			{"actor", "text", "NO"},
			{"action", "text", "NO"},
			{"target", "text", "NO"},
			{"detail", "jsonb", "NO"},
			{"at", timestamptz, "NO"},
		},
	}
	for _, table := range opsTables {
		if got, want := columnsOf(t, db, table), wantColumns[table]; !slices.Equal(got, want) {
			t.Errorf("the table %s has the columns (name, type, nullable)\n %v\nwant\n %v", table, got, want)
		}
	}

	listed := opsNames(t, db, "SELECT indexname::text FROM pg_catalog.pg_indexes WHERE schemaname = current_schema()")
	for _, index := range opsIndexes {
		if !slices.Contains(listed, index) {
			t.Errorf("pg_indexes lists %q for the schema, want %s among them", listed, index)
		}
	}
	if got, want := opsFreeIndexes(t, db), []string{"jobs_claim", "jobs_dedupe", "outbox_unpublished", "project_members_user_id"}; !slices.Equal(got, want) {
		t.Errorf("the indexes that back no constraint are %q, want exactly %q", got, want)
	}
	if got, want := opsTriggers(t, db), []string{opsTrigger}; !slices.Equal(got, want) {
		t.Errorf("information_schema.triggers lists %q for the schema, want exactly %q", got, want)
	}
	if n := opsFunctions(t, db); n != 1 {
		t.Errorf("the schema holds %d functions named audit_log_append_only, want 1", n)
	}

	// The column defaults and the constraints, asked of the database itself.
	var (
		queueName, state                string
		priority, attempts, maxAttempts int
		due, created, unlocked          bool
	)
	id := uuid.NewV7()
	err = db.QueryRowContext(ctx, `INSERT INTO jobs (id, kind, payload) VALUES ($1, 'k', '{}')
RETURNING queue, state, priority, attempts, max_attempts, run_at <= now(), created_at <= now(),
          dedupe_key IS NULL AND locked_by IS NULL AND locked_at IS NULL AND last_error IS NULL AND finished_at IS NULL`, id).
		Scan(&queueName, &state, &priority, &attempts, &maxAttempts, &due, &created, &unlocked)
	if err != nil {
		t.Fatalf("insert a job with the column defaults: %v", err)
	}
	if queueName != "default" || state != "queued" || priority != 0 || attempts != 0 || maxAttempts != 5 || !due || !created || !unlocked {
		t.Errorf("the defaults of jobs are queue %q, state %q, priority %d, attempts %d, max_attempts %d, run_at set %v, created_at set %v, the rest NULL %v; want default, queued, 0, 0, 5 and now()",
			queueName, state, priority, attempts, maxAttempts, due, created, unlocked)
	}

	_, err = db.ExecContext(ctx, "INSERT INTO jobs (id, kind, payload, state) VALUES ($1, 'k', '{}', 'bogus')", uuid.NewV7())
	if got := sqlState(err); got != "23514" {
		t.Errorf("a job in the state bogus failed with SQLSTATE %q (%v), want 23514: the check of jobs.state", got, err)
	}
	for _, state := range []string{"queued", "running", "done", "dead"} {
		if _, err := db.ExecContext(ctx, "INSERT INTO jobs (id, kind, payload, state) VALUES ($1, 'k', '{}', $2)", uuid.NewV7(), state); err != nil {
			t.Errorf("a job in the state %s is rejected: %v", state, err)
		}
	}

	// jobs_dedupe is unique on (kind, dedupe_key) where a key is set.
	if _, err := db.ExecContext(ctx, "INSERT INTO jobs (id, kind, payload, dedupe_key) VALUES ($1, 'k', '{}', 'd1')", uuid.NewV7()); err != nil {
		t.Fatalf("insert a job with a dedupe key: %v", err)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO jobs (id, kind, payload, dedupe_key) VALUES ($1, 'k', '{}', 'd1')", uuid.NewV7())
	if !store.IsUniqueViolation(err) {
		t.Errorf("a second job with the same kind and dedupe key returned %v, want a unique violation of jobs_dedupe", err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO jobs (id, kind, payload, dedupe_key) VALUES ($1, 'other', '{}', 'd1')", uuid.NewV7()); err != nil {
		t.Errorf("the same dedupe key under another kind is rejected: %v", err)
	}

	// The identity columns, the defaults of the other tables and the primary
	// key of idempotency_keys.
	var outboxID int64
	var unpublished bool
	if err := db.QueryRowContext(ctx, "INSERT INTO outbox (topic, payload) VALUES ('t', '{}') RETURNING id, published_at IS NULL AND created_at <= now()").Scan(&outboxID, &unpublished); err != nil {
		t.Fatalf("insert an outbox row with the column defaults: %v", err)
	}
	if outboxID < 1 || !unpublished {
		t.Errorf("an outbox row has the id %d and published_at NULL %v, want a generated id and NULL", outboxID, unpublished)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO outbox (id, topic, payload) VALUES (7, 't', '{}')"); err == nil {
		t.Errorf("an outbox row with a given id is accepted, want the id GENERATED ALWAYS")
	}
	var detail string
	var auditID int64
	if err := db.QueryRowContext(ctx, "INSERT INTO audit_log (actor, action, target) VALUES ('a', 'b', 'c') RETURNING id, detail::text").Scan(&auditID, &detail); err != nil {
		t.Fatalf("insert an audit row with the column defaults: %v", err)
	}
	if auditID < 1 || detail != "{}" {
		t.Errorf("an audit row has the id %d and the detail %s, want a generated id and {}", auditID, detail)
	}
	if got := sqlState(execErr(db, ctx, "UPDATE audit_log SET actor = 'x'")); got != "23001" {
		t.Errorf("an UPDATE of audit_log failed with SQLSTATE %q, want 23001", got)
	}
	const insertKey = "INSERT INTO idempotency_keys (key, scope, expires_at) VALUES ($1, $2, now())"
	if _, err := db.ExecContext(ctx, insertKey, "k", "s"); err != nil {
		t.Fatalf("insert an idempotency key: %v", err)
	}
	if _, err := db.ExecContext(ctx, insertKey, "k", "s"); !store.IsUniqueViolation(err) {
		t.Errorf("a second row with the same key and scope returned %v, want a unique violation of the primary key", err)
	}
	if _, err := db.ExecContext(ctx, insertKey, "k", "s2"); err != nil {
		t.Errorf("the same key in another scope is rejected: %v", err)
	}

	reverted, err := m.Down(ctx, 1)
	if err != nil {
		t.Fatalf("Down of migration 2 returned the error %v, want nil", err)
	}
	checkVersions(t, "Down(1)", reverted, []int{2})
	checkRecorded(t, m, 1)
	checkTables(t, db, false, opsTables...)
	checkTables(t, db, true, identityTables...)
	if got := tablesOf(t, db); !slices.Equal(got, identityOnly) {
		t.Errorf("after the down of migration 2 the schema holds the tables %q, want those of migration 1, %q", got, identityOnly)
	}
	if n := opsFunctions(t, db); n != 0 {
		t.Errorf("the schema holds %d functions named audit_log_append_only after the down, want 0", n)
	}
	if got := opsTriggers(t, db); len(got) != 0 {
		t.Errorf("the schema holds the triggers %q after the down, want none", got)
	}
	if got, want := opsFreeIndexes(t, db), []string{"project_members_user_id"}; !slices.Equal(got, want) {
		t.Errorf("after the down the indexes that back no constraint are %q, want exactly %q", got, want)
	}

	applied, err = m.Up(ctx)
	if err != nil {
		t.Fatalf("a second Up of migration 2 returned the error %v, want nil", err)
	}
	checkVersions(t, "the second Up", applied, []int{2})
	checkTables(t, db, true, opsTables...)
	checkTables(t, db, true, identityTables...)
	if n := opsFunctions(t, db); n != 1 {
		t.Errorf("the schema holds %d functions named audit_log_append_only after the second Up, want 1", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM jobs"); n != 0 {
		t.Errorf("jobs holds %d rows after it was dropped and created again, want 0", n)
	}
}

// AC-02-12: the objects of migration 2 live in the schema it is applied to:
// two schemas of one database each get their own tables and their own
// function, and the down of one leaves the other alone.
func TestMigrationOpsStaysInsideItsSchema(t *testing.T) {
	ctx := bounded(t)
	ms := embedded(t)
	if len(ms) < 2 {
		t.Fatalf("store.Migrations returned %d migrations, want at least 2: 0002_ops is missing", len(ms))
	}
	one, two := storetest.EmptyDB(t), storetest.EmptyDB(t)
	for _, db := range []*sql.DB{one, two} {
		if _, err := store.NewMigratorFrom(db, ms[:2]).Up(ctx); err != nil {
			t.Fatalf("Up of the migrations 1 and 2: %v", err)
		}
		if n := opsFunctions(t, db); n != 1 {
			t.Errorf("the schema %s holds %d functions named audit_log_append_only, want 1", currentSchema(t, db), n)
		}
	}
	if _, err := store.NewMigratorFrom(one, ms[:2]).Down(ctx, 1); err != nil {
		t.Fatalf("Down of migration 2 in the first schema: %v", err)
	}
	checkTables(t, one, false, opsTables...)
	checkTables(t, two, true, opsTables...)
	if n := opsFunctions(t, two); n != 1 {
		t.Errorf("the second schema holds %d functions named audit_log_append_only after the down of the first, want 1", n)
	}
	if got := sqlState(execErr(two, ctx, "DELETE FROM audit_log")); got != "23001" {
		t.Errorf("a DELETE of audit_log in the second schema failed with SQLSTATE %q, want 23001: its trigger is still there", got)
	}
}
