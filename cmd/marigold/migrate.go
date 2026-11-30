package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"marigold/internal/store"
)

// The actions of migrate.
const (
	migrateUp      = "up"
	migrateDown    = "down"
	migrateVersion = "version"
)

// migrateCall is what the arguments of migrate ask for.
type migrateCall struct {
	action string // migrateUp, migrateDown or migrateVersion
	steps  int    // for migrateDown: how many migrations to revert, at least 1
}

// runMigrate is the subcommand migrate: "up" applies every pending migration,
// "down [-steps N]" reverts the newest N, "version" prints the recorded version.
// It parses args before it reads its configuration through getenv, and returns the
// exit code: 0 success, 1 runtime failure, 2 usage error.
func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	call, code, ok := parseMigrate(args, stderr)
	if !ok {
		return code
	}

	cfg, err := LoadConfig(getenv)
	if err != nil {
		say(stderr, err.Error()+"\n")
		return exitFailure
	}
	if cfg.DatabaseURL.Reveal() == "" {
		say(stderr, "marigold migrate: "+envDatabaseURL+" is not set\n")
		return exitFailure
	}
	// The zero options leave the search path to the URL. The text of an error
	// of Open holds no part of the URL.
	db, err := store.Open(ctx, cfg.DatabaseURL.Reveal(), store.Options{})
	if err != nil {
		return migrateFailed(stderr, err)
	}
	// What the action did to the database is done and reported by then; a
	// pool that does not close cleanly changes neither.
	defer func() { _ = db.Close() }()

	m := store.NewMigrator(db)
	switch call.action {
	case migrateUp:
		applied, err := m.Up(ctx)
		return reportMigrations(stdout, stderr, "applied", applied, err)
	case migrateDown:
		reverted, err := m.Down(ctx, call.steps)
		return reportMigrations(stdout, stderr, "reverted", reverted, err)
	default:
		version, err := m.Version(ctx)
		if err != nil {
			return migrateFailed(stderr, err)
		}
		if _, err := fmt.Fprintf(stdout, "%d\n", version); err != nil {
			return migrateFailed(stderr, err)
		}
		return exitOK
	}
}

// parseMigrate parses the arguments of migrate: the action and, after it, the
// flags of that action. It reports whether migrate may go on. When it may not,
// what is wrong and the usage of migrate are on stderr and code is the exit code:
// 0 after -h, -help or --help, 2 after a usage error.
func parseMigrate(args []string, stderr io.Writer) (call migrateCall, code int, ok bool) {
	usageError := func(message string) (migrateCall, int, bool) {
		// The arguments are not echoed: they are whatever the caller typed.
		say(stderr, "marigold migrate: "+message+"\n"+migrateUsage())
		return migrateCall{}, exitUsage, false
	}

	// migrate defines no flag of its own: before the action only a request
	// for help is accepted.
	before := newMigrateFlagSet(stderr)
	if code, ok := parseMigrateFlags(before, args); !ok {
		return migrateCall{}, code, false
	}
	if before.NArg() == 0 {
		return usageError("missing action")
	}
	call = migrateCall{action: before.Arg(0), steps: 1}

	after := newMigrateFlagSet(stderr)
	switch call.action {
	case migrateUp, migrateVersion:
	case migrateDown:
		after.IntVar(&call.steps, "steps", call.steps, "how many applied migrations to revert")
	default:
		return usageError("unknown action")
	}
	if code, ok := parseMigrateFlags(after, before.Args()[1:]); !ok {
		return migrateCall{}, code, false
	}
	if after.NArg() > 0 {
		return usageError("unexpected argument")
	}
	if call.steps < 1 {
		return usageError("-steps must be at least 1")
	}
	return call, exitOK, true
}

// newMigrateFlagSet returns a flag set without flags that writes its messages,
// and the usage of migrate after them, to stderr.
func newMigrateFlagSet(stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { say(stderr, migrateUsage()) }
	return fs
}

// parseMigrateFlags parses args with fs and reports whether migrate may go on.
// When it may not, the flag package has written the usage of migrate to stderr,
// after its own message for a flag error, and code is the exit code.
func parseMigrateFlags(fs *flag.FlagSet, args []string) (code int, ok bool) {
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return exitOK, false
	case err != nil:
		return exitUsage, false
	}
	return exitOK, true
}

// migrateUsage returns the usage text of migrate: one line per action.
func migrateUsage() string {
	actions := [...]struct{ syntax, summary string }{
		{migrateUp, "apply every pending migration"},
		{migrateDown + " [-steps N]", "revert the newest N applied migrations; N is 1 when absent"},
		{migrateVersion, "print the version of the newest applied migration, 0 when none"},
	}
	text := []byte("usage: marigold migrate\n")
	for _, a := range actions {
		text = fmt.Appendf(text, "  %-17s %s\n", a.syntax, a.summary)
	}
	return string(text)
}

// reportMigrations writes one line "verb NNNN_name" to stdout for every version
// that Up or Down returned, in that order, and then the error of the call, if
// any, to stderr. It returns the exit code: 1 when the call failed or stdout
// could not be written, whatever the call did to the database.
func reportMigrations(stdout, stderr io.Writer, verb string, versions []int, callErr error) int {
	code := exitOK
	if err := writeMigrationLines(stdout, verb, versions); err != nil {
		code = migrateFailed(stderr, err)
	}
	if callErr != nil {
		code = migrateFailed(stderr, callErr)
	}
	return code
}

// writeMigrationLines writes the line of every version to stdout. The versions
// are those of embedded migrations, whose names the store knows.
func writeMigrationLines(stdout io.Writer, verb string, versions []int) error {
	if len(versions) == 0 {
		return nil
	}
	ms, err := store.Migrations()
	if err != nil {
		return err
	}
	for _, version := range versions {
		if version < 1 || version > len(ms) {
			return fmt.Errorf("migration %d is not embedded", version)
		}
		if _, err := fmt.Fprintf(stdout, "%s %04d_%s\n", verb, version, ms[version-1].Name); err != nil {
			return err
		}
	}
	return nil
}

// migrateFailed writes the line of a runtime failure to stderr and returns the
// exit code of one.
func migrateFailed(stderr io.Writer, err error) int {
	say(stderr, "marigold migrate: "+err.Error()+"\n")
	return exitFailure
}
