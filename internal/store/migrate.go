package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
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

// migrationFiles holds the migrations of the binary.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationsDir is the directory of migrationFiles that holds the files.
const migrationsDir = "migrations"

// migrationFileName matches the name of a migration file. It captures the
// NNNN_name that the two files of a migration share, and the direction.
var migrationFileName = regexp.MustCompile(`^([0-9]{4}_[a-z0-9_]+)\.(up|down)\.sql$`)

// Migrations returns the embedded migrations in ascending order of version: a new
// slice on every call, element i having version i+1. It fails with
// ErrInvalidMigrations when the embedded files do not form such a set.
func Migrations() ([]Migration, error) {
	return readMigrations(migrationFiles, migrationsDir)
}

// readMigrations returns the migrations that the files of dir form: one per pair
// NNNN_name.up.sql and NNNN_name.down.sql, the versions contiguous from 0001. A
// file of another name, a file without its counterpart, a gap, a version 0000 and
// a version with two names are ErrInvalidMigrations.
func readMigrations(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMigrations, err)
	}
	// The SQL of every file, by the NNNN_name of its pair.
	ups, downs := make(map[string]string), make(map[string]string)
	for _, entry := range entries {
		m := migrationFileName.FindStringSubmatch(entry.Name())
		if m == nil {
			return nil, fmt.Errorf("%w: the file %s is not named NNNN_name.up.sql or NNNN_name.down.sql",
				ErrInvalidMigrations, entry.Name())
		}
		text, err := fs.ReadFile(fsys, path.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidMigrations, err)
		}
		if m[2] == "up" {
			ups[m[1]] = string(text)
		} else {
			downs[m[1]] = string(text)
		}
	}

	// In ascending order the pair at index i is the one of version i+1, or the
	// set has a gap, a version 0000 or two names for one version.
	pairs := slices.Sorted(maps.Keys(ups))
	ms := make([]Migration, 0, len(pairs))
	for i, pair := range pairs {
		version := i + 1
		if due := fmt.Sprintf("%04d", version); pair[:4] != due {
			return nil, fmt.Errorf("%w: found %s where version %s is due", ErrInvalidMigrations, pair, due)
		}
		down, ok := downs[pair]
		if !ok {
			return nil, fmt.Errorf("%w: %s.up.sql has no down file", ErrInvalidMigrations, pair)
		}
		ms = append(ms, Migration{Version: version, Name: pair[5:], Up: ups[pair], Down: down})
	}
	// Every up file has its down file, so a down file that is left has no up.
	if len(downs) > len(ups) {
		for _, pair := range slices.Sorted(maps.Keys(downs)) {
			if _, ok := ups[pair]; !ok {
				return nil, fmt.Errorf("%w: %s.down.sql has no up file", ErrInvalidMigrations, pair)
			}
		}
	}
	return ms, nil
}

// LatestVersion returns the version of the newest embedded migration, which is the
// length of Migrations(). It returns 0 when Migrations fails.
func LatestVersion() int {
	ms, err := Migrations()
	if err != nil {
		return 0
	}
	return len(ms)
}

// Migrator applies and reverts migrations on the current schema of a pool and
// records them in the table schema_migrations of that schema. It is safe for
// concurrent use. Obtain one from NewMigrator or NewMigratorFrom.
type Migrator struct {
	db *sql.DB
	// ms is the set: ms[i] has version i+1 when err is nil. Nothing writes
	// either field after the constructor returned.
	ms []Migration
	// err is why the set cannot be used. Up and Down return it and touch
	// nothing.
	err error
}

// NewMigrator returns a migrator for db over the embedded migrations. It performs
// no I/O.
func NewMigrator(db *sql.DB) *Migrator {
	ms, err := Migrations()
	m := NewMigratorFrom(db, ms)
	if err != nil {
		m.err = err
	}
	return m
}

// NewMigratorFrom returns a migrator for db over a copy of ms instead of the
// embedded migrations. ms must be ascending and contiguous from version 1:
// otherwise Up and Down fail with ErrInvalidMigrations. It performs no I/O.
func NewMigratorFrom(db *sql.DB, ms []Migration) *Migrator {
	m := &Migrator{db: db, ms: slices.Clone(ms)}
	for i, mig := range m.ms {
		if mig.Version != i+1 {
			m.err = fmt.Errorf("%w: element %d has the version %d, want %d", ErrInvalidMigrations, i, mig.Version, i+1)
			break
		}
	}
	return m
}

// The statements of the migrator. Its bookkeeping table is the only table that Go
// source creates: it is not one of the tables of the blueprint, and it must exist
// before the first migration can be recorded.
const (
	lockMigrations   = `SELECT pg_advisory_lock($1, hashtext(current_schema()))`
	unlockMigrations = `SELECT pg_advisory_unlock($1, hashtext(current_schema()))`

	createBookkeeping = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    int         PRIMARY KEY,
  name       text        NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
);`
	// The catalogue is asked for the current schema alone. A statement that
	// names schema_migrations resolves the name along the whole search path,
	// and the driver's prepared statement keeps what it resolved: run on a
	// schema without the table, it would read the table of a schema behind it
	// and go on reading it after this schema got its own.
	bookkeepingExists = `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_tables WHERE schemaname = current_schema() AND tablename = 'schema_migrations')`
	newestRecorded    = `SELECT COALESCE(max(version), 0) FROM schema_migrations`
	recordMigration   = `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`
	forgetMigration   = `DELETE FROM schema_migrations WHERE version = $1`
)

// releaseTimeout bounds each step of releasing the migration lock. The release
// happens also when the context of the call has ended, so it has a bound of its
// own.
const releaseTimeout = 5 * time.Second

// Up applies, in ascending order, every migration whose version is above the
// recorded one, each in its own transaction together with its bookkeeping row, and
// returns the versions it applied. It holds the migration lock of the schema while
// it works. A failing migration is rolled back and ends the call: applied then
// holds the versions that were committed before it.
func (m *Migrator) Up(ctx context.Context) (applied []int, err error) {
	if m.err != nil {
		return nil, m.err
	}
	err = m.locked(ctx, func(conn *sql.Conn) error {
		recorded := 0
		prepare := func(tx *sql.Tx) (err error) {
			if _, err = tx.ExecContext(ctx, createBookkeeping); err != nil {
				return fmt.Errorf("create the table schema_migrations: %w", err)
			}
			recorded, err = recordedVersion(ctx, tx)
			return err
		}
		if err := inConnTx(ctx, conn, prepare); err != nil {
			return err
		}
		for _, mig := range m.ms {
			if mig.Version <= recorded {
				continue
			}
			err := inConnTx(ctx, conn, func(tx *sql.Tx) error {
				if err := execMigration(ctx, tx, mig.Up); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, recordMigration, mig.Version, mig.Name)
				return err
			})
			if err != nil {
				return fmt.Errorf("apply migration %s: %w", migrationLabel(mig), err)
			}
			applied = append(applied, mig.Version)
		}
		return nil
	})
	return applied, err
}

// Down reverts the newest steps applied migrations in descending order, each in
// its own transaction, and returns the versions it reverted. When fewer than steps
// are applied it reverts them all; steps below 1 reverts nothing. It holds the
// migration lock of the schema while it works.
func (m *Migrator) Down(ctx context.Context, steps int) (reverted []int, err error) {
	if m.err != nil {
		return nil, m.err
	}
	if steps < 1 {
		return nil, nil
	}
	err = m.locked(ctx, func(conn *sql.Conn) error {
		// Under the lock nothing else moves the recorded version: it is read
		// once and counted down.
		recorded := 0
		read := func(tx *sql.Tx) (err error) {
			recorded, err = recordedVersion(ctx, tx)
			return err
		}
		if err := inConnTx(ctx, conn, read); err != nil {
			return err
		}
		for version := recorded; version >= 1 && len(reverted) < steps; version-- {
			if version > len(m.ms) {
				return fmt.Errorf("%w: version %d", ErrUnknownVersion, version)
			}
			mig := m.ms[version-1]
			err := inConnTx(ctx, conn, func(tx *sql.Tx) error {
				if err := execMigration(ctx, tx, mig.Down); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, forgetMigration, mig.Version)
				return err
			})
			if err != nil {
				return fmt.Errorf("revert migration %s: %w", migrationLabel(mig), err)
			}
			reverted = append(reverted, mig.Version)
		}
		return nil
	})
	return reverted, err
}

// Version returns the newest recorded version of the current schema, or 0 when
// nothing is applied. It only reads: it creates no table and takes no lock.
func (m *Migrator) Version(ctx context.Context) (int, error) {
	return recordedVersion(ctx, m.db)
}

// locked takes one connection of the pool, takes the migration lock of its current
// schema on it, calls work with it and releases the lock. Everything Up and Down
// do happens on that one connection, so a pool of one connection is enough.
//
// The lock belongs to the session and outlives the return of its connection to
// the pool. So when locked returns, either the server has confirmed the release,
// or the connection is closed, which makes the server end the session and release
// the lock itself.
//
// Under the lock work runs its statements through inConnTx. A statement that is
// handed to the connection itself with a context that has ended makes the driver
// give the connection up, and then the lock can no longer be released by a
// statement; a transaction refuses such a statement before it reaches the driver.
func (m *Migrator) locked(ctx context.Context, work func(conn *sql.Conn) error) error {
	conn, err := m.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("take a connection of the pool: %w", err)
	}
	// Close hands the connection back to the pool. It fails only for a
	// connection that the pool has discarded already.
	defer func() { _ = conn.Close() }()
	closed := driverClosed(conn)

	// The server makes the session wait here until the lock is free.
	if _, err := conn.ExecContext(ctx, lockMigrations, MigrationLockKey); err != nil {
		// When ctx ended the wait, the driver has given the connection up
		// while the session still stands in the queue for the lock.
		abandon(conn, closed)
		return withContextErr(ctx, fmt.Errorf("take the migration lock: %w", err))
	}
	defer releaseLock(ctx, conn, closed)

	return withContextErr(ctx, work(conn))
}

// releaseLock releases the migration lock that the session of conn holds, also
// when ctx has ended. A connection on which the server does not confirm the
// release is abandoned instead of returned to the pool.
func releaseLock(ctx context.Context, conn *sql.Conn, closed <-chan struct{}) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	var released sql.Null[bool]
	err := conn.QueryRowContext(ctx, unlockMigrations, MigrationLockKey).Scan(&released)
	if err == nil && released.Valid && released.V {
		return
	}
	abandon(conn, closed)
}

// abandon closes the connection behind conn instead of returning it to the pool,
// and waits until the driver has finished closing it: the server releases the
// locks of a session that ends, and rolls its open transaction back. closed is the
// channel of driverClosed for conn.
func abandon(conn *sql.Conn, closed <-chan struct{}) {
	// driver.ErrBadConn is the pool's own word for a connection that must not
	// be used again. Raw fails otherwise only for a connection that the pool
	// has discarded already, which is what is wanted here.
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	if closed == nil {
		return
	}
	timeout := time.NewTimer(releaseTimeout)
	defer timeout.Stop()
	select {
	case <-closed:
	case <-timeout.C:
	}
}

// driverClosed returns the channel that the pgx driver closes when it has finished
// closing the connection behind conn, and nil for a connection of another driver.
// For a connection that the driver gave up because a context ended while a
// statement ran, the channel is closed after the session has ended: the driver
// asks the server to cancel the statement and reads until the server closes its
// side, which the server does when the session is gone. Only the channel leaves
// the callback of Raw, never the connection of the driver.
func driverClosed(conn *sql.Conn) <-chan struct{} {
	var closed <-chan struct{}
	// Raw fails only for a connection that is closed. Then every statement on
	// conn fails as well, and there is nothing to wait for.
	_ = conn.Raw(func(driverConn any) error {
		if c, ok := driverConn.(*stdlib.Conn); ok {
			closed = c.Conn().PgConn().CleanupDone()
		}
		return nil
	})
	return closed
}

// inConnTx runs fn in one transaction on conn and commits it. When fn fails, the
// transaction is rolled back.
//
// The transaction is begun under a context that the end of ctx does not reach.
// database/sql rolls a transaction back from a goroutine of its own when the
// context it was begun with ends, and closes the connection then, under the hands
// of the call that still works on it. So fn passes ctx to its statements instead:
// once ctx has ended, a statement is refused before it reaches the driver, and a
// statement that runs is interrupted. Either way the transaction ends here, on the
// goroutine of the call, by its rollback.
func inConnTx(ctx context.Context, conn *sql.Conn, fn func(tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	return runTx(tx, fn)
}

// execMigration sends the SQL of a migration file as one command. Without
// arguments the driver uses the simple query protocol, so the text may hold
// several statements; an empty text is an empty query, which does nothing.
func execMigration(ctx context.Context, tx *sql.Tx, migrationSQL string) error {
	_, err := tx.ExecContext(ctx, migrationSQL)
	return err
}

// recordedVersion returns the recorded version of the current schema of q: the
// greatest version in its bookkeeping table, and 0 when the schema has no such
// table or the table is empty.
func recordedVersion(ctx context.Context, q DBTX) (int, error) {
	var exists bool
	if err := q.QueryRowContext(ctx, bookkeepingExists).Scan(&exists); err != nil {
		return 0, fmt.Errorf("look for the table schema_migrations: %w", err)
	}
	if !exists {
		return 0, nil
	}
	var version int
	if err := q.QueryRowContext(ctx, newestRecorded).Scan(&version); err != nil {
		return 0, fmt.Errorf("read the recorded version: %w", err)
	}
	return version, nil
}

// migrationLabel returns the NNNN_name of a migration, as its files are named.
func migrationLabel(mig Migration) string {
	return fmt.Sprintf("%04d_%s", mig.Version, mig.Name)
}

// withContextErr returns err with the error of ctx in its chain when ctx has
// ended. The driver reports a statement that it did not send, because the context
// had ended, as a lost connection and not as the context's error.
func withContextErr(ctx context.Context, err error) error {
	ctxErr := ctx.Err()
	if err == nil || ctxErr == nil || errors.Is(err, ctxErr) {
		return err
	}
	return fmt.Errorf("%w: %w", ctxErr, err)
}
