package store

import "errors"

// ErrNotFound reports that the row a repository was asked for does not exist.
var ErrNotFound = errors.New("store: not found")

// IsUniqueViolation reports whether err is, or wraps, a PostgreSQL error with
// SQLSTATE 23505 (unique_violation). It is false for nil.
func IsUniqueViolation(err error) bool {
	panic("harness:stub phase-01")
}

// IsForeignKeyViolation reports whether err is, or wraps, a PostgreSQL error with
// SQLSTATE 23503 (foreign_key_violation). It is false for nil.
func IsForeignKeyViolation(err error) bool {
	panic("harness:stub phase-01")
}

// IsRetryable reports whether err is, or wraps, a PostgreSQL error with SQLSTATE
// 40001 (serialization_failure) or 40P01 (deadlock_detected): a transaction that
// fails this way succeeds when it is run again. It is false for nil.
func IsRetryable(err error) bool {
	panic("harness:stub phase-01")
}
