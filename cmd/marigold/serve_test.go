package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"uuid"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The usage text of serve and of marigold after this phase, byte for byte,
// and the lines serve writes to stderr itself.
const (
	testServeUsageText = "usage: marigold serve\n" +
		"  -all              also run a job worker and the outbox relay in this process\n"

	testServeMarigoldUsage = "usage: marigold <command> [arguments]\n" +
		"\n" +
		"commands:\n" +
		"  help       show this text\n" +
		"  migrate    apply, revert or report the database migrations\n" +
		"  serve      run the HTTP server; with -all also the worker and the relay\n" +
		"  version    print the module version and the Go version\n" +
		"  worker     run the job worker and the outbox relay\n"

	testServeUnexpectedArg = "marigold serve: unexpected argument\n"
	testServeNoDatabaseURL = "marigold serve: MARIGOLD_DATABASE_URL is not set\n"
	testServeStaleSchema   = "marigold serve: the database schema is not up to date: run \"marigold migrate up\"\n"
	testServeErrorPrefix   = "marigold serve: "

	// testServeContact is an invented contact: nobody is behind it.
	testServeContact = "guest-7f3a@example.com"
)

// testServeArgs returns the arguments of run for serve with args.
func testServeArgs(args ...string) []string {
	return append([]string{"serve"}, args...)
}

// testServeWithoutEnvironment runs serve with args under an empty
// environment, under one that answers every name with an unusable text and
// under one that counts its questions. It asserts that the three runs agree,
// that no value of the environment is written and that getenv is never
// consulted, and returns the result.
func testServeWithoutEnvironment(t *testing.T, args ...string) testResult {
	t.Helper()
	quiet := testRun(t, testEnvEmpty, testServeArgs(args...)...)
	noisy := testRun(t, testEnvConst("zz-invalid"), testServeArgs(args...)...)
	if noisy != quiet {
		t.Errorf("serve %q depends on the environment:\n  empty:    %+v\n  unusable: %+v", args, quiet, noisy)
	}
	if strings.Contains(noisy.stdout+noisy.stderr, "zz-invalid") {
		t.Errorf("serve %q wrote a value of the environment: stdout %q, stderr %q", args, noisy.stdout, noisy.stderr)
	}
	var asked []string
	counting := func(name string) string {
		asked = append(asked, name)
		return ""
	}
	counted := testRun(t, counting, testServeArgs(args...)...)
	if counted != quiet {
		t.Errorf("serve %q depends on the environment:\n  empty:    %+v\n  counting: %+v", args, quiet, counted)
	}
	if len(asked) != 0 {
		t.Errorf("serve %q consulted getenv for %q, want no question before its arguments are accepted", args, asked)
	}
	return quiet
}

// testServeCheck asserts the exit code and both streams of one run.
func testServeCheck(t *testing.T, what string, res testResult, code int, stderr string) {
	t.Helper()
	if res.code != code {
		t.Errorf("%s returned %d, want %d; stderr: %q", what, res.code, code, res.stderr)
	}
	if res.stdout != "" {
		t.Errorf("%s wrote %q to stdout, want nothing: serve never writes to stdout", what, res.stdout)
	}
	if res.stderr != stderr {
		t.Errorf("%s wrote %q to stderr, want %q", what, res.stderr, stderr)
	}
}

// testServeEnv returns a getenv with the database URL of db, a free loopback
// port as address, the JSON log format and the variables of extra.
func testServeEnv(t *testing.T, db *sql.DB, extra map[string]string) func(string) string {
	t.Helper()
	vars := map[string]string{
		testVarDatabaseURL: testMigrateURL(t, db),
		testVarAddr:        "127.0.0.1:0",
		testVarLogFormat:   "json",
	}
	for name, value := range extra {
		vars[name] = value
	}
	return testEnvMap(vars)
}

// testServeStart calls run for serve with args in a goroutine, with a
// context the test can cancel. The goroutine is joined when the test ends.
func testServeStart(t *testing.T, getenv func(string) string, args ...string) *testWorkerRunning {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r := &testWorkerRunning{cancel: cancel, done: make(chan int, 1)}
	go func() { r.done <- run(ctx, testServeArgs(args...), &r.stdout, &r.stderr, getenv) }()
	t.Cleanup(func() {
		cancel()
		r.join()
	})
	return r
}

// testServeLines decodes the lines of stderr that are JSON objects: the log
// records. A line serve writes itself is not one and is left out.
func testServeLines(text string) []map[string]any {
	var out []map[string]any
	for line := range strings.Lines(text) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m, jsontext.AllowDuplicateNames(true)); err == nil {
			out = append(out, m)
		}
	}
	return out
}

// testServeAddr waits for the record "http server started" on stderr and
// returns its addr.
func testServeAddr(t *testing.T, r *testWorkerRunning) string {
	t.Helper()
	var addr string
	testWorkerPoll(t, r, "the record \"http server started\"", func() bool {
		lines := testServeLines(r.stderr.String())
		for _, i := range testWorkerRecords(lines, "http server started") {
			addr, _ = lines[i]["addr"].(string)
		}
		return addr != ""
	})
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || port == "0" {
		t.Fatalf("the record \"http server started\" has the addr %q, want 127.0.0.1 and the real port", addr)
	}
	return addr
}

// testServeClient returns an HTTP client of its own that opens one
// connection per request.
func testServeClient(t *testing.T) *http.Client {
	t.Helper()
	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: testWorkerBound}
}

// testServeRequest sends one request and returns the status, the headers and
// the body of the response.
func testServeRequest(t *testing.T, client *http.Client, method, url, body string) (int, http.Header, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, reader)
	if err != nil {
		t.Fatalf("build the request %s %s: %v", method, url, err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the response of %s %s: %v", method, url, err)
	}
	return resp.StatusCode, resp.Header, string(data)
}

// testServeCount returns the result of a count(*) statement.
func testServeCount(t *testing.T, db *sql.DB, statement string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), statement, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return n
}

// testServeFixedRecords asserts the records "serve started" and "serve
// stopped" of a run that returned 0: one of each, at INFO, with the service
// and the version, "serve started" with the attribute all and before "http
// server started", "serve stopped" after "http server stopped".
func testServeFixedRecords(t *testing.T, stderr string, all bool) {
	t.Helper()
	lines := testServeLines(stderr)
	if n := strings.Count(stderr, "\n"); n != len(lines) {
		t.Errorf("stderr has %d lines of which %d are log records, want log records only:\n%s", n, len(lines), stderr)
	}
	one := func(msg string) int {
		t.Helper()
		found := testWorkerRecords(lines, msg)
		if len(found) != 1 {
			t.Fatalf("stderr holds %d records %q, want exactly one:\n%s", len(found), msg, stderr)
		}
		return found[0]
	}
	started, stopped := one("serve started"), one("serve stopped")
	httpStarted, httpStopped := one("http server started"), one("http server stopped")
	if !(started < httpStarted && httpStarted < httpStopped && httpStopped < stopped) {
		t.Errorf("the records are at the lines: serve started %d, http server started %d, http server stopped %d, serve stopped %d; want that order",
			started+1, httpStarted+1, httpStopped+1, stopped+1)
	}
	first, last := lines[started], lines[stopped]
	if first["level"] != "INFO" || first["all"] != all {
		t.Errorf("the record \"serve started\" is %v, want level INFO and all = %v", first, all)
	}
	if last["level"] != "INFO" {
		t.Errorf("the record \"serve stopped\" has the level %v, want INFO", last["level"])
	}
	for _, rec := range []map[string]any{first, last} {
		if rec["service"] != "marigold" || rec["version"] != testModuleVersion() {
			t.Errorf("the record %v has service %v and version %v, want marigold and %q", rec["msg"], rec["service"], rec["version"], testModuleVersion())
		}
	}
}

// AC-03-21: the usage text of serve is the two lines of the contract, byte
// for byte, and "serve -h", "-help" and "--help" write it to stderr, nothing
// to stdout, and return 0, under any environment and without a database.
func TestServeHelpFlagWritesItsUsageAndReturns0(t *testing.T) {
	built := "usage: marigold serve\n" +
		fmt.Sprintf("  %-17s %s\n", "-all", "also run a job worker and the outbox relay in this process")
	if built != testServeUsageText {
		t.Fatalf("test error: the usage built from the format of the contract is\n%q\nand its literal is\n%q", built, testServeUsageText)
	}
	for _, args := range [][]string{{"-h"}, {"-help"}, {"--help"}, {"-all", "-h"}, {"-all=false", "--help"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			res := testServeWithoutEnvironment(t, args...)
			testServeCheck(t, fmt.Sprintf("serve %q", args), res, 0, testServeUsageText)
		})
	}
}

// AC-03-21: a positional argument writes "marigold serve: unexpected
// argument" and the usage of serve to stderr, nothing to stdout, and returns
// 2, under any environment and without a database.
func TestServeRejectsAPositionalArgumentWithItsUsageAnd2(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		absent string // must not occur in stderr
	}{
		{"a positional argument", []string{"extra"}, "extra"},
		{"a positional argument after the flag", []string{"-all", "zz-arg-7f3a"}, "zz-arg-7f3a"},
		{"a positional argument after the flag with a value", []string{"-all=true", "zz-arg-7f3a"}, "zz-arg-7f3a"},
		{"two positional arguments", []string{"one", "two"}, "one"},
		{"the value of the flag as a word of its own", []string{"-all", "true"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := testServeWithoutEnvironment(t, tc.args...)
			testServeCheck(t, fmt.Sprintf("serve %q", tc.args), res, 2, testServeUnexpectedArg+testServeUsageText)
			if tc.absent != "" && strings.Contains(res.stderr, tc.absent) {
				t.Errorf("serve %q echoed its argument on stderr: %q", tc.args, res.stderr)
			}
		})
	}
}

// AC-03-21: an undefined flag and a value -all cannot take return 2; stderr
// holds the message of the flag package and ends with the usage of serve;
// nothing is written to stdout.
func TestServeRejectsAFlagErrorWithTheFlagPackagesMessage(t *testing.T) {
	tests := [][]string{
		{"-bogus"},
		{"--bogus"},
		{"-all=zz"},
		{"--all=zz"},
		{"-all", "-bogus"},
		{"-id", "w1"},
		{"-queues", "agent"},
		{"-addr", "127.0.0.1:0"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			res := testServeWithoutEnvironment(t, args...)
			if res.code != 2 {
				t.Errorf("serve %q returned %d, want 2", args, res.code)
			}
			if res.stdout != "" {
				t.Errorf("serve %q wrote %q to stdout, want nothing", args, res.stdout)
			}
			message, ok := strings.CutSuffix(res.stderr, testServeUsageText)
			if !ok {
				t.Fatalf("serve %q wrote %q to stderr, want it to end with the usage of serve", args, res.stderr)
			}
			// The wording belongs to the flag package; only its presence on
			// lines of its own before the usage is fixed.
			if message == "" || !strings.HasSuffix(message, "\n") {
				t.Errorf("serve %q wrote %q before the usage, want the flag package's message on its own line", args, message)
			}
		})
	}
}

// AC-03-21: the usage of marigold after this phase is the text of the
// contract, byte for byte: it lists serve, once, between migrate and
// version. serve is selected by its exact name only.
func TestServeIsListedInTheUsageOfMarigold(t *testing.T) {
	usage := testUsage(t)
	if usage != testServeMarigoldUsage {
		t.Errorf("the usage of marigold is\n%q\nwant\n%q", usage, testServeMarigoldUsage)
	}
	names := testUsageCommands(t, usage)
	const line = "  serve      run the HTTP server; with -all also the worker and the relay\n"
	if formatted := fmt.Sprintf("  %-10s %s\n", "serve", "run the HTTP server; with -all also the worker and the relay"); formatted != line {
		t.Fatalf("test error: the command line built from the format of the contract is %q, its literal %q", formatted, line)
	}
	if strings.Count(usage, "\n"+line) != 1 {
		t.Errorf("the usage of marigold does not hold the line %q exactly once:\n%s", line, usage)
	}
	migrate, serve, version := slices.Index(names, "migrate"), slices.Index(names, "serve"), slices.Index(names, "version")
	if migrate < 0 || serve != migrate+1 || version != serve+1 {
		t.Errorf("the usage of marigold lists its commands as %q, want serve between migrate and version", names)
	}

	for _, other := range []string{"Serve", "SERVE", "serve ", " serve", "server", "-serve"} {
		res := testRun(t, testEnvEmpty, other, "-h")
		if res.code != 2 || res.stdout != "" || res.stderr != "marigold: unknown subcommand\n"+usage {
			t.Errorf("run(%q -h) returned %d with the stdout %q and the stderr %q, want 2, nothing and the unknown-subcommand error", other, res.code, res.stdout, res.stderr)
		}
	}
}

// AC-03-21: a stderr that cannot be written changes no return value of
// serve: its help still returns 0, its usage errors 2 and a missing database
// URL 1, and nothing leaks to stdout.
func TestServeReturnValueSurvivesAFailingStderr(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"help", []string{"-h"}, 0},
		{"a positional argument", []string{"extra"}, 2},
		{"an undefined flag", []string{"-bogus"}, 2},
		{"a value -all cannot take", []string{"-all=zz"}, 2},
		{"without a database URL", nil, 1},
		{"without a database URL, with -all", []string{"-all"}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout bytes.Buffer
			code := run(t.Context(), testServeArgs(tc.args...), &stdout, testBrokenWriter{}, testEnvEmpty)
			if code != tc.code {
				t.Errorf("serve %q with a failing stderr returned %d, want %d", tc.args, code, tc.code)
			}
			if stdout.Len() != 0 {
				t.Errorf("serve %q with a failing stderr wrote %q to stdout, want nothing", tc.args, stdout.String())
			}
		})
	}
}

// AC-03-21: for an invalid environment serve returns 1 with exactly the text
// of the LoadConfig error and a newline on stderr and nothing on stdout; it
// opens no database.
func TestServeReturns1WithTheTextOfTheLoadConfigError(t *testing.T) {
	environments := []struct {
		name string
		vars map[string]string
	}{
		{"an invalid log level", map[string]string{testVarLogLevel: "zz-loud-7f3a"}},
		{"an invalid log level next to a database URL", map[string]string{
			testVarLogLevel:    "zz-loud-7f3a",
			testVarDatabaseURL: "postgres://" + testMigrateUser + ":" + testMigratePassword + "@127.0.0.1:1/" + testMigrateDatabase + "?sslmode=disable&connect_timeout=5",
		}},
		{"an invalid address", map[string]string{testVarAddr: "zz-addr-7f3a"}},
		{"two invalid variables", map[string]string{testVarLogLevel: "zz-loud-7f3a", testVarLogFormat: "qq-loud-91c4"}},
	}
	for _, env := range environments {
		getenv := testEnvMap(env.vars)
		_, configErr := LoadConfig(getenv)
		if configErr == nil {
			t.Fatalf("test error: LoadConfig accepts the environment %q", env.name)
		}
		for _, args := range [][]string{nil, {"-all"}} {
			t.Run(env.name+": "+strings.Join(args, " "), func(t *testing.T) {
				res := testRun(t, getenv, testServeArgs(args...)...)
				testServeCheck(t, fmt.Sprintf("serve %q", args), res, 1, configErr.Error()+"\n")
				for _, secret := range []string{"zz-loud-7f3a", "qq-loud-91c4", "zz-addr-7f3a", testMigrateUser, testMigratePassword, testMigrateDatabase} {
					if strings.Contains(res.stdout+res.stderr, secret) {
						t.Errorf("serve %q wrote %q, a value of the environment: %q", args, secret, res.stderr)
					}
				}
			})
		}
	}
}

// AC-03-21: when MARIGOLD_DATABASE_URL is empty, serve returns 1 with the
// line "marigold serve: MARIGOLD_DATABASE_URL is not set" on stderr and
// nothing on stdout. It reads the variable through getenv only: a URL in the
// environment of the process does not count.
func TestServeReturns1WhenTheDatabaseURLIsNotSet(t *testing.T) {
	// Not parallel: the process environment holds a URL while this test runs.
	t.Setenv(testVarDatabaseURL,
		"postgres://"+testMigrateUser+":"+testMigratePassword+"@127.0.0.1:1/"+testMigrateDatabase+"?sslmode=disable&connect_timeout=5")

	environments := []struct {
		name   string
		getenv func(string) string
	}{
		{"an empty environment", testEnvEmpty},
		{"other variables set", testEnvMap(map[string]string{testVarLogLevel: "debug", testVarLogFormat: "json", testVarAddr: "127.0.0.1:0"})},
	}
	for _, env := range environments {
		for _, args := range [][]string{nil, {"-all"}, {"-all=true"}, {"-all=false"}} {
			t.Run(env.name+": "+strings.Join(args, " "), func(t *testing.T) {
				res := testRun(t, env.getenv, testServeArgs(args...)...)
				testServeCheck(t, fmt.Sprintf("serve %q", args), res, 1, testServeNoDatabaseURL)
			})
		}
	}
}

// AC-03-21: with an unreachable database serve returns 1, writes nothing to
// stdout and one line to stderr: "marigold serve: " and the text of the
// error of store.Open. The output contains no part of the credentials of the
// URL.
func TestServeReturns1WithoutThePasswordWhenTheDatabaseIsUnreachable(t *testing.T) {
	databaseURL := testMigrateClosedPortURL(t)
	getenv := testEnvMap(map[string]string{testVarDatabaseURL: databaseURL, testVarAddr: "127.0.0.1:0"})

	// The text is constant for a kind of failure, so store.Open gives the
	// line that serve must write.
	pool, openErr := store.Open(t.Context(), databaseURL, store.Options{})
	if openErr == nil {
		_ = pool.Close() // nothing may listen there; the failure below reports it
		t.Fatal("test error: store.Open reached a database on a port on which nothing listens")
	}

	for _, args := range [][]string{nil, {"-all"}} {
		res := testRun(t, getenv, testServeArgs(args...)...)
		if res.code != 1 {
			t.Errorf("serve %q returned %d, want 1", args, res.code)
		}
		if res.stdout != "" {
			t.Errorf("serve %q wrote %q to stdout, want nothing", args, res.stdout)
		}
		if !strings.HasPrefix(res.stderr, testServeErrorPrefix) {
			t.Errorf("serve %q wrote %q to stderr, want it to begin with %q", args, res.stderr, testServeErrorPrefix)
		}
		if want := testServeErrorPrefix + openErr.Error() + "\n"; res.stderr != want {
			t.Errorf("serve %q wrote %q to stderr, want %q: the prefix, the text of the error of store.Open and a newline", args, res.stderr, want)
		}
		output := res.stdout + res.stderr
		for _, part := range []string{testMigratePassword, testMigrateUser, testMigrateDatabase} {
			if strings.Contains(output, part) {
				t.Errorf("the output of serve contains %q, a part of the database URL: %q", part, output)
			}
		}
		for i := 0; i+6 <= len(testMigratePassword); i++ {
			if piece := testMigratePassword[i : i+6]; strings.Contains(output, piece) {
				t.Errorf("the output of serve contains %q, six consecutive bytes of the password: %q", piece, output)
			}
		}
	}
}

// AC-03-14: on a schema whose recorded version is below
// store.LatestVersion() serve returns 1 with the fixed line, listens on
// nothing, starts nothing and never migrates: no table is created.
func TestServeReturns1WhenTheSchemaIsNotUpToDate(t *testing.T) {
	t.Run("nothing applied", func(t *testing.T) {
		for _, args := range [][]string{nil, {"-all"}} {
			db := storetest.EmptyDB(t)
			res := testRun(t, testServeEnv(t, db, nil), testServeArgs(args...)...)
			testServeCheck(t, fmt.Sprintf("serve %q on an empty schema", args), res, 1, testServeStaleSchema)
			if tables := testMigrateTables(t, db); len(tables) != 0 {
				t.Errorf("serve %q left the tables %q in the schema, want none: it never migrates", args, tables)
			}
		}
	})

	t.Run("one migration behind", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		ms := testMigrateEmbedded(t)
		if len(ms) < 2 {
			t.Fatalf("store.Migrations returned %d migrations, want at least 2", len(ms))
		}
		if _, err := store.NewMigratorFrom(db, ms[:len(ms)-1]).Up(t.Context()); err != nil {
			t.Fatalf("apply every migration but the newest: %v", err)
		}
		before := testMigrateTables(t, db)

		res := testRun(t, testServeEnv(t, db, nil), "serve")
		testServeCheck(t, "serve on a schema one migration behind", res, 1, testServeStaleSchema)
		if after := testMigrateTables(t, db); !slices.Equal(after, before) {
			t.Errorf("serve changed the tables of the schema from %q to %q, want it to never migrate", before, after)
		}
		if got := testMigrateRecorded(t, db); got != len(ms)-1 {
			t.Errorf("the store records the version %d after serve, want %d as before", got, len(ms)-1)
		}
	})
}

// AC-03-14: serve uses the context it is given for every database call: with
// a context that has ended it returns 1 with its error after "marigold
// serve: " on stderr, nothing on stdout, and touches no job.
func TestServeUsesTheContextItIsGiven(t *testing.T) {
	db := storetest.DB(t)
	id := testWorkerEnqueue(t, db, "agent")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"serve", "-all"}, &stdout, &stderr, testServeEnv(t, db, nil))
	if code != 1 {
		t.Errorf("serve with a cancelled context returned %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("serve with a cancelled context wrote %q to stdout, want nothing", stdout.String())
	}
	if !strings.HasPrefix(stderr.String(), testServeErrorPrefix) || !strings.HasSuffix(stderr.String(), "\n") {
		t.Errorf("serve with a cancelled context wrote %q to stderr, want one line that begins with %q", stderr.String(), testServeErrorPrefix)
	}
	if state, attempts, _ := testWorkerJob(t, db, id); state != "queued" || attempts != 0 {
		t.Errorf("the job is %q with attempts %d after serve ran with a cancelled context, want queued and 0", state, attempts)
	}
}

// AC-03-14: run with serve on a migrated schema answers GET /healthz and GET
// /readyz on the address it logs, serves the auth routes on its database,
// and returns 0 after its context is cancelled, with "serve started" before
// and "serve stopped" after on stderr and nothing on stdout.
// AC-03-21: without -all it claims no job and publishes no outbox row.
func TestServeAnswersHealthzAndReturns0WhenItsContextIsCancelled(t *testing.T) {
	db := storetest.DB(t)
	job := testWorkerEnqueue(t, db, "agent")
	if err := queue.Publish(t.Context(), db, "topic.cli", map[string]any{"note": testWorkerMarker}); err != nil {
		t.Fatalf("commit an outbox row: %v", err)
	}

	r := testServeStart(t, testServeEnv(t, db, nil))
	addr := testServeAddr(t, r)
	client := testServeClient(t)

	status, header, body := testServeRequest(t, client, http.MethodGet, "http://"+addr+"/healthz", "")
	if status != http.StatusOK || !strings.Contains(body, `"ok"`) {
		t.Errorf("GET /healthz answered %d with the body %q, want 200 and the status ok", status, body)
	}
	if header.Get("X-Request-Id") == "" {
		t.Error("the response of GET /healthz has no X-Request-Id: serve does not serve the chain of httpx")
	}
	if status, _, body := testServeRequest(t, client, http.MethodGet, "http://"+addr+"/readyz", ""); status != http.StatusOK {
		t.Errorf("GET /readyz answered %d with the body %q, want 200: the database answers", status, body)
	}
	if status, header, _ := testServeRequest(t, client, http.MethodGet, "http://"+addr+"/nope", ""); status != http.StatusNotFound || header.Get("Content-Type") != "application/problem+json" {
		t.Errorf("GET /nope answered %d as %q, want 404 as application/problem+json", status, header.Get("Content-Type"))
	}

	status, _, body = testServeRequest(t, client, http.MethodPost, "http://"+addr+"/v1/auth/code", `{"contact":"`+testServeContact+`"}`)
	if status != http.StatusAccepted {
		t.Errorf("POST /v1/auth/code answered %d with the body %q, want 202", status, body)
	}
	if n := testServeCount(t, db, "SELECT count(*) FROM users WHERE contact = $1", testServeContact); n != 1 {
		t.Errorf("users has %d rows with the contact after POST /v1/auth/code, want 1: the auth service works on the database of serve", n)
	}
	if status, _, _ := testServeRequest(t, client, http.MethodPost, "http://"+addr+"/v1/auth/logout", ""); status != http.StatusNoContent {
		t.Errorf("POST /v1/auth/logout answered %d, want 204", status)
	}

	// Without -all nothing works the queue and nothing relays the outbox.
	if state, attempts, _ := testWorkerJob(t, db, job); state != "queued" || attempts != 0 {
		t.Errorf("the job on agent is %q with attempts %d while serve runs without -all, want queued and 0", state, attempts)
	}
	if n := testWorkerUnpublished(t, db); n != 1 {
		t.Errorf("%d outbox rows are unpublished while serve runs without -all, want 1", n)
	}

	if code := r.stop(t); code != 0 {
		t.Errorf("serve returned %d after its context was cancelled, want 0; stderr:\n%s", code, r.stderr.String())
	}
	if state, attempts, _ := testWorkerJob(t, db, job); state != "queued" || attempts != 0 {
		t.Errorf("the job on agent is %q with attempts %d after serve without -all, want queued and 0", state, attempts)
	}
	if n := testWorkerUnpublished(t, db); n != 1 {
		t.Errorf("%d outbox rows are unpublished after serve without -all, want 1", n)
	}
	if n := testServeCount(t, db, "SELECT count(*) FROM jobs WHERE locked_by IS NOT NULL"); n != 0 {
		t.Errorf("%d jobs are locked after serve without -all, want 0", n)
	}

	if out := r.stdout.String(); out != "" {
		t.Errorf("serve wrote %q to stdout, want nothing", out)
	}
	stderr := r.stderr.String()
	testServeFixedRecords(t, stderr, false)
	for _, forbidden := range []string{testServeContact, "guest-7f3a", testWorkerMarker, testMigrateURL(t, db)} {
		if strings.Contains(stderr, forbidden) {
			t.Errorf("stderr holds %q:\n%s", forbidden, stderr)
		}
	}
	if accepted, err := (&net.Dialer{Timeout: testWorkerBound / 60}).DialContext(t.Context(), "tcp", addr); err == nil {
		_ = accepted.Close() // only the dial matters
		t.Errorf("the address %s still accepts connections after serve returned", addr)
	}
}

// AC-03-21: with -all serve also works the queues agent, render and ingest
// and relays the outbox: a job of an unknown kind becomes dead after one
// attempt, a job of another queue stays queued and a committed outbox row
// gets its published_at, while the HTTP server answers. Cancelling its
// context returns 0.
func TestServeAllRunsTheWorkerAndTheRelay(t *testing.T) {
	db := storetest.DB(t)
	worked := map[string]uuid.UUID{
		"the job on agent":  testWorkerEnqueue(t, db, "agent"),
		"the job on render": testWorkerEnqueue(t, db, "render"),
		"the job on ingest": testWorkerEnqueue(t, db, "ingest"),
	}
	elsewhere := testWorkerEnqueue(t, db, "default")
	if err := queue.Publish(t.Context(), db, "topic.cli", map[string]any{"note": testWorkerMarker}); err != nil {
		t.Fatalf("commit an outbox row: %v", err)
	}

	r := testServeStart(t, testServeEnv(t, db, map[string]string{testVarLogLevel: "debug"}), "-all")
	addr := testServeAddr(t, r)
	testWorkerPoll(t, r, "the death of the jobs on agent, render and ingest and the publication of the outbox row", func() bool {
		for _, id := range worked {
			if state, _, _ := testWorkerJob(t, db, id); state != "dead" {
				return false
			}
		}
		return testWorkerUnpublished(t, db) == 0
	})
	if status, _, body := testServeRequest(t, testServeClient(t), http.MethodGet, "http://"+addr+"/healthz", ""); status != http.StatusOK {
		t.Errorf("GET /healthz on serve -all answered %d with the body %q, want 200", status, body)
	}

	if code := r.stop(t); code != 0 {
		t.Errorf("serve -all returned %d after its context was cancelled, want 0; stderr:\n%s", code, r.stderr.String())
	}
	for name, id := range worked {
		state, attempts, lastError := testWorkerJob(t, db, id)
		if state != "dead" || attempts != 1 || lastError != testWorkerUnknownKind {
			t.Errorf("%s is %q with attempts %d and the last_error %q, want dead, 1 and %q", name, state, attempts, lastError, testWorkerUnknownKind)
		}
	}
	if state, attempts, _ := testWorkerJob(t, db, elsewhere); state != "queued" || attempts != 0 {
		t.Errorf("the job on the queue default is %q with attempts %d, want queued and 0: serve -all works agent, render and ingest", state, attempts)
	}
	if n := testServeCount(t, db, "SELECT count(*) FROM jobs WHERE locked_by IS NOT NULL"); n != 0 {
		t.Errorf("%d jobs are still locked after serve -all returned, want 0", n)
	}

	if out := r.stdout.String(); out != "" {
		t.Errorf("serve -all wrote %q to stdout, want nothing", out)
	}
	stderr := r.stderr.String()
	testServeFixedRecords(t, stderr, true)
	if strings.Contains(stderr, testWorkerMarker) {
		t.Errorf("stderr holds %q, a part of a payload:\n%s", testWorkerMarker, stderr)
	}
	if strings.Contains(stderr, testMigrateURL(t, db)) {
		t.Errorf("stderr holds the database URL:\n%s", stderr)
	}
}

// AC-03-21: when the address of serve is taken, it returns 1 on its own,
// with a last line on stderr that begins with "marigold serve: ", and
// nothing on stdout. With -all it stops the worker and the relay it started.
func TestServeReturns1WhenItsAddressIsTaken(t *testing.T) {
	for _, args := range [][]string{nil, {"-all"}} {
		t.Run("serve "+strings.Join(args, " "), func(t *testing.T) {
			var lc net.ListenConfig
			held, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("hold a loopback port: %v", err)
			}
			defer held.Close()

			db := storetest.DB(t)
			r := testServeStart(t, testServeEnv(t, db, map[string]string{testVarAddr: held.Addr().String()}), args...)
			if !r.join() {
				r.cancel()
				t.Fatalf("serve did not return within %v although its address is taken; stderr:\n%s", testWorkerBound, r.stderr.String())
			}
			if r.code != 1 {
				t.Errorf("serve on an address that is taken returned %d, want 1; stderr:\n%s", r.code, r.stderr.String())
			}
			if out := r.stdout.String(); out != "" {
				t.Errorf("serve wrote %q to stdout, want nothing", out)
			}
			stderr := r.stderr.String()
			if !strings.HasSuffix(stderr, "\n") {
				t.Fatalf("stderr does not end in a newline: %q", stderr)
			}
			lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
			last := lines[len(lines)-1]
			if !strings.HasPrefix(last, testServeErrorPrefix) || len(last) == len(testServeErrorPrefix) {
				t.Errorf("the last line of stderr is %q, want %q followed by the text of the error of Server.Run", last, testServeErrorPrefix)
			}
			for _, line := range lines[:len(lines)-1] {
				if strings.HasPrefix(line, testServeErrorPrefix) {
					t.Errorf("stderr holds a second line of serve itself: %q", line)
				}
			}
			if n := len(testWorkerRecords(testServeLines(stderr), "http server started")); n != 0 {
				t.Errorf("stderr holds %d records \"http server started\" although the address is taken", n)
			}
			if strings.Contains(stderr, testMigrateURL(t, db)) {
				t.Errorf("stderr holds the database URL:\n%s", stderr)
			}
			if n := testServeCount(t, db, "SELECT count(*) FROM jobs WHERE locked_by IS NOT NULL"); n != 0 {
				t.Errorf("%d jobs are locked after serve returned, want 0", n)
			}
		})
	}
}
