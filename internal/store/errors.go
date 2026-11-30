package store

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNotFound reports that the row a repository was asked for does not exist.
var ErrNotFound = errors.New("store: not found")

// The SQLSTATE codes that the helpers of this file know.
const (
	stateForeignKeyViolation  = "23503"
	stateUniqueViolation      = "23505"
	stateSerializationFailure = "40001"
	stateDeadlockDetected     = "40P01"
)

// IsUniqueViolation reports whether err is, or wraps, a PostgreSQL error with
// SQLSTATE 23505 (unique_violation). It is false for nil.
func IsUniqueViolation(err error) bool {
	return sqlState(err) == stateUniqueViolation
}

// IsForeignKeyViolation reports whether err is, or wraps, a PostgreSQL error with
// SQLSTATE 23503 (foreign_key_violation). It is false for nil.
func IsForeignKeyViolation(err error) bool {
	return sqlState(err) == stateForeignKeyViolation
}

// IsRetryable reports whether err is, or wraps, a PostgreSQL error with SQLSTATE
// 40001 (serialization_failure) or 40P01 (deadlock_detected): a transaction that
// fails this way succeeds when it is run again. It is false for nil.
func IsRetryable(err error) bool {
	state := sqlState(err)
	return state == stateSerializationFailure || state == stateDeadlockDetected
}

// sqlState returns the SQLSTATE of the PostgreSQL error that err is or wraps,
// and "" when err holds none.
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}
