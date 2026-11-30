// Package storetest gives database tests a private schema of the test database.
// It is imported by tests only, and it is the one package outside cmd/marigold
// that reads the process environment: MARIGOLD_TEST_DSN and MARIGOLD_REQUIRE_DB.
package storetest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"regexp"
	"testing"
	"time"

	"marigold/internal/store"
)

// The variables of the process environment that the helpers read.
const (
	envDSN     = "MARIGOLD_TEST_DSN"   // the URL of the test database
	envRequire = "MARIGOLD_REQUIRE_DB" // "1": a missing URL fails the test instead of skipping it
)

// schemaName is the form of the name of a private schema. A schema name cannot be
// a statement parameter, so only a name of this form reaches SQL text.
var schemaName = regexp.MustCompile(`^test_[0-9a-f]{16}$`)

// errSchemaName reports a schema name that is not of the form of schemaName.
var errSchemaName = errors.New("storetest: the schema name is not test_ and 16 hexadecimal digits")

// cleanupTimeout bounds the work of a cleanup, which runs after the context of
// its test has ended.
const cleanupTimeout = 30 * time.Second

// DSN returns the URL of the test database from MARIGOLD_TEST_DSN. When the
// variable is empty it skips the test, or fails it when MARIGOLD_REQUIRE_DB is 1.
// A value that is not a postgres:// or postgresql:// URL fails the test.
func DSN(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv(envDSN)
	if dsn == "" {
		if os.Getenv(envRequire) == "1" {
			t.Fatalf("storetest: %s is not set although %s is 1", envDSN, envRequire)
		}
		t.Skipf("storetest: %s is not set", envDSN)
	}
	// Neither the value nor the error of url.Parse, which quotes it, is
	// written: the URL holds the password of the database.
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatalf("storetest: %s is not a postgres:// or postgresql:// URL", envDSN)
	}
	return dsn
}

// DB returns a pool on a private schema of the test database with every embedded
// migration applied. The schema is dropped and the pool closed when the test ends.
// It skips or fails as DSN does.
func DB(t testing.TB) *sql.DB {
	t.Helper()
	db := EmptyDB(t)
	if _, err := store.NewMigrator(db).Up(t.Context()); err != nil {
		t.Fatalf("storetest: apply the migrations: %v", err)
	}
	return db
}

// EmptyDB returns a pool on a private schema of the test database in which nothing
// is applied: no table, no schema_migrations. The schema is dropped and the pool
// closed when the test ends. It skips or fails as DSN does.
func EmptyDB(t testing.TB) *sql.DB {
	t.Helper()
	dsn := DSN(t)
	ctx := t.Context()

	schema := newSchemaName()
	if err := createSchema(ctx, dsn, schema); err != nil {
		t.Fatalf("storetest: create the schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if err := dropSchema(ctx, dsn, schema); err != nil {
			t.Errorf("storetest: drop the schema %s: %v", schema, err)
		}
	})

	db, err := store.Open(ctx, dsn, store.Options{SearchPath: schema + ",public"})
	if err != nil {
		t.Fatalf("storetest: open a pool on the schema %s: %v", schema, err)
	}
	// Cleanups run last first: the pool is closed before its schema is dropped,
	// so no connection of the test holds a lock on what the drop removes.
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("storetest: close the pool on the schema %s: %v", schema, err)
		}
	})
	return db
}

// newSchemaName returns the name of a new private schema: test_ and 16
// hexadecimal digits from crypto/rand.
func newSchemaName() string {
	var random [8]byte
	// rand.Read fills the slice and never returns an error.
	_, _ = rand.Read(random[:])
	return "test_" + hex.EncodeToString(random[:])
}

// createSchema creates the private schema.
func createSchema(ctx context.Context, dsn, schema string) error {
	if !schemaName.MatchString(schema) {
		return errSchemaName
	}
	return onOwnPool(ctx, dsn, func(db *sql.DB) error {
		// verify:allow-dynamic-sql a schema name cannot be a parameter; schemaName admits only test_ and 16 hexadecimal digits
		_, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema)
		return err
	})
}

// dropSchema drops the private schema with everything in it.
func dropSchema(ctx context.Context, dsn, schema string) error {
	if !schemaName.MatchString(schema) {
		return errSchemaName
	}
	return onOwnPool(ctx, dsn, func(db *sql.DB) error {
		// verify:allow-dynamic-sql a schema name cannot be a parameter; schemaName admits only test_ and 16 hexadecimal digits
		_, err := db.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		return err
	})
}

// onOwnPool calls fn with a pool of the helper's own on the test database and
// closes it. The helpers create and drop a schema this way, so that the drop does
// not depend on the pool of the test, which the test may have closed.
func onOwnPool(ctx context.Context, dsn string, fn func(db *sql.DB) error) error {
	db, err := store.Open(ctx, dsn, store.Options{})
	if err != nil {
		return err
	}
	// What fn did to the database is done when the pool is closed. Whether a
	// pool that is thrown away closes cleanly changes nothing about it, and
	// reporting it would make a schema that exists look like one that does not.
	defer func() { _ = db.Close() }()
	return fn(db)
}
