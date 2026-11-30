// Package storetest gives database tests a private schema of the test database.
// It is imported by tests only, and it is the one package outside cmd/marigold
// that reads the process environment: MARIGOLD_TEST_DSN and MARIGOLD_REQUIRE_DB.
package storetest

import (
	"database/sql"
	"testing"
)

// DSN returns the URL of the test database from MARIGOLD_TEST_DSN. When the
// variable is empty it skips the test, or fails it when MARIGOLD_REQUIRE_DB is 1.
// A value that is not a postgres:// or postgresql:// URL fails the test.
func DSN(t testing.TB) string {
	panic("harness:stub phase-01")
}

// DB returns a pool on a private schema of the test database with every embedded
// migration applied. The schema is dropped and the pool closed when the test ends.
// It skips or fails as DSN does.
func DB(t testing.TB) *sql.DB {
	panic("harness:stub phase-01")
}

// EmptyDB returns a pool on a private schema of the test database in which nothing
// is applied: no table, no schema_migrations. The schema is dropped and the pool
// closed when the test ends. It skips or fails as DSN does.
func EmptyDB(t testing.TB) *sql.DB {
	panic("harness:stub phase-01")
}
