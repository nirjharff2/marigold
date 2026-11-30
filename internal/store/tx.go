package store

import (
	"context"
	"database/sql"
)

// InTx runs fn in one transaction of db: it commits when fn returns nil and rolls
// back when fn returns an error, panics or leaves through runtime.Goexit. A panic
// continues with its value. fn runs on the calling goroutine.
//
// When fn or the commit fails with an error for which IsRetryable is true, InTx
// rolls back and runs fn again in a new transaction, at most three more times; the
// fourth such failure is returned. fn must therefore be safe to run more than once.
func InTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	panic("harness:stub phase-01")
}
