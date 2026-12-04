package store_test

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// auditRepo is the repository under test. It has no state.
var auditRepo = store.Audit{}

// auditRestrict is the SQLSTATE of a change to audit_log: restrict_violation.
const auditRestrict = "23001"

// auditRow is a row of audit_log as the tests read it.
type auditRow struct {
	ID     int64
	Actor  string
	Action string
	Target string
	Detail string
	Recent bool // at is the database's now(), within a minute
}

// auditRows returns the rows of audit_log in ascending order of id.
func auditRows(t *testing.T, q store.DBTX) []auditRow {
	t.Helper()
	rows, err := q.QueryContext(t.Context(),
		`SELECT id, actor, action, target, detail::text,
       at IS NOT NULL AND at BETWEEN now() - interval '1 minute' AND now() + interval '1 minute'
FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatalf("read audit_log: %v", err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.ID, &r.Actor, &r.Action, &r.Target, &r.Detail, &r.Recent); err != nil {
			t.Fatalf("scan a row of audit_log: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read audit_log: %v", err)
	}
	return out
}

// auditAppend calls Append and fails the test when it fails.
func auditAppend(t *testing.T, q store.DBTX, actor, action, target string, detail any) {
	t.Helper()
	if err := auditRepo.Append(t.Context(), q, actor, action, target, detail); err != nil {
		t.Fatalf("Append(%q, %q, %q) returned the error %v, want nil", actor, action, target, err)
	}
}

// auditChanges are the statements that the database must reject.
var auditChanges = []struct {
	name      string
	statement string
}{
	{"an UPDATE of every row", "UPDATE audit_log SET actor = 'x'"},
	{"a DELETE of every row", "DELETE FROM audit_log"},
	{"an UPDATE that matches no row", "UPDATE audit_log SET actor = 'x' WHERE false"},
	{"a DELETE that matches no row", "DELETE FROM audit_log WHERE false"},
	{"a TRUNCATE", "TRUNCATE audit_log"},
}

// auditCheckRejected asserts that every change to audit_log fails with a
// *pgconn.PgError whose code is 23001, on the pool and inside a transaction.
func auditCheckRejected(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, change := range auditChanges {
		_, err := db.ExecContext(t.Context(), change.statement)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Errorf("%s returned %v, want an error in which errors.As finds a *pgconn.PgError", change.name, err)
			continue
		}
		if pgErr.Code != auditRestrict {
			t.Errorf("%s failed with SQLSTATE %s (%s), want %s", change.name, pgErr.Code, pgErr.Message, auditRestrict)
		}

		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatalf("begin a transaction: %v", err)
		}
		_, err = tx.ExecContext(t.Context(), change.statement)
		if got := sqlState(err); got != auditRestrict {
			t.Errorf("%s in a transaction failed with SQLSTATE %q (%v), want %s", change.name, got, err, auditRestrict)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatalf("roll back: %v", err)
		}
	}
}

// AC-02-11: Append adds one row with the actor, the action, the target, the
// encoded detail and the database's now(); a second Append gets a greater id;
// an UPDATE and a DELETE of audit_log are rejected by the database with
// SQLSTATE 23001 and leave the rows unchanged.
func TestAuditAppendAddsARowThatCannotBeChanged(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)

	err := auditRepo.Append(ctx, db, "user:u1", "facts.lock", "project:p1", map[string]any{"keys": []string{"bride"}})
	if err != nil {
		t.Fatalf("Append returned the error %v, want nil", err)
	}
	rows := auditRows(t, db)
	if len(rows) != 1 {
		t.Fatalf("audit_log holds %d rows after one Append, want 1", len(rows))
	}
	first := rows[0]
	if first.Actor != "user:u1" || first.Action != "facts.lock" || first.Target != "project:p1" {
		t.Errorf("the row is (%q, %q, %q), want (user:u1, facts.lock, project:p1)", first.Actor, first.Action, first.Target)
	}
	idemSameJSON(t, "the stored detail", []byte(first.Detail), `{"keys":["bride"]}`)
	if !first.Recent {
		t.Errorf("the column at of the row is not the database's now()")
	}

	for _, statement := range []string{"UPDATE audit_log SET actor = 'x'", "DELETE FROM audit_log"} {
		_, err := db.ExecContext(ctx, statement)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) {
			t.Fatalf("%s returned %v, want an error in which errors.As finds a *pgconn.PgError", statement, err)
		}
		if pgErr.Code != "23001" {
			t.Errorf("%s failed with SQLSTATE %s, want 23001", statement, pgErr.Code)
		}
	}
	if after := auditRows(t, db); !slices.Equal(after, rows) {
		t.Errorf("the rejected statements changed audit_log:\n before %+v\n after  %+v", rows, after)
	}

	auditAppend(t, db, "user:u2", "proof.approve", "card:c1", map[string]any{"version": 3})
	rows = auditRows(t, db)
	if len(rows) != 2 {
		t.Fatalf("audit_log holds %d rows after two Appends, want 2", len(rows))
	}
	if rows[0] != first {
		t.Errorf("the second Append changed the first row: %+v, was %+v", rows[0], first)
	}
	if rows[1].ID <= rows[0].ID {
		t.Errorf("the second row has the id %d and the first %d, want a greater id", rows[1].ID, rows[0].ID)
	}
	if rows[1].Actor != "user:u2" || rows[1].Action != "proof.approve" || rows[1].Target != "card:c1" {
		t.Errorf("the second row is (%q, %q, %q), want (user:u2, proof.approve, card:c1)", rows[1].Actor, rows[1].Action, rows[1].Target)
	}
}

// AC-02-20: Append stores {} for a nil detail and the encoded detail
// otherwise; an empty target is accepted.
func TestAuditAppendEncodesItsDetail(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	type lockDetail struct {
		Keys    []string `json:"keys"`
		Version int      `json:"version"`
	}
	tests := []struct {
		name   string
		target string
		detail any
		want   string
	}{
		{"a nil detail", "project:p1", nil, `{}`},
		{"a struct with json tags", "project:p1", lockDetail{Keys: []string{"bride", "groom"}, Version: 2}, `{"keys":["bride","groom"],"version":2}`},
		{"the example of the contract", "project:0192f3a2", map[string]any{"keys": []string{"bride", "groom"}}, `{"keys":["bride","groom"]}`},
		{"an empty map", "project:p1", map[string]any{}, `{}`},
		{"a list", "project:p1", []string{"venue"}, `["venue"]`},
		{"an empty target", "", map[string]any{"n": 1}, `{"n":1}`},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			auditAppend(t, db, "user:u1", "facts.lock", tc.target, tc.detail)
			rows := auditRows(t, db)
			if len(rows) != i+1 {
				t.Fatalf("audit_log holds %d rows, want %d", len(rows), i+1)
			}
			row := rows[i]
			if row.Actor != "user:u1" || row.Action != "facts.lock" || row.Target != tc.target {
				t.Errorf("the row is (%q, %q, %q), want (user:u1, facts.lock, %q)", row.Actor, row.Action, row.Target, tc.target)
			}
			idemSameJSON(t, "the stored detail", []byte(row.Detail), tc.want)
			if tc.detail == nil && row.Detail != "{}" {
				t.Errorf("detail::text of a nil detail is %q, want {}", row.Detail)
			}
		})
	}
}

// AC-02-20: Append rejects an empty actor or action with ErrInvalidArgument
// and a detail that cannot be encoded with ErrInvalidJSON, and inserts nothing.
func TestAuditAppendRejectsInvalidArguments(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	auditAppend(t, db, "user:u1", "facts.lock", "project:p1", nil)

	tests := []struct {
		name          string
		actor, action string
		detail        any
		want          error
	}{
		{"an empty actor", "", "facts.lock", nil, store.ErrInvalidArgument},
		{"an empty action", "user:u1", "", nil, store.ErrInvalidArgument},
		{"both empty", "", "", map[string]any{"n": 1}, store.ErrInvalidArgument},
		{"a detail that cannot be encoded", "user:u1", "facts.lock", make(chan int), store.ErrInvalidJSON},
		{"a detail that holds a function", "user:u1", "facts.lock", map[string]any{"f": func() {}}, store.ErrInvalidJSON},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := auditRepo.Append(ctx, db, tc.actor, tc.action, "project:p1", tc.detail)
			if !errors.Is(err, tc.want) {
				t.Errorf("Append returned the error %v, want one that is %q", err, tc.want)
			}
			if n := countRows(t, db, "SELECT count(*) FROM audit_log"); n != 1 {
				t.Errorf("audit_log holds %d rows after the rejected Append, want the 1 of before", n)
			}
		})
	}
}

// AC-02-20: Append executes on the DBTX it is given: on a transaction that is
// rolled back it leaves no row, and on one that commits its row.
func TestAuditAppendIsUndoneByARollback(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	auditAppend(t, tx, "user:u1", "facts.lock", "project:p1", nil)
	if n := countRows(t, tx, "SELECT count(*) FROM audit_log"); n != 1 {
		t.Errorf("the transaction sees %d rows of its own, want 1", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM audit_log"); n != 0 {
		t.Errorf("the pool sees %d rows before the commit, want 0", n)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if n := countRows(t, db, "SELECT count(*) FROM audit_log"); n != 0 {
		t.Errorf("audit_log holds %d rows after the rollback, want 0", n)
	}

	err = store.InTx(ctx, db, func(tx *sql.Tx) error {
		return auditRepo.Append(ctx, tx, "user:u1", "facts.lock", "project:p1", nil)
	})
	if err != nil {
		t.Fatalf("Append in a committed transaction: %v", err)
	}
	if n := countRows(t, db, "SELECT count(*) FROM audit_log"); n != 1 {
		t.Errorf("audit_log holds %d rows after the commit, want 1", n)
	}
}

// AC-02-20: the database rejects every UPDATE, DELETE and TRUNCATE of
// audit_log with SQLSTATE 23001, whether or not it matches a row: on an empty
// table and after an Append, whose row stays as it was.
func TestAuditLogRejectsEveryChange(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)

	auditCheckRejected(t, db)
	if n := countRows(t, db, "SELECT count(*) FROM audit_log"); n != 0 {
		t.Errorf("audit_log holds %d rows, want 0", n)
	}

	auditAppend(t, db, "user:u1", "facts.lock", "project:p1", map[string]any{"keys": []string{"venue"}})
	before := auditRows(t, db)
	auditCheckRejected(t, db)
	if after := auditRows(t, db); !slices.Equal(after, before) || len(after) != 1 {
		t.Errorf("the rejected statements changed audit_log:\n before %+v\n after  %+v", before, after)
	}

	// The table still accepts rows.
	auditAppend(t, db, "user:u1", "facts.lock", "project:p2", nil)
	if n := countRows(t, db, "SELECT count(*) FROM audit_log"); n != 2 {
		t.Errorf("audit_log holds %d rows after a further Append, want 2", n)
	}
}
