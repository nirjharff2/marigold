package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"marigold/internal/queue"
	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The usage text of worker, byte for byte, and the lines it writes to stderr
// itself.
const (
	testWorkerUsageText = "usage: marigold worker\n" +
		"  -id name          the name of this worker in jobs.locked_by; the host name and the process id when absent\n" +
		"  -queues a,b,c     the queues to work, comma-separated; agent,render,ingest when absent\n"

	testWorkerUnexpectedArg = "marigold worker: unexpected argument\n"
	testWorkerInvalidQueues = "marigold worker: -queues holds an invalid queue name\n"
	testWorkerNoDatabaseURL = "marigold worker: MARIGOLD_DATABASE_URL is not set\n"
	testWorkerStaleSchema   = "marigold worker: the database schema is not up to date: run \"marigold migrate up\"\n"
	testWorkerErrorPrefix   = "marigold worker: "

	// testWorkerUnknownKind is the last_error of a job whose kind has no
	// handler: worker registers none in this phase.
	testWorkerUnknownKind = "queue: permanent failure: queue: no handler for this kind"

	// testWorkerMarker is a text that the payloads of the tests hold and that
	// no output of worker may hold.
	testWorkerMarker = "zz-payload-7f3a"

	// testWorkerBound limits every wait of these tests.
	testWorkerBound = 30 * time.Second
)

// testWorkerArgs returns the arguments of run for worker with args.
func testWorkerArgs(args ...string) []string {
	return append([]string{"worker"}, args...)
}

// testWorkerWithoutEnvironment runs worker with args under an empty
// environment, under one that answers every name with an unusable text and
// under one that counts its questions. It asserts that the three runs agree,
// that no value of the environment is written and that getenv is never
// consulted, and returns the result.
func testWorkerWithoutEnvironment(t *testing.T, args ...string) testResult {
	t.Helper()
	quiet := testRun(t, testEnvEmpty, testWorkerArgs(args...)...)
	noisy := testRun(t, testEnvConst("zz-invalid"), testWorkerArgs(args...)...)
	if noisy != quiet {
		t.Errorf("worker %q depends on the environment:\n  empty:    %+v\n  unusable: %+v", args, quiet, noisy)
	}
	if strings.Contains(noisy.stdout+noisy.stderr, "zz-invalid") {
		t.Errorf("worker %q wrote a value of the environment: stdout %q, stderr %q", args, noisy.stdout, noisy.stderr)
	}
	var asked []string
	counting := func(name string) string {
		asked = append(asked, name)
		return ""
	}
	counted := testRun(t, counting, testWorkerArgs(args...)...)
	if counted != quiet {
		t.Errorf("worker %q depends on the environment:\n  empty:    %+v\n  counting: %+v", args, quiet, counted)
	}
	if len(asked) != 0 {
		t.Errorf("worker %q consulted getenv for %q, want no question before its arguments are accepted", args, asked)
	}
	return quiet
}

// testWorkerCheck asserts the exit code and both streams of one run.
func testWorkerCheck(t *testing.T, what string, res testResult, code int, stderr string) {
	t.Helper()
	if res.code != code {
		t.Errorf("%s returned %d, want %d; stderr: %q", what, res.code, code, res.stderr)
	}
	if res.stdout != "" {
		t.Errorf("%s wrote %q to stdout, want nothing: worker never writes to stdout", what, res.stdout)
	}
	if res.stderr != stderr {
		t.Errorf("%s wrote %q to stderr, want %q", what, res.stderr, stderr)
	}
}

// AC-02-21: the usage text of worker is the three lines of the contract, byte
// for byte, and "worker -h", "-help" and "--help" write it to stderr, nothing
// to stdout, and return 0, under any environment and without a database.
func TestWorkerHelpFlagWritesItsUsageAndReturns0(t *testing.T) {
	flags := []struct{ syntax, summary string }{
		{"-id name", "the name of this worker in jobs.locked_by; the host name and the process id when absent"},
		{"-queues a,b,c", "the queues to work, comma-separated; agent,render,ingest when absent"},
	}
	var b strings.Builder
	b.WriteString("usage: marigold worker\n")
	for _, f := range flags {
		fmt.Fprintf(&b, "  %-17s %s\n", f.syntax, f.summary)
	}
	if b.String() != testWorkerUsageText {
		t.Fatalf("test error: the usage built from the format of the contract is\n%q\nand its literal is\n%q", b.String(), testWorkerUsageText)
	}

	for _, flag := range []string{"-h", "-help", "--help"} {
		t.Run(flag, func(t *testing.T) {
			res := testWorkerWithoutEnvironment(t, flag)
			testWorkerCheck(t, "worker "+flag, res, 0, testWorkerUsageText)
		})
	}
}

// AC-02-21: a positional argument and a -queues with an element that is empty
// or longer than 64 bytes each write their message and the usage of worker to
// stderr, nothing to stdout, and return 2, under any environment and without
// a database.
func TestWorkerRejectsAUsageErrorWithItsMessageItsUsageAnd2(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		message string
		absent  string // must not occur in stderr
	}{
		{"a positional argument", []string{"extra"}, testWorkerUnexpectedArg, "extra"},
		{"a positional argument after a flag", []string{"-id", "w1", "extra"}, testWorkerUnexpectedArg, "extra"},
		{"a positional argument after both flags", []string{"-id", "w1", "-queues", "agent", "zz-arg-7f3a"}, testWorkerUnexpectedArg, "zz-arg-7f3a"},
		{"two positional arguments", []string{"one", "two"}, testWorkerUnexpectedArg, "one"},

		{"an empty -queues", []string{"-queues", ""}, testWorkerInvalidQueues, ""},
		{"an empty -queues in one word", []string{"-queues="}, testWorkerInvalidQueues, ""},
		{"an empty element in the middle", []string{"-queues", "a,,b"}, testWorkerInvalidQueues, ""},
		{"an empty element at the end", []string{"-queues", "a,"}, testWorkerInvalidQueues, ""},
		{"an empty element at the start", []string{"-queues", ",a"}, testWorkerInvalidQueues, ""},
		{"only a comma", []string{"-queues", ","}, testWorkerInvalidQueues, ""},
		{"a name of 65 bytes", []string{"-queues", strings.Repeat("q", 65)}, testWorkerInvalidQueues, strings.Repeat("q", 65)},
		{"a name of 65 bytes after a valid one", []string{"-queues", "agent," + strings.Repeat("q", 65)}, testWorkerInvalidQueues, strings.Repeat("q", 65)},
		{"an invalid -queues next to an id", []string{"-id", "w1", "-queues", "a,,b"}, testWorkerInvalidQueues, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := testWorkerWithoutEnvironment(t, tc.args...)
			testWorkerCheck(t, fmt.Sprintf("worker %q", tc.args), res, 2, tc.message+testWorkerUsageText)
			if tc.absent != "" && strings.Contains(res.stderr, tc.absent) {
				t.Errorf("worker %q echoed its argument on stderr: %q", tc.args, res.stderr)
			}
		})
	}
}

// AC-02-21: an undefined flag and a flag without its value return 2; stderr
// holds the message of the flag package and ends with the usage of worker;
// nothing is written to stdout.
func TestWorkerRejectsAFlagErrorWithTheFlagPackagesMessage(t *testing.T) {
	tests := [][]string{
		{"-bogus"},
		{"--bogus"},
		{"-id"},
		{"-queues"},
		{"-id", "w1", "-queues"},
		{"-steps", "1"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			res := testWorkerWithoutEnvironment(t, args...)
			if res.code != 2 {
				t.Errorf("worker %q returned %d, want 2", args, res.code)
			}
			if res.stdout != "" {
				t.Errorf("worker %q wrote %q to stdout, want nothing", args, res.stdout)
			}
			message, ok := strings.CutSuffix(res.stderr, testWorkerUsageText)
			if !ok {
				t.Fatalf("worker %q wrote %q to stderr, want it to end with the usage of worker", args, res.stderr)
			}
			// The wording belongs to the flag package; only its presence on
			// lines of its own before the usage is fixed.
			if message == "" || !strings.HasSuffix(message, "\n") {
				t.Errorf("worker %q wrote %q before the usage, want the flag package's message on its own line", args, message)
			}
		})
	}
}

// AC-02-21: the usage of marigold lists worker, once, after version, with its
// summary in the format of every command line, and worker is selected by its
// exact name only.
func TestWorkerIsListedInTheUsageOfMarigold(t *testing.T) {
	usage := testUsage(t)
	names := testUsageCommands(t, usage)
	n := 0
	for _, name := range names {
		if name == "worker" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the usage of marigold lists worker %d times, want once; names: %q", n, names)
	}
	const line = "  worker     run the job worker and the outbox relay\n"
	if formatted := fmt.Sprintf("  %-10s %s\n", "worker", "run the job worker and the outbox relay"); formatted != line {
		t.Fatalf("test error: the command line built from the format of the contract is %q, its literal %q", formatted, line)
	}
	if !strings.Contains(usage, "\n"+line) {
		t.Errorf("the usage of marigold lacks the line %q:\n%s", line, usage)
	}
	version, worker := slices.Index(names, "version"), slices.Index(names, "worker")
	if version < 0 {
		t.Errorf("the usage of marigold no longer lists version; names: %q", names)
	} else if worker < version {
		t.Errorf("the usage of marigold lists its commands as %q, want worker after version", names)
	}
	for _, earlier := range []string{
		"  help       show this text\n",
		"  migrate    apply, revert or report the database migrations\n",
		"  version    print the module version and the Go version\n",
	} {
		if !strings.Contains(usage, "\n"+earlier) {
			t.Errorf("the usage of marigold lacks the line %q of an earlier phase:\n%s", earlier, usage)
		}
	}

	for _, other := range []string{"Worker", "WORKER", "worker ", " worker", "workers"} {
		res := testRun(t, testEnvEmpty, other, "-h")
		if res.code != 2 || res.stdout != "" || res.stderr != "marigold: unknown subcommand\n"+usage {
			t.Errorf("run(%q -h) returned %d with the stdout %q and the stderr %q, want 2, nothing and the unknown-subcommand error", other, res.code, res.stdout, res.stderr)
		}
	}
}

// AC-02-21: a stderr that cannot be written changes no return value of
// worker: its help still returns 0, its usage errors 2 and a missing database
// URL 1, and nothing leaks to stdout.
func TestWorkerReturnValueSurvivesAFailingStderr(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"help", []string{"-h"}, 0},
		{"a positional argument", []string{"extra"}, 2},
		{"an invalid -queues", []string{"-queues", "a,,b"}, 2},
		{"an undefined flag", []string{"-bogus"}, 2},
		{"without a database URL", nil, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout bytes.Buffer
			code := run(t.Context(), testWorkerArgs(tc.args...), &stdout, testBrokenWriter{}, testEnvEmpty)
			if code != tc.code {
				t.Errorf("worker %q with a failing stderr returned %d, want %d", tc.args, code, tc.code)
			}
			if stdout.Len() != 0 {
				t.Errorf("worker %q with a failing stderr wrote %q to stdout, want nothing", tc.args, stdout.String())
			}
		})
	}
}

// AC-02-22: for an invalid environment worker returns 1 with exactly the text
// of the LoadConfig error and a newline on stderr and nothing on stdout; it
// opens no database.
func TestWorkerReturns1WithTheTextOfTheLoadConfigError(t *testing.T) {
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
	for _, env := range environments {
		getenv := testEnvMap(env.vars)
		_, configErr := LoadConfig(getenv)
		if configErr == nil {
			t.Fatalf("test error: LoadConfig accepts the environment %q", env.name)
		}
		for _, args := range [][]string{nil, {"-id", "w1"}, {"-queues", "agent"}} {
			t.Run(env.name+": "+strings.Join(args, " "), func(t *testing.T) {
				res := testRun(t, getenv, testWorkerArgs(args...)...)
				testWorkerCheck(t, fmt.Sprintf("worker %q", args), res, 1, configErr.Error()+"\n")
				for _, secret := range []string{"zz-loud-7f3a", "qq-loud-91c4", testMigrateUser, testMigratePassword, testMigrateDatabase} {
					if strings.Contains(res.stdout+res.stderr, secret) {
						t.Errorf("worker %q wrote %q, a value of the environment: %q", args, secret, res.stderr)
					}
				}
			})
		}
	}
}

// AC-02-22: when MARIGOLD_DATABASE_URL is empty, worker returns 1 with the
// line "marigold worker: MARIGOLD_DATABASE_URL is not set" on stderr and
// nothing on stdout. It reads the variable through getenv only: a URL in the
// environment of the process does not count. Valid flags, a queue name of
// exactly 64 bytes among them, do not change that.
func TestWorkerReturns1WhenTheDatabaseURLIsNotSet(t *testing.T) {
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
	arguments := [][]string{
		nil,
		{"-id", "w1"},
		{"-id", ""},
		{"-queues", "agent"},
		{"-queues", "agent,render,ingest"},
		{"-queues", strings.Repeat("q", 64)},
		{"-queues=a,b", "-id=w2"},
	}
	for _, env := range environments {
		for _, args := range arguments {
			t.Run(env.name+": "+strings.Join(args, " "), func(t *testing.T) {
				res := testRun(t, env.getenv, testWorkerArgs(args...)...)
				testWorkerCheck(t, fmt.Sprintf("worker %q", args), res, 1, testWorkerNoDatabaseURL)
			})
		}
	}
}

// AC-02-22: with an unreachable database worker returns 1, writes nothing to
// stdout and one line to stderr: "marigold worker: " and the text of the error
// of store.Open. The output contains no part of the password of the URL, nor
// its user, nor its database name.
func TestWorkerReturns1WithoutThePasswordWhenTheDatabaseIsUnreachable(t *testing.T) {
	databaseURL := testMigrateClosedPortURL(t)
	getenv := testMigrateEnv(databaseURL)

	// The text is constant for a kind of failure, so store.Open gives the
	// line that worker must write.
	pool, openErr := store.Open(t.Context(), databaseURL, store.Options{})
	if openErr == nil {
		_ = pool.Close() // nothing may listen there; the failure below reports it
		t.Fatal("test error: store.Open reached a database on a port on which nothing listens")
	}

	res := testRun(t, getenv, "worker", "-id", "w1")
	if res.code != 1 {
		t.Errorf("worker returned %d, want 1", res.code)
	}
	if res.stdout != "" {
		t.Errorf("worker wrote %q to stdout, want nothing", res.stdout)
	}
	if !strings.HasPrefix(res.stderr, testWorkerErrorPrefix) {
		t.Errorf("worker wrote %q to stderr, want it to begin with %q", res.stderr, testWorkerErrorPrefix)
	}
	if want := testWorkerErrorPrefix + openErr.Error() + "\n"; res.stderr != want {
		t.Errorf("worker wrote %q to stderr, want %q: the prefix, the text of the error of store.Open and a newline", res.stderr, want)
	}
	output := res.stdout + res.stderr
	for _, part := range []string{testMigratePassword, testMigrateUser, testMigrateDatabase} {
		if strings.Contains(output, part) {
			t.Errorf("the output of worker contains %q, a part of the database URL: %q", part, output)
		}
	}
	for i := 0; i+6 <= len(testMigratePassword); i++ {
		if piece := testMigratePassword[i : i+6]; strings.Contains(output, piece) {
			t.Errorf("the output of worker contains %q, six consecutive bytes of the password: %q", piece, output)
		}
	}
}

// AC-02-22: on a schema whose recorded version is below store.LatestVersion()
// worker returns 1 with the fixed line, starts nothing and never migrates: no
// table is created.
func TestWorkerReturns1WhenTheSchemaIsNotUpToDate(t *testing.T) {
	t.Run("nothing applied", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		res := testRun(t, testMigrateEnv(testMigrateURL(t, db)), "worker", "-id", "w1")
		testWorkerCheck(t, "worker on an empty schema", res, 1, testWorkerStaleSchema)
		if tables := testMigrateTables(t, db); len(tables) != 0 {
			t.Errorf("worker left the tables %q in the schema, want none: it never migrates", tables)
		}
	})

	t.Run("one migration behind", func(t *testing.T) {
		db := storetest.EmptyDB(t)
		ms := testMigrateEmbedded(t)
		if len(ms) < 2 {
			t.Fatalf("store.Migrations returned %d migrations, want at least 2: 0002_ops is missing", len(ms))
		}
		if _, err := store.NewMigratorFrom(db, ms[:len(ms)-1]).Up(t.Context()); err != nil {
			t.Fatalf("apply every migration but the newest: %v", err)
		}
		before := testMigrateTables(t, db)

		res := testRun(t, testMigrateEnv(testMigrateURL(t, db)), "worker", "-id", "w1")
		testWorkerCheck(t, "worker on a schema one migration behind", res, 1, testWorkerStaleSchema)
		if after := testMigrateTables(t, db); !slices.Equal(after, before) {
			t.Errorf("worker changed the tables of the schema from %q to %q, want it to never migrate", before, after)
		}
		if got := testMigrateRecorded(t, db); got != len(ms)-1 {
			t.Errorf("the store records the version %d after worker, want %d as before", got, len(ms)-1)
		}
	})
}

// AC-02-22: worker uses the context it is given for every database call: with
// a context that has ended it returns 1 with its error after "marigold
// worker: " on stderr, nothing on stdout, and touches no job.
func TestWorkerUsesTheContextItIsGiven(t *testing.T) {
	db := storetest.DB(t)
	id := testWorkerEnqueue(t, db, "agent")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"worker", "-id", "w1"}, &stdout, &stderr, testMigrateEnv(testMigrateURL(t, db)))
	if code != 1 {
		t.Errorf("worker with a cancelled context returned %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("worker with a cancelled context wrote %q to stdout, want nothing", stdout.String())
	}
	if !strings.HasPrefix(stderr.String(), testWorkerErrorPrefix) || !strings.HasSuffix(stderr.String(), "\n") {
		t.Errorf("worker with a cancelled context wrote %q to stderr, want one line that begins with %q", stderr.String(), testWorkerErrorPrefix)
	}
	if state, attempts, _ := testWorkerJob(t, db, id); state != "queued" || attempts != 0 {
		t.Errorf("the job is %q with attempts %d after worker ran with a cancelled context, want queued and 0", state, attempts)
	}
}

// testWorkerBuffer is a mutex-guarded buffer: worker writes to it from its
// goroutine while the test reads it.
type testWorkerBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *testWorkerBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *testWorkerBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// testWorkerRunning is a call of run for worker in a goroutine of the test.
type testWorkerRunning struct {
	cancel context.CancelFunc
	done   chan int
	stdout testWorkerBuffer
	stderr testWorkerBuffer
	once   sync.Once
	code   int
	ended  bool
}

// testWorkerStart calls run for worker with args in a goroutine, with a
// context the test can cancel. The goroutine is joined when the test ends.
func testWorkerStart(t *testing.T, getenv func(string) string, args ...string) *testWorkerRunning {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r := &testWorkerRunning{cancel: cancel, done: make(chan int, 1)}
	go func() { r.done <- run(ctx, testWorkerArgs(args...), &r.stdout, &r.stderr, getenv) }()
	t.Cleanup(func() {
		cancel()
		r.join()
	})
	return r
}

// join waits for run, at most testWorkerBound, and reports whether it
// returned.
func (r *testWorkerRunning) join() bool {
	r.once.Do(func() {
		timeout := time.NewTimer(testWorkerBound)
		defer timeout.Stop()
		select {
		case r.code = <-r.done:
			r.ended = true
		case <-timeout.C:
		}
	})
	return r.ended
}

// stop cancels the context of run and returns its exit code.
func (r *testWorkerRunning) stop(t *testing.T) int {
	t.Helper()
	r.cancel()
	if !r.join() {
		t.Fatalf("worker did not return within %v of the cancellation of its context; stderr:\n%s", testWorkerBound, r.stderr.String())
	}
	return r.code
}

// testWorkerPoll reads a condition on a ticker of 20 ms until it holds. It
// fails the test when worker returns first or the bound passes.
func testWorkerPoll(t *testing.T, r *testWorkerRunning, what string, cond func() bool) {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(testWorkerBound)
	defer timeout.Stop()
	for {
		if cond() {
			return
		}
		select {
		case code := <-r.done:
			r.once.Do(func() { r.code, r.ended = code, true })
			t.Fatalf("worker returned %d before %s; stderr:\n%s", code, what, r.stderr.String())
		case <-timeout.C:
			t.Fatalf("%s did not happen within %v; stderr:\n%s", what, testWorkerBound, r.stderr.String())
		case <-tick.C:
		}
	}
}

// testWorkerEnqueue commits one job of kind test.cli on queueName that is due.
func testWorkerEnqueue(t *testing.T, db *sql.DB, queueName string) uuid.UUID {
	t.Helper()
	id, err := queue.Enqueue(t.Context(), db, "test.cli", map[string]any{"note": testWorkerMarker},
		queue.EnqueueOptions{Queue: queueName, RunAt: time.Now().Add(-time.Hour)})
	if err != nil {
		t.Fatalf("enqueue a job on %s: %v", queueName, err)
	}
	return id
}

// testWorkerJob reads the state, the attempts and the last_error of a job.
func testWorkerJob(t *testing.T, db *sql.DB, id uuid.UUID) (state string, attempts int, lastError string) {
	t.Helper()
	var text sql.Null[string]
	err := db.QueryRowContext(t.Context(), "SELECT state, attempts, last_error FROM jobs WHERE id = $1", id).Scan(&state, &attempts, &text)
	if err != nil {
		t.Fatalf("read the job %v: %v", id, err)
	}
	return state, attempts, text.V
}

// testWorkerUnpublished returns the number of outbox rows without a
// published_at.
func testWorkerUnpublished(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM outbox WHERE published_at IS NULL").Scan(&n); err != nil {
		t.Fatalf("count the unpublished outbox rows: %v", err)
	}
	return n
}

// testWorkerLines decodes the lines of a JSON log. Every line must be one JSON
// object.
func testWorkerLines(t *testing.T, text string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.Lines(text) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m, jsontext.AllowDuplicateNames(true)); err != nil {
			t.Fatalf("the line %q of stderr is not a JSON object: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

// testWorkerRecords returns the indexes of the lines with the given msg.
func testWorkerRecords(lines []map[string]any, msg string) []int {
	var out []int
	for i, line := range lines {
		if line["msg"] == msg {
			out = append(out, i)
		}
	}
	return out
}

// testWorkerJSONEnv returns a getenv with the database URL of db, the JSON log
// format and the given log level.
func testWorkerJSONEnv(t *testing.T, db *sql.DB, level string) func(string) string {
	t.Helper()
	vars := map[string]string{testVarDatabaseURL: testMigrateURL(t, db), testVarLogFormat: "json"}
	if level != "" {
		vars[testVarLogLevel] = level
	}
	return testEnvMap(vars)
}

// AC-02-22: on a migrated schema worker logs "worker started" with its id and
// its queues, kills a job of an unknown kind on one of its queues after one
// attempt, leaves a job of another queue queued, and marks a committed outbox
// row published; when its context is cancelled it logs "worker stopped" and
// returns 0. It writes nothing to stdout and no payload anywhere.
func TestWorkerRunsUntilItsContextIsCancelled(t *testing.T) {
	db := storetest.DB(t)
	onAgent := testWorkerEnqueue(t, db, "agent")
	onRender := testWorkerEnqueue(t, db, "render")
	elsewhere := testWorkerEnqueue(t, db, "zz-other")
	notWorked := testWorkerEnqueue(t, db, "ingest")
	if err := queue.Publish(t.Context(), db, "topic.cli", map[string]any{"note": testWorkerMarker}); err != nil {
		t.Fatalf("commit an outbox row: %v", err)
	}

	r := testWorkerStart(t, testWorkerJSONEnv(t, db, "debug"), "-id", "w-cli", "-queues", "agent,render")
	testWorkerPoll(t, r, "the death of the jobs on agent and render and the publication of the outbox row", func() bool {
		agent, _, _ := testWorkerJob(t, db, onAgent)
		render, _, _ := testWorkerJob(t, db, onRender)
		return agent == "dead" && render == "dead" && testWorkerUnpublished(t, db) == 0
	})
	// A job committed while worker runs is worked too.
	later := testWorkerEnqueue(t, db, "agent")
	testWorkerPoll(t, r, "the death of a job enqueued while worker runs", func() bool {
		state, _, _ := testWorkerJob(t, db, later)
		return state == "dead"
	})

	if code := r.stop(t); code != 0 {
		t.Errorf("worker returned %d after its context was cancelled, want 0; stderr:\n%s", code, r.stderr.String())
	}

	for name, id := range map[string]uuid.UUID{"the job on agent": onAgent, "the job on render": onRender, "the later job on agent": later} {
		state, attempts, lastError := testWorkerJob(t, db, id)
		if state != "dead" || attempts != 1 || lastError != testWorkerUnknownKind {
			t.Errorf("%s is %q with attempts %d and the last_error %q, want dead, 1 and %q", name, state, attempts, lastError, testWorkerUnknownKind)
		}
	}
	for name, id := range map[string]uuid.UUID{"the job on zz-other": elsewhere, "the job on ingest": notWorked} {
		if state, attempts, _ := testWorkerJob(t, db, id); state != "queued" || attempts != 0 {
			t.Errorf("%s is %q with attempts %d, want queued and 0: worker works only the queues of -queues", name, state, attempts)
		}
	}
	var lockedBy int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM jobs WHERE locked_by IS NOT NULL").Scan(&lockedBy); err != nil {
		t.Fatalf("count the locked jobs: %v", err)
	}
	if lockedBy != 0 {
		t.Errorf("%d jobs are still locked after worker returned, want 0", lockedBy)
	}

	if out := r.stdout.String(); out != "" {
		t.Errorf("worker wrote %q to stdout, want nothing", out)
	}
	stderr := r.stderr.String()
	if strings.Contains(stderr, testWorkerMarker) {
		t.Errorf("stderr holds %q, a part of a payload:\n%s", testWorkerMarker, stderr)
	}
	if strings.Contains(stderr, testMigrateURL(t, db)) {
		t.Errorf("stderr holds the database URL:\n%s", stderr)
	}

	lines := testWorkerLines(t, stderr)
	started, stopped := testWorkerRecords(lines, "worker started"), testWorkerRecords(lines, "worker stopped")
	if len(started) != 1 || len(stopped) != 1 {
		t.Fatalf("stderr holds %d records \"worker started\" and %d records \"worker stopped\", want one of each:\n%s", len(started), len(stopped), stderr)
	}
	first, last := lines[started[0]], lines[stopped[0]]
	if first["level"] != "INFO" || first["worker"] != "w-cli" || first["queues"] != "agent,render" {
		t.Errorf("the record \"worker started\" is %v, want level INFO, worker w-cli and queues agent,render", first)
	}
	if first["service"] != "marigold" || first["version"] != testModuleVersion() {
		t.Errorf("the record \"worker started\" has service %v and version %v, want marigold and %q", first["service"], first["version"], testModuleVersion())
	}
	if last["level"] != "INFO" || last["worker"] != "w-cli" || last["service"] != "marigold" {
		t.Errorf("the record \"worker stopped\" is %v, want level INFO, worker w-cli and service marigold", last)
	}
	if stopped[0] < started[0] {
		t.Errorf("\"worker stopped\" is line %d and \"worker started\" line %d, want started first", stopped[0]+1, started[0]+1)
	}

	// The publisher of worker logs one record at level DEBUG per event, with
	// the topic and without the payload. The relay starts after "worker
	// started" and has returned before "worker stopped".
	published := 0
	for i, line := range lines {
		if line["level"] == "DEBUG" && line["topic"] == "topic.cli" {
			published++
			if i < started[0] || i > stopped[0] {
				t.Errorf("the record of the published event is line %d, want it between \"worker started\" (line %d) and \"worker stopped\" (line %d)", i+1, started[0]+1, stopped[0]+1)
			}
		}
	}
	if published != 1 {
		t.Errorf("stderr holds %d records at level DEBUG with the topic topic.cli, want one for the one event:\n%s", published, stderr)
	}
}

// AC-02-22: at the default log level the output of worker holds no record at
// level DEBUG, and still the two fixed records.
func TestWorkerLogsAtTheLevelOfItsConfiguration(t *testing.T) {
	db := storetest.DB(t)
	if err := queue.Publish(t.Context(), db, "topic.cli", map[string]any{"note": testWorkerMarker}); err != nil {
		t.Fatalf("commit an outbox row: %v", err)
	}
	r := testWorkerStart(t, testWorkerJSONEnv(t, db, ""), "-id", "w-quiet", "-queues", "agent")
	testWorkerPoll(t, r, "the publication of the outbox row", func() bool { return testWorkerUnpublished(t, db) == 0 })
	if code := r.stop(t); code != 0 {
		t.Errorf("worker returned %d after its context was cancelled, want 0; stderr:\n%s", code, r.stderr.String())
	}
	lines := testWorkerLines(t, r.stderr.String())
	for _, line := range lines {
		if line["level"] == "DEBUG" {
			t.Errorf("stderr holds the record %v at level DEBUG, want none at the default level", line)
		}
	}
	if len(testWorkerRecords(lines, "worker started")) != 1 || len(testWorkerRecords(lines, "worker stopped")) != 1 {
		t.Errorf("stderr lacks one of the two fixed records:\n%s", r.stderr.String())
	}
	if out := r.stdout.String(); out != "" {
		t.Errorf("worker wrote %q to stdout, want nothing", out)
	}
}

// AC-02-22: without -id, and with an empty -id, the name of the worker is the
// host name, a hyphen and the process id; without -queues it works agent,
// render and ingest.
func TestWorkerDefaultsItsIDAndItsQueues(t *testing.T) {
	pattern := regexp.MustCompile(`^.+-[0-9]+$`)
	for _, args := range [][]string{nil, {"-id", ""}, {"-id="}} {
		t.Run("worker "+strings.Join(args, " "), func(t *testing.T) {
			db := storetest.DB(t)
			onIngest := testWorkerEnqueue(t, db, "ingest")
			elsewhere := testWorkerEnqueue(t, db, "default")

			r := testWorkerStart(t, testWorkerJSONEnv(t, db, ""), args...)
			testWorkerPoll(t, r, "the record \"worker started\"", func() bool {
				return strings.Contains(r.stderr.String(), "worker started")
			})
			testWorkerPoll(t, r, "the death of the job on ingest", func() bool {
				state, _, _ := testWorkerJob(t, db, onIngest)
				return state == "dead"
			})
			if code := r.stop(t); code != 0 {
				t.Errorf("worker returned %d after its context was cancelled, want 0; stderr:\n%s", code, r.stderr.String())
			}

			lines := testWorkerLines(t, r.stderr.String())
			started := testWorkerRecords(lines, "worker started")
			if len(started) != 1 {
				t.Fatalf("stderr holds %d records \"worker started\", want one:\n%s", len(started), r.stderr.String())
			}
			rec := lines[started[0]]
			id, _ := rec["worker"].(string)
			if !pattern.MatchString(id) {
				t.Errorf("the default worker id is %q, want the host name, a hyphen and the process id", id)
			}
			if !strings.HasSuffix(id, "-"+strconv.Itoa(os.Getpid())) {
				t.Errorf("the default worker id is %q, want it to end with the process id %d", id, os.Getpid())
			}
			if host, err := os.Hostname(); err == nil {
				if want := host + "-" + strconv.Itoa(os.Getpid()); id != want {
					t.Errorf("the default worker id is %q, want %q", id, want)
				}
			}
			if rec["queues"] != "agent,render,ingest" {
				t.Errorf("the default queues are %v, want agent,render,ingest", rec["queues"])
			}
			for _, i := range testWorkerRecords(lines, "worker stopped") {
				if lines[i]["worker"] != id {
					t.Errorf("the record \"worker stopped\" names the worker %v, want %q", lines[i]["worker"], id)
				}
			}
			if state, attempts, _ := testWorkerJob(t, db, elsewhere); state != "queued" || attempts != 0 {
				t.Errorf("the job on the queue default is %q with attempts %d, want queued and 0", state, attempts)
			}
			if out := r.stdout.String(); out != "" {
				t.Errorf("worker wrote %q to stdout, want nothing", out)
			}
		})
	}
}
