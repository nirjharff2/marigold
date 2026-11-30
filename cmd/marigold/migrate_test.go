package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The parts of the connection URL that the tests of an unreachable database
// make up. None of them may reach the output of migrate.
const (
	testMigrateUser     = "zz-user-7f3a"
	testMigratePassword = "k9Xq2LwZ7vTn"
	testMigrateDatabase = "zz-db-5e2b"
)

// The lines that migrate writes to stderr before its usage, and its prefix for
// a runtime failure.
const (
	testMigrateMissingAction = "marigold migrate: missing action\n"
	testMigrateUnknownAction = "marigold migrate: unknown action\n"
	testMigrateUnexpectedArg = "marigold migrate: unexpected argument\n"
	testMigrateStepsTooSmall = "marigold migrate: -steps must be at least 1\n"
	testMigrateNoDatabaseURL = "marigold migrate: MARIGOLD_DATABASE_URL is not set\n"
	testMigrateErrorPrefix   = "marigold migrate: "
)

// testMigrateUsage returns the usage text of migrate as the contract builds
// it: the line "usage: marigold migrate" and one line per action, each
// fmt.Sprintf("  %-17s %s\n", syntax, summary).
func testMigrateUsage() string {
	actions := []struct{ syntax, summary string }{
		{"up", "apply every pending migration"},
		{"down [-steps N]", "revert the newest N applied migrations; N is 1 when absent"},
		{"version", "print the version of the newest applied migration, 0 when none"},
	}
	var b strings.Builder
	b.WriteString("usage: marigold migrate\n")
	for _, a := range actions {
		fmt.Fprintf(&b, "  %-17s %s\n", a.syntax, a.summary)
	}
	return b.String()
}

// testMigrateArgs returns the arguments of run for migrate with args.
func testMigrateArgs(args ...string) []string {
	return append([]string{"migrate"}, args...)
}

// testMigrateEnv returns a getenv in which only MARIGOLD_DATABASE_URL is set.
func testMigrateEnv(databaseURL string) func(string) string {
	return testEnvMap(map[string]string{testVarDatabaseURL: databaseURL})
}

// testMigrateURL returns a MARIGOLD_DATABASE_URL whose search path is the
// private schema of db followed by public.
func testMigrateURL(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read the private schema: %v", err)
	}
	u, err := url.Parse(storetest.DSN(t))
	if err != nil {
		t.Fatalf("MARIGOLD_TEST_DSN is not a URL")
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	return u.String()
}

// testMigrateClosedPortURL returns a connection URL for a loopback port on
// which nothing listens. A refused connection on the loopback interface is not
// the network.
func testMigrateClosedPortURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a loopback port: %v", err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	if err := l.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	return "postgres://" + testMigrateUser + ":" + testMigratePassword + "@127.0.0.1:" + port + "/" + testMigrateDatabase +
		"?sslmode=disable&connect_timeout=5"
}

// testMigrateEmbedded returns the embedded migrations.
func testMigrateEmbedded(t *testing.T) []store.Migration {
	t.Helper()
	ms, err := store.Migrations()
	if err != nil {
		t.Fatalf("store.Migrations returned the error %v", err)
	}
	if len(ms) == 0 {
		t.Fatal("store.Migrations returned no migration")
	}
	return ms
}

// testMigrateLines returns the lines that migrate writes to stdout for the
// migrations ms in that order: "<verb> NNNN_name\n" each.
func testMigrateLines(verb string, ms []store.Migration) string {
	var b strings.Builder
	for _, m := range ms {
		fmt.Fprintf(&b, "%s %04d_%s\n", verb, m.Version, m.Name)
	}
	return b.String()
}

// testMigrateNewestFirst returns the newest n of ms, the newest first.
func testMigrateNewestFirst(ms []store.Migration, n int) []store.Migration {
	n = min(n, len(ms))
	newest := slices.Clone(ms[len(ms)-n:])
	slices.Reverse(newest)
	return newest
}

// testMigrateRecorded returns the recorded version of the private schema of
// db, asked of the store and not of the command.
func testMigrateRecorded(t *testing.T, db *sql.DB) int {
	t.Helper()
	v, err := store.NewMigrator(db).Version(t.Context())
	if err != nil {
		t.Fatalf("Migrator.Version on the private schema: %v", err)
	}
	return v
}

// testMigrateApply applies every embedded migration to the private schema of
// db through the store.
func testMigrateApply(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := store.NewMigrator(db).Up(t.Context()); err != nil {
		t.Fatalf("Migrator.Up on the private schema: %v", err)
	}
}

// testMigrateTables returns the names of the tables of the private schema of
// db, sorted.
func testMigrateTables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		"SELECT tablename::text FROM pg_catalog.pg_tables WHERE schemaname = current_schema() ORDER BY tablename")
	if err != nil {
		t.Fatalf("list the tables of the private schema: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan a table name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list the tables of the private schema: %v", err)
	}
	return names
}

// testMigrateCheck asserts the exit code and both streams of one run.
func testMigrateCheck(t *testing.T, what string, res testResult, code int, stdout, stderr string) {
	t.Helper()
	if res.code != code {
		t.Errorf("%s returned %d, want %d; stderr: %q", what, res.code, code, res.stderr)
	}
	if res.stdout != stdout {
		t.Errorf("%s wrote %q to stdout, want %q", what, res.stdout, stdout)
	}
	if res.stderr != stderr {
		t.Errorf("%s wrote %q to stderr, want %q", what, res.stderr, stderr)
	}
}

// testMigrateWithoutEnvironment runs migrate with args under an empty
// environment, under one that answers every name with an unusable text and
// under one that counts its questions. It asserts that the three runs agree,
// that no value of the environment is written and that getenv is never
// consulted, and returns the result.
func testMigrateWithoutEnvironment(t *testing.T, args ...string) testResult {
	t.Helper()
	quiet := testRun(t, testEnvEmpty, testMigrateArgs(args...)...)
	noisy := testRun(t, testEnvConst("zz-invalid"), testMigrateArgs(args...)...)
	if noisy != quiet {
		t.Errorf("migrate %q depends on the environment:\n  empty:    %+v\n  unusable: %+v", args, quiet, noisy)
	}
	if strings.Contains(noisy.stdout+noisy.stderr, "zz-invalid") {
		t.Errorf("migrate %q wrote a value of the environment: stdout %q, stderr %q", args, noisy.stdout, noisy.stderr)
	}
	var asked []string
	counting := func(name string) string {
		asked = append(asked, name)
		return ""
	}
	counted := testRun(t, counting, testMigrateArgs(args...)...)
	if counted != quiet {
		t.Errorf("migrate %q depends on the environment:\n  empty:    %+v\n  counting: %+v", args, quiet, counted)
	}
	if len(asked) != 0 {
		t.Errorf("migrate %q consulted getenv for %q, want no question before its arguments are accepted", args, asked)
	}
	return quiet
}

// AC-01-28: the usage text of migrate is the four lines of the contract, byte
// for byte.
func TestMigrateUsageIsTheTextOfTheContract(t *testing.T) {
	const want = "usage: marigold migrate\n" +
		"  up                apply every pending migration\n" +
		"  down [-steps N]   revert the newest N applied migrations; N is 1 when absent\n" +
		"  version           print the version of the newest applied migration, 0 when none\n"
	if got := testMigrateUsage(); got != want {
		t.Fatalf("test error: the usage built from the format of the contract is\n%q\nand its literal is\n%q", got, want)
	}
	res := testRun(t, testEnvEmpty, "migrate", "-h")
	testMigrateCheck(t, "migrate -h", res, 0, "", want)
}

// AC-01-28: migrate answers -h, -help and --help, first or after an action,
// with its usage on stderr, nothing on stdout and 0, under any environment.
func TestMigrateHelpFlagWritesItsUsageAndReturns0(t *testing.T) {
	usage := testMigrateUsage()
	for _, action := range []string{"", "up", "down", "version"} {
		for _, flag := range []string{"-h", "-help", "--help"} {
			args := []string{flag}
			if action != "" {
				args = []string{action, flag}
			}
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				res := testMigrateWithoutEnvironment(t, args...)
				testMigrateCheck(t, fmt.Sprintf("migrate %q", args), res, 0, "", usage)
			})
		}
	}
}

// AC-01-28: a missing action, an unknown action, a surplus argument and a
// -steps below 1 each write their message and the usage of migrate to stderr,
// nothing to stdout, and return 2, under any environment and without a
// database. An unknown action is not written.
func TestMigrateRejectsAUsageErrorWithItsMessageItsUsageAnd2(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		message string
		absent  string // must not occur in stderr; "" when the usage holds it
	}{
		{"no action", nil, testMigrateMissingAction, ""},

		{"an action that does not exist", []string{"sideways"}, testMigrateUnknownAction, "sideways"},
		{"up in upper case", []string{"UP"}, testMigrateUnknownAction, "UP"},
		{"version capitalised", []string{"Version"}, testMigrateUnknownAction, "Version"},
		{"down capitalised", []string{"Down"}, testMigrateUnknownAction, "Down"},
		{"the empty string", []string{""}, testMigrateUnknownAction, ""},
		{"up with a trailing space", []string{"up "}, testMigrateUnknownAction, ""},
		{"up with a leading space", []string{" up"}, testMigrateUnknownAction, ""},
		{"the name of the subcommand", []string{"migrate"}, testMigrateUnknownAction, ""},
		{"a text no phase knows", []string{"zz-loud-7f3a"}, testMigrateUnknownAction, "zz-loud-7f3a"},

		{"up with an argument", []string{"up", "extra"}, testMigrateUnexpectedArg, "extra"},
		{"version with an argument", []string{"version", "extra"}, testMigrateUnexpectedArg, "extra"},
		{"down with an argument", []string{"down", "extra"}, testMigrateUnexpectedArg, "extra"},
		{"down with steps and an argument", []string{"down", "-steps", "2", "extra"}, testMigrateUnexpectedArg, "extra"},
		{"down with steps in one word and an argument", []string{"down", "-steps=2", "extra"}, testMigrateUnexpectedArg, "extra"},
		{"up with a second action", []string{"up", "down"}, testMigrateUnexpectedArg, ""},
		{"version with a number", []string{"version", "zz-7f3a"}, testMigrateUnexpectedArg, "zz-7f3a"},

		{"zero steps", []string{"down", "-steps", "0"}, testMigrateStepsTooSmall, ""},
		{"minus one steps", []string{"down", "-steps", "-1"}, testMigrateStepsTooSmall, ""},
		{"minus five steps in one word", []string{"down", "-steps=-5"}, testMigrateStepsTooSmall, ""},
		{"zero steps in one word", []string{"down", "-steps=0"}, testMigrateStepsTooSmall, ""},
		{"zero steps with two hyphens", []string{"down", "--steps", "0"}, testMigrateStepsTooSmall, ""},
	}
	usage := testMigrateUsage()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := testMigrateWithoutEnvironment(t, tc.args...)
			testMigrateCheck(t, fmt.Sprintf("migrate %q", tc.args), res, 2, "", tc.message+usage)
			if tc.absent != "" && strings.Contains(res.stderr, tc.absent) {
				t.Errorf("migrate %q echoed its argument on stderr: %q", tc.args, res.stderr)
			}
		})
	}
}

// AC-01-28: an undefined flag and a malformed flag value return 2; stderr
// holds the message of the flag package and ends with the usage of migrate;
// nothing is written to stdout. migrate defines no flag before its action, up
// and version define none, and down defines only -steps.
func TestMigrateRejectsAFlagErrorWithTheFlagPackagesMessage(t *testing.T) {
	tests := [][]string{
		{"-bogus"},
		{"--bogus"},
		{"-steps", "2", "down"},
		{"-steps=2", "down"},
		{"up", "-bogus"},
		{"up", "-steps", "1"},
		{"up", "-steps=1"},
		{"version", "-x"},
		{"version", "-steps", "1"},
		{"down", "-bogus"},
		{"down", "-steps", "x"},
		{"down", "-steps=x"},
		{"down", "-steps", "1.5"},
		{"down", "-steps", ""},
		{"down", "-steps"},
	}
	usage := testMigrateUsage()
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			res := testMigrateWithoutEnvironment(t, args...)
			if res.code != 2 {
				t.Errorf("migrate %q returned %d, want 2", args, res.code)
			}
			if res.stdout != "" {
				t.Errorf("migrate %q wrote %q to stdout, want nothing", args, res.stdout)
			}
			message, ok := strings.CutSuffix(res.stderr, usage)
			if !ok {
				t.Fatalf("migrate %q wrote %q to stderr, want it to end with the usage of migrate", args, res.stderr)
			}
			// The wording belongs to the flag package; only its presence on
			// lines of its own before the usage is fixed.
			if message == "" || !strings.HasSuffix(message, "\n") {
				t.Errorf("migrate %q wrote %q before the usage, want the flag package's message on its own line", args, message)
			}
		})
	}
}

// AC-01-28: the usage of marigold lists migrate, once, between help and
// version, with its summary in the format of every command line, and migrate
// is selected by its exact name only.
func TestMigrateIsListedInTheUsageOfMarigold(t *testing.T) {
	usage := testUsage(t)
	names := testUsageCommands(t, usage)
	n := 0
	for _, name := range names {
		if name == "migrate" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the usage of marigold lists migrate %d times, want once; names: %q", n, names)
	}
	const line = "  migrate    apply, revert or report the database migrations\n"
	if formatted := fmt.Sprintf("  %-10s %s\n", "migrate", "apply, revert or report the database migrations"); formatted != line {
		t.Fatalf("test error: the command line built from the format of the contract is %q, its literal %q", formatted, line)
	}
	if !strings.Contains(usage, "\n"+line) {
		t.Errorf("the usage of marigold lacks the line %q:\n%s", line, usage)
	}
	help, migrate, version := slices.Index(names, "help"), slices.Index(names, "migrate"), slices.Index(names, "version")
	if help < 0 || version < 0 {
		t.Errorf("the usage of marigold no longer lists help and version; names: %q", names)
	} else if !(help < migrate && migrate < version) {
		t.Errorf("the usage of marigold lists its commands as %q, want migrate after help and before version", names)
	}

	for _, other := range []string{"Migrate", "MIGRATE", "migrate ", " migrate"} {
		res := testRun(t, testEnvEmpty, other, "version")
		testMigrateCheck(t, fmt.Sprintf("run(%q version)", other), res, 2, "", "marigold: unknown subcommand\n"+usage)
	}
}

// AC-01-29: for an invalid environment migrate returns 1 with exactly the text
// of the LoadConfig error and a newline on stderr and nothing on stdout,
// whatever the action; it opens no database.
func TestMigrateReturns1WithTheTextOfTheLoadConfigError(t *testing.T) {
	environments := []struct {
		name string
		vars map[string]string
	}{
		{"an invalid log level", map[string]string{testVarLogLevel: "zz-loud-7f3a"}},
		{"an invalid log level next to a database URL", map[string]string{
			testVarLogLevel:    "zz-loud-7f3a",
			testVarDatabaseURL: "postgres://" + testMigrateUser + ":" + testMigratePassword + "@127.0.0.1:1/" + testMigrateDatabase + "?sslmode=disable&connect_timeout=5",
		}},
		{"a database URL of another scheme", map[string]string{
			testVarDatabaseURL: "mysql://" + testMigrateUser + ":" + testMigratePassword + "@127.0.0.1/" + testMigrateDatabase,
		}},
		{"two invalid variables", map[string]string{testVarLogLevel: "zz-loud-7f3a", testVarLogFormat: "qq-loud-91c4"}},
	}
	actions := [][]string{{"up"}, {"down"}, {"down", "-steps", "3"}, {"version"}}
	for _, env := range environments {
		getenv := testEnvMap(env.vars)
		_, configErr := LoadConfig(getenv)
		if configErr == nil {
			t.Fatalf("test error: LoadConfig accepts the environment %q", env.name)
		}
		for _, args := range actions {
			t.Run(env.name+": "+strings.Join(args, " "), func(t *testing.T) {
				res := testRun(t, getenv, testMigrateArgs(args...)...)
				testMigrateCheck(t, fmt.Sprintf("migrate %q", args), res, 1, "", configErr.Error()+"\n")
				for _, secret := range []string{"zz-loud-7f3a", "qq-loud-91c4", testMigrateUser, testMigratePassword, testMigrateDatabase} {
					if strings.Contains(res.stdout+res.stderr, secret) {
						t.Errorf("migrate %q wrote %q, a value of the environment: %q", args, secret, res.stderr)
					}
				}
			})
		}
	}
}

// AC-01-29: when MARIGOLD_DATABASE_URL is empty, migrate returns 1 with the
// line "marigold migrate: MARIGOLD_DATABASE_URL is not set" on stderr and
// nothing on stdout. It reads the variable through getenv only: a URL in the
// environment of the process does not count.
func TestMigrateReturns1WhenTheDatabaseURLIsNotSet(t *testing.T) {
	// Not parallel: the process environment holds a URL while this test runs.
	t.Setenv(testVarDatabaseURL,
		"postgres://"+testMigrateUser+":"+testMigratePassword+"@127.0.0.1:1/"+testMigrateDatabase+"?sslmode=disable&connect_timeout=5")

	environments := []struct {
		name   string
		getenv func(string) string
	}{
		{"an empty environment", testEnvEmpty},
		{"other variables set", testEnvMap(map[string]string{testVarLogLevel: "debug", testVarAddr: "127.0.0.1:0", testVarBlobDir: "blobs"})},
	}
	actions := [][]string{{"up"}, {"down"}, {"down", "-steps=2"}, {"version"}}
	for _, env := range environments {
		for _, args := range actions {
			t.Run(env.name+": "+strings.Join(args, " "), func(t *testing.T) {
				res := testRun(t, env.getenv, testMigrateArgs(args...)...)
				testMigrateCheck(t, fmt.Sprintf("migrate %q", args), res, 1, "", testMigrateNoDatabaseURL)
			})
		}
	}
}

// AC-01-29: a stderr that cannot be written changes no return value of
// migrate: the usage errors still return 2, its help 0 and a missing database
// URL 1, and nothing leaks to stdout.
func TestMigrateReturnValueSurvivesAFailingStderr(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"no action", nil, 2},
		{"help", []string{"-h"}, 0},
		{"help of an action", []string{"down", "--help"}, 0},
		{"an unknown action", []string{"sideways"}, 2},
		{"a surplus argument", []string{"up", "extra"}, 2},
		{"too few steps", []string{"down", "-steps", "0"}, 2},
		{"an undefined flag", []string{"up", "-bogus"}, 2},
		{"up without a database URL", []string{"up"}, 1},
		{"down without a database URL", []string{"down"}, 1},
		{"version without a database URL", []string{"version"}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout bytes.Buffer
			code := run(t.Context(), testMigrateArgs(tc.args...), &stdout, testBrokenWriter{}, testEnvEmpty)
			if code != tc.code {
				t.Errorf("migrate %q with a failing stderr returned %d, want %d", tc.args, code, tc.code)
			}
			if stdout.Len() != 0 {
				t.Errorf("migrate %q with a failing stderr wrote %q to stdout, want nothing", tc.args, stdout.String())
			}
		})
	}
}

// AC-01-9: against an empty database, "migrate up" returns 0 and "migrate
// version" then prints store.LatestVersion(), which is what the store itself
// records for the schema.
func TestMigrateUpThenVersionPrintsTheLatestVersion(t *testing.T) {
	db := storetest.EmptyDB(t)
	getenv := testMigrateEnv(testMigrateURL(t, db))

	if res := testRun(t, getenv, "migrate", "version"); res.code != 0 || res.stdout != "0\n" || res.stderr != "" {
		t.Errorf("migrate version on an empty schema returned %d with the stdout %q and the stderr %q, want 0, %q and nothing", res.code, res.stdout, res.stderr, "0\n")
	}

	up := testRun(t, getenv, "migrate", "up")
	if up.code != 0 {
		t.Fatalf("migrate up returned %d, want 0; stderr: %q", up.code, up.stderr)
	}

	version := testRun(t, getenv, "migrate", "version")
	testMigrateCheck(t, "migrate version after migrate up", version, 0, fmt.Sprintf("%d\n", store.LatestVersion()), "")
	if got := testMigrateRecorded(t, db); got != store.LatestVersion() {
		t.Errorf("the store records the version %d for the schema, want store.LatestVersion(), %d", got, store.LatestVersion())
	}
	tables := testMigrateTables(t, db)
	for _, table := range []string{"users", "projects", "project_members", "schema_migrations"} {
		if !slices.Contains(tables, table) {
			t.Errorf("after migrate up the private schema holds the tables %q, want %s among them", tables, table)
		}
	}
}

// AC-01-9: with an unreachable database up, down and version return 1, write
// nothing to stdout and one line that begins with "marigold migrate: " to
// stderr: the text of the error of store.Open. The output contains no part of
// the password of the URL, nor its user, nor its database name.
func TestMigrateReturns1WithoutThePasswordWhenTheDatabaseIsUnreachable(t *testing.T) {
	databaseURL := testMigrateClosedPortURL(t)
	getenv := testMigrateEnv(databaseURL)

	// The text is constant for a kind of failure, so store.Open gives the
	// line that migrate must write.
	pool, openErr := store.Open(t.Context(), databaseURL, store.Options{})
	if openErr == nil {
		_ = pool.Close() // nothing may listen there; the failure below reports it
		t.Fatal("test error: store.Open reached a database on a port on which nothing listens")
	}
	want := testMigrateErrorPrefix + openErr.Error() + "\n"

	for _, args := range [][]string{{"up"}, {"down"}, {"version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			res := testRun(t, getenv, testMigrateArgs(args...)...)
			if res.code != 1 {
				t.Errorf("migrate %q returned %d, want 1", args, res.code)
			}
			if res.stdout != "" {
				t.Errorf("migrate %q wrote %q to stdout, want nothing", args, res.stdout)
			}
			if !strings.HasPrefix(res.stderr, testMigrateErrorPrefix) {
				t.Errorf("migrate %q wrote %q to stderr, want it to begin with %q", args, res.stderr, testMigrateErrorPrefix)
			}
			if res.stderr != want {
				t.Errorf("migrate %q wrote %q to stderr, want %q: the prefix, the text of the error of store.Open and a newline", args, res.stderr, want)
			}

			output := res.stdout + res.stderr
			for _, part := range []string{testMigratePassword, testMigrateUser, testMigrateDatabase} {
				if strings.Contains(output, part) {
					t.Errorf("the output of migrate %q contains %q, a part of the database URL: %q", args, part, output)
				}
			}
			for i := 0; i+6 <= len(testMigratePassword); i++ {
				if piece := testMigratePassword[i : i+6]; strings.Contains(output, piece) {
					t.Errorf("the output of migrate %q contains %q, six consecutive bytes of the password: %q", args, piece, output)
				}
			}
		})
	}
}

// AC-01-29: "migrate up" prints one line "applied NNNN_name" per migration it
// applied, in ascending order, and nothing to stderr; a second "migrate up"
// writes nothing at all. Both return 0.
func TestMigrateUpPrintsOneLinePerAppliedMigrationAndNothingTheSecondTime(t *testing.T) {
	db := storetest.EmptyDB(t)
	getenv := testMigrateEnv(testMigrateURL(t, db))
	ms := testMigrateEmbedded(t)

	first := testRun(t, getenv, "migrate", "up")
	testMigrateCheck(t, "migrate up on an empty schema", first, 0, testMigrateLines("applied", ms), "")
	if got := testMigrateRecorded(t, db); got != len(ms) {
		t.Errorf("the store records the version %d after migrate up, want %d", got, len(ms))
	}

	second := testRun(t, getenv, "migrate", "up")
	testMigrateCheck(t, "a second migrate up", second, 0, "", "")
	if got := testMigrateRecorded(t, db); got != len(ms) {
		t.Errorf("the store records the version %d after a second migrate up, want %d", got, len(ms))
	}
}

// AC-01-29: "migrate down" reverts one migration and prints its line "reverted
// NNNN_name"; "migrate down -steps N" prints one line per migration it
// reverted, in descending order, and lowers the version that "migrate version"
// prints; with nothing applied, down writes nothing at all. All return 0.
func TestMigrateDownPrintsOneLinePerRevertedMigrationAndLowersTheVersion(t *testing.T) {
	db := storetest.EmptyDB(t)
	getenv := testMigrateEnv(testMigrateURL(t, db))
	ms := testMigrateEmbedded(t)
	latest := len(ms)
	testMigrateApply(t, db)

	down := testRun(t, getenv, "migrate", "down")
	testMigrateCheck(t, "migrate down", down, 0, testMigrateLines("reverted", testMigrateNewestFirst(ms, 1)), "")
	version := testRun(t, getenv, "migrate", "version")
	testMigrateCheck(t, "migrate version after migrate down", version, 0, fmt.Sprintf("%d\n", latest-1), "")
	if got := testMigrateRecorded(t, db); got != latest-1 {
		t.Errorf("the store records the version %d after migrate down, want %d", got, latest-1)
	}

	rest := testRun(t, getenv, "migrate", "down", "-steps", "100")
	testMigrateCheck(t, "migrate down -steps 100", rest, 0, testMigrateLines("reverted", testMigrateNewestFirst(ms[:latest-1], 100)), "")
	version = testRun(t, getenv, "migrate", "version")
	testMigrateCheck(t, "migrate version after everything was reverted", version, 0, "0\n", "")
	if got := testMigrateRecorded(t, db); got != 0 {
		t.Errorf("the store records the version %d after everything was reverted, want 0", got)
	}
	tables := testMigrateTables(t, db)
	for _, table := range []string{"users", "projects", "project_members"} {
		if slices.Contains(tables, table) {
			t.Errorf("the table %s exists in the private schema after everything was reverted", table)
		}
	}

	for _, args := range [][]string{{"down"}, {"down", "-steps", "3"}} {
		none := testRun(t, getenv, testMigrateArgs(args...)...)
		testMigrateCheck(t, fmt.Sprintf("migrate %q with nothing applied", args), none, 0, "", "")
	}
}

// AC-01-29: -steps 2 and -steps=2 are the same: each reverts the newest two
// applied migrations, or all of them when fewer are applied.
func TestMigrateDownAcceptsBothSpellingsOfSteps(t *testing.T) {
	ms := testMigrateEmbedded(t)
	want := testMigrateLines("reverted", testMigrateNewestFirst(ms, 2))
	left := len(ms) - min(2, len(ms))
	for _, args := range [][]string{{"down", "-steps", "2"}, {"down", "-steps=2"}, {"down", "--steps", "2"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			db := storetest.EmptyDB(t)
			getenv := testMigrateEnv(testMigrateURL(t, db))
			testMigrateApply(t, db)

			res := testRun(t, getenv, testMigrateArgs(args...)...)
			testMigrateCheck(t, fmt.Sprintf("migrate %q", args), res, 0, want, "")
			if got := testMigrateRecorded(t, db); got != left {
				t.Errorf("the store records the version %d after migrate %q, want %d", got, args, left)
			}
		})
	}
}

// AC-01-29: on a schema where nothing is applied, "migrate version" prints 0
// and changes nothing in the database.
func TestMigrateVersionChangesNothingInTheDatabase(t *testing.T) {
	db := storetest.EmptyDB(t)
	getenv := testMigrateEnv(testMigrateURL(t, db))

	for range 2 {
		res := testRun(t, getenv, "migrate", "version")
		testMigrateCheck(t, "migrate version on an empty schema", res, 0, "0\n", "")
	}
	if tables := testMigrateTables(t, db); len(tables) != 0 {
		t.Errorf("after migrate version the private schema holds the tables %q, want none", tables)
	}
}

// AC-01-29: when a write to stdout fails, migrate returns 1, and what it has
// done to the database stays.
func TestMigrateReturns1WhenStdoutCannotBeWritten(t *testing.T) {
	ms := testMigrateEmbedded(t)

	t.Run("version", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		getenv := testMigrateEnv(testMigrateURL(t, db))
		var stderr bytes.Buffer
		code := run(t.Context(), []string{"migrate", "version"}, testBrokenWriter{}, &stderr, getenv)
		if code != 1 {
			t.Errorf("migrate version with a failing stdout returned %d, want 1; stderr: %q", code, stderr.String())
		}
	})

	t.Run("version when stderr fails too", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		getenv := testMigrateEnv(testMigrateURL(t, db))
		code := run(t.Context(), []string{"migrate", "version"}, testBrokenWriter{}, testBrokenWriter{}, getenv)
		if code != 1 {
			t.Errorf("migrate version with a failing stdout and a failing stderr returned %d, want 1", code)
		}
	})

	t.Run("up", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		getenv := testMigrateEnv(testMigrateURL(t, db))
		var stderr bytes.Buffer
		code := run(t.Context(), []string{"migrate", "up"}, testBrokenWriter{}, &stderr, getenv)
		if code != 1 {
			t.Errorf("migrate up with a failing stdout returned %d, want 1; stderr: %q", code, stderr.String())
		}
		if got := testMigrateRecorded(t, db); got != len(ms) {
			t.Errorf("the store records the version %d after migrate up with a failing stdout, want %d: what was applied stays", got, len(ms))
		}
	})

	t.Run("down", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		getenv := testMigrateEnv(testMigrateURL(t, db))
		testMigrateApply(t, db)
		var stderr bytes.Buffer
		code := run(t.Context(), []string{"migrate", "down"}, testBrokenWriter{}, &stderr, getenv)
		if code != 1 {
			t.Errorf("migrate down with a failing stdout returned %d, want 1; stderr: %q", code, stderr.String())
		}
		if got := testMigrateRecorded(t, db); got != len(ms)-1 {
			t.Errorf("the store records the version %d after migrate down with a failing stdout, want %d: what was reverted stays", got, len(ms)-1)
		}
	})
}

// AC-01-29: a migration that fails gives 1 with nothing on stdout and the
// error after "marigold migrate: " on stderr, and the recorded version stays:
// "migrate version" still prints 0.
func TestMigrateReportsAFailingMigrationOnStderrAndReturns1(t *testing.T) {
	db := storetest.EmptyDB(t)
	getenv := testMigrateEnv(testMigrateURL(t, db))
	// Migration 1 cannot create a table that the private schema already has.
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE users (id int)"); err != nil {
		t.Fatalf("create a table named users in the private schema: %v", err)
	}

	up := testRun(t, getenv, "migrate", "up")
	if up.code != 1 {
		t.Errorf("migrate up with a failing migration returned %d, want 1", up.code)
	}
	if up.stdout != "" {
		t.Errorf("migrate up with a failing first migration wrote %q to stdout, want nothing", up.stdout)
	}
	if !strings.HasPrefix(up.stderr, testMigrateErrorPrefix) || !strings.HasSuffix(up.stderr, "\n") || len(up.stderr) <= len(testMigrateErrorPrefix)+1 {
		t.Errorf("migrate up with a failing migration wrote %q to stderr, want %q, the text of the error and a newline", up.stderr, testMigrateErrorPrefix)
	}

	version := testRun(t, getenv, "migrate", "version")
	testMigrateCheck(t, "migrate version after the failed migrate up", version, 0, "0\n", "")
	if got := testMigrateRecorded(t, db); got != 0 {
		t.Errorf("the store records the version %d after the failed migrate up, want 0", got)
	}
	tables := testMigrateTables(t, db)
	for _, table := range []string{"projects", "project_members"} {
		if slices.Contains(tables, table) {
			t.Errorf("the table %s exists although the migration that creates it failed", table)
		}
	}
}

// AC-01-29: migrate uses the context it is given for every database call: with
// a context that has ended it returns 1 with its error after "marigold
// migrate: " on stderr and does nothing to the database.
func TestMigrateUsesTheContextItIsGiven(t *testing.T) {
	db := storetest.EmptyDB(t)
	getenv := testMigrateEnv(testMigrateURL(t, db))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for _, args := range [][]string{{"up"}, {"down"}, {"version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(ctx, testMigrateArgs(args...), &stdout, &stderr, getenv)
			if code != 1 {
				t.Errorf("migrate %q with a cancelled context returned %d, want 1", args, code)
			}
			if stdout.Len() != 0 {
				t.Errorf("migrate %q with a cancelled context wrote %q to stdout, want nothing", args, stdout.String())
			}
			if !strings.HasPrefix(stderr.String(), testMigrateErrorPrefix) {
				t.Errorf("migrate %q with a cancelled context wrote %q to stderr, want it to begin with %q", args, stderr.String(), testMigrateErrorPrefix)
			}
		})
	}
	if tables := testMigrateTables(t, db); len(tables) != 0 {
		t.Errorf("migrate with a cancelled context left the tables %q in the private schema, want none", tables)
	}
}
