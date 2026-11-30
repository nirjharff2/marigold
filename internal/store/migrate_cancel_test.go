package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// migrationLockWaiters returns how many sessions wait for the migration lock of
// the current schema of db.
func migrationLockWaiters(t *testing.T, db *sql.DB) int {
	t.Helper()
	// pg_locks shows the two int4 keys of an advisory lock as the unsigned
	// classid and objid, with objsubid 2.
	const waiters = `SELECT count(*) FROM pg_catalog.pg_locks
WHERE locktype = 'advisory' AND NOT granted AND objsubid = 2
  AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
  AND classid::bigint = $1
  AND objid::bigint = (hashtext(current_schema())::bigint & 4294967295)`
	var n int
	if err := db.QueryRowContext(t.Context(), waiters, int64(store.MigrationLockKey)).Scan(&n); err != nil {
		t.Fatalf("count the sessions that wait for the migration lock: %v", err)
	}
	return n
}

// cancelWhenWaiting starts call on a goroutine of its own, cancels its context
// as soon as a session waits for the advisory lock key of the current schema of
// db, and returns the error of call once it has returned.
func cancelWhenWaiting(t *testing.T, db *sql.DB, key int32, call func(ctx context.Context) error) error {
	t.Helper()
	ctx := bounded(t)
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var callErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		callErr = call(callCtx)
	}()
	if !awaitLockWaiter(ctx, t, db, key, done) {
		t.Fatalf("the call returned the error %v before a session waited for the advisory lock %d", callErr, key)
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("the call did not return within %v after its context was cancelled", testBound)
	}
	return callErr
}

// AC-01-17: when the context of Up or Down ends while the call waits for the
// migration lock, the session of the call has left the queue for the lock when
// the call returns: no session waits for it any more, so that another session
// takes the lock at once when its holder releases it.
func TestMigratorHasLeftTheQueueForTheLockWhenItsContextEnds(t *testing.T) {
	calls := []struct {
		name string
		call func(ctx context.Context, m *store.Migrator) error
	}{
		{"Up", func(ctx context.Context, m *store.Migrator) error {
			_, err := m.Up(ctx)
			return err
		}},
		{"Down", func(ctx context.Context, m *store.Migrator) error {
			_, err := m.Down(ctx, 1)
			return err
		}},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.EmptyDB(t)
			ctx := bounded(t)
			// A session can take its own advisory lock again, so the lock is
			// tried from a pool that the migrator never used.
			second := openPool(t, store.Options{SearchPath: currentSchema(t, db) + ",public"})
			m := store.NewMigratorFrom(db, threeMigrations())
			if _, err := m.Up(ctx); err != nil {
				t.Fatalf("Up returned the error %v, want nil", err)
			}
			release := holdMigrationLock(t, db)
			defer release()
			before := db.Stats().InUse

			err := cancelWhenWaiting(t, db, store.MigrationLockKey, func(ctx context.Context) error { return tc.call(ctx, m) })
			if !errors.Is(err, context.Canceled) {
				t.Errorf("the call returned the error %v after its context was cancelled, want one that is context.Canceled", err)
			}
			if n := migrationLockWaiters(t, db); n != 0 {
				t.Errorf("%d sessions wait for the migration lock after the call returned, want none", n)
			}
			checkInUse(t, db, before)

			release()
			if !lockIsFree(t, second) {
				t.Errorf("another session cannot take the migration lock that its holder released: a session of the cancelled call was still in the queue")
			}
			checkRecorded(t, m, 3)
		})
	}
}

// AC-01-17: when the context of Up or Down ends while a migration runs, the
// migration in flight is rolled back and the migration lock is released when
// the call returns: another session takes the lock at once, and the connection
// of the call is no longer in use.
func TestMigratorHasReleasedTheLockWhenItsContextEndsDuringAMigration(t *testing.T) {
	// A migration with this statement waits, inside its transaction, for a
	// lock that the test holds.
	gate := fmt.Sprintf(" SELECT pg_advisory_xact_lock(%d, hashtext(current_schema()));", gateLockKey)

	t.Run("Up", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		ctx := bounded(t)
		second := openPool(t, store.Options{SearchPath: currentSchema(t, db) + ",public"})
		ms := threeMigrations()
		ms[1].Up += gate
		m := store.NewMigratorFrom(db, ms)
		openGate := holdLock(t, db, gateLockKey)
		defer openGate()
		before := db.Stats().InUse

		var applied []int
		err := cancelWhenWaiting(t, db, gateLockKey, func(ctx context.Context) (err error) {
			applied, err = m.Up(ctx)
			return err
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Up returned the error %v after its context was cancelled, want one that is context.Canceled", err)
		}
		if !lockIsFree(t, second) {
			t.Errorf("another session cannot take the migration lock after the cancelled Up returned")
		}
		checkInUse(t, db, before)
		checkVersions(t, "Up whose context ended during its second migration", applied, []int{1})
		checkRecorded(t, m, 1)
		checkTables(t, db, true, tableOne)
		checkTables(t, db, false, tableTwo, tableThree)

		openGate()
		again, err := m.Up(ctx)
		if err != nil {
			t.Fatalf("Up after the cancelled one returned the error %v, want nil", err)
		}
		checkVersions(t, "Up after the cancelled one", again, []int{2, 3})
	})

	t.Run("Down", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		ctx := bounded(t)
		second := openPool(t, store.Options{SearchPath: currentSchema(t, db) + ",public"})
		ms := threeMigrations()
		ms[2].Down += gate
		m := store.NewMigratorFrom(db, ms)
		if _, err := m.Up(ctx); err != nil {
			t.Fatalf("Up returned the error %v, want nil", err)
		}
		openGate := holdLock(t, db, gateLockKey)
		defer openGate()
		before := db.Stats().InUse

		var reverted []int
		err := cancelWhenWaiting(t, db, gateLockKey, func(ctx context.Context) (err error) {
			reverted, err = m.Down(ctx, 3)
			return err
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Down returned the error %v after its context was cancelled, want one that is context.Canceled", err)
		}
		if !lockIsFree(t, second) {
			t.Errorf("another session cannot take the migration lock after the cancelled Down returned")
		}
		checkInUse(t, db, before)
		checkVersions(t, "Down whose context ended during its first migration", reverted, nil)
		checkRecorded(t, m, 3)
		checkTables(t, db, true, tableOne, tableTwo, tableThree)

		openGate()
		again, err := m.Down(ctx, 3)
		if err != nil {
			t.Fatalf("Down after the cancelled one returned the error %v, want nil", err)
		}
		checkVersions(t, "Down after the cancelled one", again, []int{3, 2, 1})
	})
}
