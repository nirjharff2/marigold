package store

import (
	"context"
	"database/sql"
	"errors"
)

// Migration is one schema migration: the SQL that applies it and the SQL that
// reverts it. Version is its position in the set, counted from 1. Name is the name
// part of its file: "identity" for 0001_identity.up.sql.
type Migration struct {
	Version int
	Name    string
	Up      string
	Down    string
}

// MigrationLockKey is the first of the two int4 keys of the session-level advisory
// lock that Up and Down hold while they work. The second key is
// hashtext(current_schema()), so the lock is one per schema.
const MigrationLockKey int32 = 1296518219

// ErrInvalidMigrations reports a migration set that is not ascending and
// contiguous from version 1.
var ErrInvalidMigrations = errors.New("store: invalid migration set")

// ErrUnknownVersion is the error of Down when the newest applied migration is not
// in the migrator's set, so that its Down SQL is unknown.
var ErrUnknownVersion = errors.New("store: applied migration is not in the migration set")

// Migrations returns the embedded migrations in ascending order of version: a new
// slice on every call, element i having version i+1. It fails with
// ErrInvalidMigrations when the embedded files do not form such a set.
func Migrations() ([]Migration, error) {
	panic("harness:stub phase-01")
}

// LatestVersion returns the version of the newest embedded migration, which is the
// length of Migrations(). It returns 0 when Migrations fails.
func LatestVersion() int {
	panic("harness:stub phase-01")
}

// Migrator applies and reverts migrations on the current schema of a pool and
// records them in the table schema_migrations of that schema. It is safe for
// concurrent use. Obtain one from NewMigrator or NewMigratorFrom.
type Migrator struct{}

// NewMigrator returns a migrator for db over the embedded migrations. It performs
// no I/O.
func NewMigrator(db *sql.DB) *Migrator {
	panic("harness:stub phase-01")
}

// NewMigratorFrom returns a migrator for db over a copy of ms instead of the
// embedded migrations. ms must be ascending and contiguous from version 1:
// otherwise Up and Down fail with ErrInvalidMigrations. It performs no I/O.
func NewMigratorFrom(db *sql.DB, ms []Migration) *Migrator {
	panic("harness:stub phase-01")
}

// Up applies, in ascending order, every migration whose version is above the
// recorded one, each in its own transaction together with its bookkeeping row, and
// returns the versions it applied. It holds the migration lock of the schema while
// it works. A failing migration is rolled back and ends the call: applied then
// holds the versions that were committed before it.
func (m *Migrator) Up(ctx context.Context) (applied []int, err error) {
	panic("harness:stub phase-01")
}

// Down reverts the newest steps applied migrations in descending order, each in
// its own transaction, and returns the versions it reverted. When fewer than steps
// are applied it reverts them all; steps below 1 reverts nothing. It holds the
// migration lock of the schema while it works.
func (m *Migrator) Down(ctx context.Context, steps int) (reverted []int, err error) {
	panic("harness:stub phase-01")
}

// Version returns the newest recorded version of the current schema, or 0 when
// nothing is applied. It only reads: it creates no table and takes no lock.
func (m *Migrator) Version(ctx context.Context) (int, error) {
	panic("harness:stub phase-01")
}
