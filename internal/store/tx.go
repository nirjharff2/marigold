package store

import (
	"context"
	"database/sql"
	"fmt"
)

// txAttempts is how often one InTx calls fn at most: the first attempt and three
// retries.
const txAttempts = 4

// InTx runs fn in one transaction of db: it commits when fn returns nil and rolls
// back when fn returns an error, panics or leaves through runtime.Goexit. A panic
// continues with its value. fn runs on the calling goroutine.
//
// When fn or the commit fails with an error for which IsRetryable is true, InTx
// rolls back and runs fn again in a new transaction, at most three more times; the
// fourth such failure is returned. fn must therefore be safe to run more than once.
func InTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	for attempt := 1; ; attempt++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin transaction: %w", err)
		}
		err = runTx(tx, fn)
		if attempt == txAttempts || !IsRetryable(err) {
			return err
		}
	}
}

// runTx calls fn with tx and commits when fn returns nil. In every other case it
// rolls back: when fn returns an error, when it panics and when it leaves through
// runtime.Goexit. It recovers nothing, so a panic continues with its value.
func runTx(tx *sql.Tx, fn func(tx *sql.Tx) error) error {
	committing := false
	defer func() {
		if !committing {
			// What fn did is what the caller learns. A rollback fails only on a
			// connection that is lost, and there the server ends the transaction.
			_ = tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	committing = true
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}
