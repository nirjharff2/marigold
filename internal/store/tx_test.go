package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// userExists reports whether a connection of the pool finds a user with the
// contact: whether the row is committed.
func userExists(t *testing.T, db *sql.DB, contact string) bool {
	t.Helper()
	_, err := usersRepo.ByContact(t.Context(), db, contact)
	if err == nil {
		return true
	}
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Users.ByContact(%q) on the pool: %v", contact, err)
	}
	return false
}

// sqlState returns the SQLSTATE of the PostgreSQL error in err, or "".
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// checkInUse asserts that the pool has as many connections in use as before
// the call under test.
func checkInUse(t *testing.T, db *sql.DB, before int) {
	t.Helper()
	if got := db.Stats().InUse; got != before {
		t.Errorf("db.Stats().InUse = %d after the call, want %d as before it: the connection is not back in the pool", got, before)
	}
}

// AC-01-5: InTx commits when fn returns nil. It returns nil, and what fn wrote
// is visible to every other connection afterwards and to none before. The
// transaction has the default isolation level and is read-write.
func TestInTxCommitsWhenFnReturnsNil(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "tx-commit@example.test"
	before := db.Stats().InUse

	calls := 0
	var (
		created                               store.User
		outside                               error
		isolation, defaultIsolation, readOnly string
	)
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		calls++
		if tx == nil {
			return errors.New("fn received a nil transaction")
		}
		err := tx.QueryRowContext(ctx,
			"SELECT current_setting('transaction_isolation'), current_setting('default_transaction_isolation'), current_setting('transaction_read_only')").
			Scan(&isolation, &defaultIsolation, &readOnly)
		if err != nil {
			return err
		}
		u, err := usersRepo.Create(ctx, tx, contact, "")
		if err != nil {
			return err
		}
		created = u
		// Another connection does not see the row of an open transaction.
		_, outside = usersRepo.ByContact(ctx, db, contact)
		return nil
	})
	if err != nil {
		t.Fatalf("InTx returned %v, want nil", err)
	}
	if calls != 1 {
		t.Errorf("fn ran %d times, want once", calls)
	}
	if isolation != defaultIsolation {
		t.Errorf("the transaction of InTx has the isolation level %q, want the default of the session, %q", isolation, defaultIsolation)
	}
	if readOnly != "off" {
		t.Errorf("the transaction of InTx has transaction_read_only = %q, want off", readOnly)
	}
	if !errors.Is(outside, store.ErrNotFound) {
		t.Errorf("a second connection looked for the user while fn ran and got %v, want ErrNotFound: fn must run in a transaction", outside)
	}
	got, err := usersRepo.ByContact(ctx, db, contact)
	if err != nil {
		t.Fatalf("Users.ByContact on the pool after the commit: %v", err)
	}
	if got.ID != created.ID {
		t.Errorf("the committed user has the id %v, want %v, the one fn created", got.ID, created.ID)
	}
	checkInUse(t, db, before)
}

// AC-01-5: InTx rolls back when fn returns an error. It returns an error that
// is fn's, calls fn once, and nothing fn wrote is visible afterwards.
func TestInTxRollsBackWhenFnReturnsAnError(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "tx-rollback@example.test"
	before := db.Stats().InUse

	calls := 0
	var createErr error
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		calls++
		_, createErr = usersRepo.Create(ctx, tx, contact, "")
		return errBoom
	})
	if createErr != nil {
		t.Fatalf("Users.Create inside fn: %v", createErr)
	}
	if !errors.Is(err, errBoom) {
		t.Errorf("InTx returned %v, want an error that is the one fn returned", err)
	}
	if calls != 1 {
		t.Errorf("fn ran %d times, want once: its error is not retryable", calls)
	}
	if userExists(t, db, contact) {
		t.Errorf("the user fn created exists although fn returned an error")
	}
	checkInUse(t, db, before)
}

// AC-01-5: when fn panics, InTx rolls back and the panic continues with the
// value fn panicked with. fn is not called again and the connection is back in
// the pool when control has left InTx.
func TestInTxRollsBackAndRepanicsWhenFnPanics(t *testing.T) {
	type marker struct{ n int }
	tests := []struct {
		name  string
		value any
	}{
		{"a pointer", &marker{n: 7}},
		{"a string", "store_test: panic value"},
		{"an error", errBoom},
		{"a number", 42},
	}
	db := storetest.DB(t)
	ctx := t.Context()
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			contact := fmt.Sprintf("tx-panic-%d@example.test", i)
			before := db.Stats().InUse

			calls := 0
			var createErr error
			recovered := func() (v any) {
				defer func() { v = recover() }()
				err := store.InTx(ctx, db, func(tx *sql.Tx) error {
					calls++
					_, createErr = usersRepo.Create(ctx, tx, contact, "")
					panic(tc.value)
				})
				t.Errorf("InTx returned %v after fn panicked, want the panic to continue", err)
				return nil
			}()
			if createErr != nil {
				t.Fatalf("Users.Create inside fn: %v", createErr)
			}
			if recovered != tc.value {
				t.Errorf("recover() after InTx = %#v, want the value fn panicked with, %#v", recovered, tc.value)
			}
			if calls != 1 {
				t.Errorf("fn ran %d times, want once: a panic is not retried", calls)
			}
			if userExists(t, db, contact) {
				t.Errorf("the user fn created exists although fn panicked")
			}
			checkInUse(t, db, before)
		})
	}
}

// retryableFailures lists the ways a call of fn fails retryably.
var retryableFailures = []struct {
	name string
	fail func(ctx context.Context, tx *sql.Tx) error
}{
	{"40001 raised by the server", func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, raise("40001"))
		return err
	}},
	{"40P01 raised by the server", func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, raise("40P01"))
		return err
	}},
	{"a constructed 40001 without touching the transaction", func(context.Context, *sql.Tx) error {
		return fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "40001"})
	}},
	{"a constructed 40P01 without touching the transaction", func(context.Context, *sql.Tx) error {
		return fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "40P01"})
	}},
}

// AC-01-5: after a retryable failure of fn, InTx rolls back and runs fn again
// in a new transaction. Three failures and a success are four calls of fn and
// a nil error, and what the fourth call wrote is committed.
func TestInTxRetriesARetryableFailureOfFn(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	for i, tc := range retryableFailures {
		t.Run(tc.name, func(t *testing.T) {
			contact := fmt.Sprintf("tx-retry-%d@example.test", i)
			before := db.Stats().InUse

			calls := 0
			var txs []*sql.Tx
			var fixture error
			err := store.InTx(ctx, db, func(tx *sql.Tx) error {
				calls++
				txs = append(txs, tx)
				if calls <= 3 {
					err := tc.fail(ctx, tx)
					if code := sqlState(err); code != "40001" && code != "40P01" {
						fixture = fmt.Errorf("attempt %d failed with %v, want a retryable SQLSTATE", calls, err)
						return errBoom
					}
					return err
				}
				_, err := usersRepo.Create(ctx, tx, contact, "")
				return err
			})
			if fixture != nil {
				t.Fatalf("test error: %v", fixture)
			}
			if err != nil {
				t.Errorf("InTx returned %v, want nil: the fourth attempt succeeded", err)
			}
			if calls != 4 {
				t.Errorf("fn ran %d times, want 4: three retryable failures and the success", calls)
			}
			for a := range txs {
				for b := a + 1; b < len(txs); b++ {
					if txs[a] == txs[b] {
						t.Errorf("attempts %d and %d received the same *sql.Tx, want a new transaction for every attempt", a+1, b+1)
					}
				}
			}
			if !userExists(t, db, contact) {
				t.Errorf("the user of the fourth attempt does not exist: it was not committed")
			}
			checkInUse(t, db, before)
		})
	}
}

// AC-01-5: InTx retries a retryable failure at most three times. When the
// fourth attempt fails retryably too, fn has run exactly four times and InTx
// returns that fourth failure, for which IsRetryable is true.
func TestInTxReturnsTheFourthRetryableFailure(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	for i, tc := range retryableFailures {
		t.Run(tc.name, func(t *testing.T) {
			contact := fmt.Sprintf("tx-exhaust-%d@example.test", i)
			before := db.Stats().InUse

			calls := 0
			var last, createErr error
			err := store.InTx(ctx, db, func(tx *sql.Tx) error {
				calls++
				if _, err := usersRepo.Create(ctx, tx, contact, ""); err != nil {
					createErr = err
				}
				last = tc.fail(ctx, tx)
				return last
			})
			if createErr != nil {
				t.Fatalf("Users.Create inside fn: %v", createErr)
			}
			if code := sqlState(last); code != "40001" && code != "40P01" {
				t.Fatalf("test error: the last attempt failed with %v, want a retryable SQLSTATE", last)
			}
			if calls != 4 {
				t.Errorf("fn ran %d times, want exactly 4: the first attempt and three retries", calls)
			}
			if err == nil {
				t.Fatalf("InTx returned nil although every attempt failed")
			}
			if !store.IsRetryable(err) {
				t.Errorf("IsRetryable is false for the error of InTx after four retryable failures: %v", err)
			}
			if !errors.Is(err, last) {
				t.Errorf("InTx returned %v, want the failure of the fourth attempt, %v", err, last)
			}
			if userExists(t, db, contact) {
				t.Errorf("the user fn created exists although no attempt was committed")
			}
			checkInUse(t, db, before)
		})
	}
}

// installCommitGuard creates the table tx_commit_probe in the current schema
// of db together with a deferred constraint trigger: the commit of a
// transaction that inserted into the table fails with the SQLSTATE code, as
// long as fewer than failures commits have failed. The counter is a sequence,
// which a rollback does not reset.
func installCommitGuard(t *testing.T, db *sql.DB, code string, failures int) {
	t.Helper()
	statements := []string{
		"CREATE TABLE tx_commit_probe (id int PRIMARY KEY)",
		"CREATE SEQUENCE tx_commit_attempts",
		fmt.Sprintf(`CREATE FUNCTION tx_commit_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF nextval('tx_commit_attempts') <= %d THEN
    RAISE EXCEPTION 'synthetic' USING ERRCODE = '%s';
  END IF;
  RETURN NULL;
END $$`, failures, code),
		`CREATE CONSTRAINT TRIGGER tx_commit_guard AFTER INSERT ON tx_commit_probe
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION tx_commit_guard()`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("install the commit guard: %v", err)
		}
	}
}

// AC-01-5: an attempt also fails retryably when fn returned nil and the commit
// fails with a retryable SQLSTATE. InTx then runs fn again, at most three more
// times, and returns nil exactly when a commit succeeded.
func TestInTxRetriesARetryableFailureOfTheCommit(t *testing.T) {
	tests := []struct {
		name      string
		code      string
		failures  int // commits that fail before one succeeds
		wantCalls int
		wantRows  int
		wantRetry bool // IsRetryable for the error of InTx; false when it is nil
	}{
		{"40001 at three commits, then a commit that succeeds", "40001", 3, 4, 1, false},
		{"40P01 at one commit, then a commit that succeeds", "40P01", 1, 2, 1, false},
		{"40001 at every commit", "40001", 1000, 4, 0, true},
		{"40P01 at every commit", "40P01", 1000, 4, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.DB(t)
			ctx := t.Context()
			installCommitGuard(t, db, tc.code, tc.failures)
			before := db.Stats().InUse

			calls := 0
			var insertErr error
			err := store.InTx(ctx, db, func(tx *sql.Tx) error {
				calls++
				// The statement succeeds: the trigger is deferred to the commit.
				if _, err := tx.ExecContext(ctx, "INSERT INTO tx_commit_probe (id) VALUES (1)"); err != nil {
					insertErr = err
				}
				return nil
			})
			if insertErr != nil {
				t.Fatalf("test error: the insert inside fn failed before the commit: %v", insertErr)
			}
			if calls != tc.wantCalls {
				t.Errorf("fn ran %d times, want %d", calls, tc.wantCalls)
			}
			if tc.wantRetry {
				if err == nil {
					t.Fatalf("InTx returned nil although no commit succeeded")
				}
				if !store.IsRetryable(err) {
					t.Errorf("IsRetryable is false for the error of InTx after four failed commits: %v", err)
				}
			} else if err != nil {
				t.Errorf("InTx returned %v, want nil: the last commit succeeded", err)
			}
			var rows int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM tx_commit_probe").Scan(&rows); err != nil {
				t.Fatalf("count the committed rows: %v", err)
			}
			if rows != tc.wantRows {
				t.Errorf("the table holds %d rows, want %d", rows, tc.wantRows)
			}
			checkInUse(t, db, before)
		})
	}
}

// callInTxFromHere calls InTx from a function of its own, so that the stack of
// fn shows whether fn runs below this call.
//
//go:noinline
func callInTxFromHere(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	return store.InTx(ctx, db, fn)
}

// AC-01-18: fn runs on the goroutine that called InTx: the call of InTx is on
// the stack of fn.
func TestInTxRunsFnOnTheCallingGoroutine(t *testing.T) {
	db := storetest.DB(t)

	var functions []string
	err := callInTxFromHere(t.Context(), db, func(*sql.Tx) error {
		pcs := make([]uintptr, 128)
		frames := runtime.CallersFrames(pcs[:runtime.Callers(0, pcs)])
		for {
			frame, more := frames.Next()
			functions = append(functions, frame.Function)
			if !more {
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("InTx returned %v, want nil", err)
	}
	if len(functions) == 0 {
		t.Fatal("fn did not run")
	}
	onStack := slices.ContainsFunc(functions, func(name string) bool {
		return strings.HasSuffix(name, ".callInTxFromHere")
	})
	if !onStack {
		t.Errorf("the caller of InTx is not on the stack of fn, so fn ran on another goroutine; stack:\n%s", strings.Join(functions, "\n"))
	}
}

// AC-01-18: when fn leaves through runtime.Goexit, the goroutine that called
// InTx ends, so fn ran on it; the transaction is rolled back, fn is not called
// again and the connection is back in the pool.
func TestInTxRollsBackWhenFnLeavesThroughGoexit(t *testing.T) {
	db := storetest.DB(t)
	ctx := bounded(t)
	const contact = "tx-goexit@example.test"
	before := db.Stats().InUse

	var (
		calls     int
		createErr error
		returned  bool
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = store.InTx(ctx, db, func(tx *sql.Tx) error {
			calls++
			_, createErr = usersRepo.Create(ctx, tx, contact, "")
			runtime.Goexit()
			return nil
		})
		returned = true
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("the goroutine that called InTx still runs %v after fn left through runtime.Goexit: fn must run on the calling goroutine", testBound)
	}

	if createErr != nil {
		t.Fatalf("Users.Create inside fn: %v", createErr)
	}
	if returned {
		t.Errorf("InTx returned to its caller although fn left through runtime.Goexit: fn did not run on the calling goroutine")
	}
	if calls != 1 {
		t.Errorf("fn ran %d times, want once", calls)
	}
	if userExists(t, db, contact) {
		t.Errorf("the user fn created exists although fn left through runtime.Goexit")
	}
	checkInUse(t, db, before)
}

// AC-01-18: a failure that is not retryable ends the call at once, in
// whichever attempt it happens: fn is not called again.
func TestInTxDoesNotRetryAFailureThatIsNotRetryable(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()

	t.Run("a unique violation raised by the server", func(t *testing.T) {
		calls := 0
		err := store.InTx(ctx, db, func(tx *sql.Tx) error {
			calls++
			_, err := tx.ExecContext(ctx, raise("23505"))
			return err
		})
		if calls != 1 {
			t.Errorf("fn ran %d times, want once", calls)
		}
		if !store.IsUniqueViolation(err) {
			t.Errorf("IsUniqueViolation is false for the error of InTx: %v", err)
		}
	})

	t.Run("an error of fn after a retryable failure", func(t *testing.T) {
		calls := 0
		var first error
		err := store.InTx(ctx, db, func(tx *sql.Tx) error {
			calls++
			if calls == 1 {
				_, first = tx.ExecContext(ctx, raise("40001"))
				return first
			}
			return errBoom
		})
		if sqlState(first) != "40001" {
			t.Fatalf("test error: the first attempt failed with %v, want SQLSTATE 40001", first)
		}
		if calls != 2 {
			t.Errorf("fn ran %d times, want 2: the retry of the first failure and nothing after the second", calls)
		}
		if !errors.Is(err, errBoom) {
			t.Errorf("InTx returned %v, want the error of the second attempt", err)
		}
	})

	plain := []struct {
		name string
		err  error
	}{
		{"an error of the test", errBoom},
		{"ErrNotFound", store.ErrNotFound},
		{"sql.ErrNoRows", sql.ErrNoRows},
		{"a constructed foreign-key violation", fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "23503"})},
		{"a constructed error without a code", &pgconn.PgError{}},
	}
	for _, tc := range plain {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := store.InTx(ctx, db, func(*sql.Tx) error {
				calls++
				return tc.err
			})
			if calls != 1 {
				t.Errorf("fn ran %d times, want once", calls)
			}
			if !errors.Is(err, tc.err) {
				t.Errorf("InTx returned %v, want the error fn returned, %v", err, tc.err)
			}
		})
	}
}

// AC-01-18: a commit that fails with an error that is not retryable is
// returned and not retried.
func TestInTxDoesNotRetryACommitFailureThatIsNotRetryable(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	installCommitGuard(t, db, "23505", 1000)

	calls := 0
	var insertErr error
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		calls++
		if _, err := tx.ExecContext(ctx, "INSERT INTO tx_commit_probe (id) VALUES (1)"); err != nil {
			insertErr = err
		}
		return nil
	})
	if insertErr != nil {
		t.Fatalf("test error: the insert inside fn failed before the commit: %v", insertErr)
	}
	if calls != 1 {
		t.Errorf("fn ran %d times, want once: the failure of the commit is not retryable", calls)
	}
	if err == nil {
		t.Fatalf("InTx returned nil although the commit failed")
	}
	if !store.IsUniqueViolation(err) {
		t.Errorf("IsUniqueViolation is false for the error of the failed commit: %v", err)
	}
	if store.IsRetryable(err) {
		t.Errorf("IsRetryable is true for the error of a commit that failed with 23505: %v", err)
	}
	var rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM tx_commit_probe").Scan(&rows); err != nil {
		t.Fatalf("count the committed rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("the table holds %d rows, want 0: the commit failed", rows)
	}
}

// AC-01-18: when the context has ended no transaction can be begun: InTx
// returns the context's error and does not call fn.
func TestInTxDoesNotCallFnWhenTheContextHasEnded(t *testing.T) {
	db := storetest.DB(t)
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
			before := db.Stats().InUse
			calls := 0
			err := store.InTx(tc.ctx(t), db, func(*sql.Tx) error {
				calls++
				return nil
			})
			if !errors.Is(err, tc.want) {
				t.Errorf("InTx returned %v, want an error that is %v", err, tc.want)
			}
			if calls != 0 {
				t.Errorf("fn ran %d times, want not at all", calls)
			}
			checkInUse(t, db, before)
		})
	}
}

// AC-01-18: when no transaction can be begun, here because the pool is closed,
// InTx returns the error without calling fn.
func TestInTxDoesNotCallFnWhenNoTransactionCanBegin(t *testing.T) {
	schema := currentSchema(t, storetest.DB(t))
	db := openPool(t, store.Options{SearchPath: schema + ",public"})
	if err := db.Close(); err != nil {
		t.Fatalf("close the pool: %v", err)
	}

	calls := 0
	err := store.InTx(t.Context(), db, func(*sql.Tx) error {
		calls++
		return nil
	})
	if err == nil {
		t.Errorf("InTx on a closed pool returned nil, want the error of the begin")
	}
	if calls != 0 {
		t.Errorf("fn ran %d times, want not at all", calls)
	}
}

// AC-01-18: when fn returns nil although a statement in it failed, the server
// has aborted the transaction: InTx returns an error, not nil, does not retry,
// and nothing fn wrote is visible.
func TestInTxReturnsAnErrorWhenFnSwallowsAFailedStatement(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "tx-swallow@example.test"
	before := db.Stats().InUse

	calls := 0
	var createErr, divisionErr error
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		calls++
		_, createErr = usersRepo.Create(ctx, tx, contact, "")
		_, divisionErr = tx.ExecContext(ctx, "SELECT 1/0")
		return nil // the failure is ignored on purpose
	})
	if createErr != nil {
		t.Fatalf("Users.Create inside fn: %v", createErr)
	}
	if sqlState(divisionErr) != "22012" {
		t.Fatalf("test error: the division by zero failed with %v, want SQLSTATE 22012", divisionErr)
	}
	if err == nil {
		t.Errorf("InTx returned nil although the transaction was aborted by a failed statement")
	}
	if calls != 1 {
		t.Errorf("fn ran %d times, want once: the failed commit is not retryable", calls)
	}
	if userExists(t, db, contact) {
		t.Errorf("the user fn created exists although its transaction was aborted")
	}
	checkInUse(t, db, before)
}

// AC-01-18: each attempt uses one connection of the pool, from its begin to
// its commit or rollback: InTx completes on a pool limited to one connection,
// also when it has to retry.
func TestInTxWorksOnAPoolOfOneConnection(t *testing.T) {
	schema := currentSchema(t, storetest.DB(t))
	db := openPool(t, store.Options{MaxOpenConns: 1, SearchPath: schema + ",public"})
	ctx := bounded(t)
	const contact = "tx-one-connection@example.test"

	calls := 0
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		calls++
		if calls <= 3 {
			_, err := tx.ExecContext(ctx, raise("40001"))
			return err
		}
		_, err := usersRepo.Create(ctx, tx, contact, "")
		return err
	})
	if err != nil {
		t.Fatalf("InTx on a pool of one connection returned %v, want nil", err)
	}
	if calls != 4 {
		t.Errorf("fn ran %d times, want 4: three retryable failures and the success", calls)
	}
	checkInUse(t, db, 0)
	if !userExists(t, db, contact) {
		t.Errorf("the user of the fourth attempt does not exist: it was not committed")
	}

	err = store.InTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := usersRepo.Create(ctx, tx, "tx-one-connection-2@example.test", ""); err != nil {
			return err
		}
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Errorf("InTx on a pool of one connection returned %v, want the error of fn", err)
	}
	checkInUse(t, db, 0)
	if userExists(t, db, "tx-one-connection-2@example.test") {
		t.Errorf("the user fn created exists although fn returned an error")
	}
}

// AC-01-18: InTx may be called from any number of goroutines at once: every
// one of eight concurrent calls returns nil and every transaction is committed.
func TestInTxCommitsEveryConcurrentTransaction(t *testing.T) {
	db := storetest.DB(t)
	ctx := bounded(t)
	const n = 8
	contact := func(i int) string { return fmt.Sprintf("tx-concurrent-%d@example.test", i) }
	before := db.Stats().InUse

	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			errs[i] = store.InTx(ctx, db, func(tx *sql.Tx) error {
				_, err := usersRepo.Create(ctx, tx, contact(i), "")
				return err
			})
		})
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("call %d of InTx returned %v, want nil", i, err)
		}
		if !userExists(t, db, contact(i)) {
			t.Errorf("the user of call %d does not exist: its transaction was not committed", i)
		}
	}
	var rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&rows); err != nil {
		t.Fatalf("count the users: %v", err)
	}
	if rows != n {
		t.Errorf("the table users holds %d rows, want %d: one per call", rows, n)
	}
	checkInUse(t, db, before)
}
