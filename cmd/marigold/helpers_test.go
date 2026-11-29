package main

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
)

// Every helper of this package carries the prefix "test": the tests live in
// package main next to the production code, and later phases add names there.

// testEnvEmpty is the getenv of an empty environment.
func testEnvEmpty(string) string { return "" }

// testEnvConst returns a getenv that answers every name with value.
func testEnvConst(value string) func(string) string {
	return func(string) string { return value }
}

// testEnvMap returns a getenv backed by vars. A name that vars lacks is unset.
func testEnvMap(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// errTestWrite is the error of testBrokenWriter.
var errTestWrite = errors.New("test: write refused")

// testBrokenWriter is an io.Writer whose Write always fails.
type testBrokenWriter struct{}

func (testBrokenWriter) Write([]byte) (int, error) { return 0, errTestWrite }

// testResult is what one call of run returned and wrote.
type testResult struct {
	code   int
	stdout string
	stderr string
}

// testRun calls run with fresh buffers for stdout and stderr.
func testRun(t *testing.T, getenv func(string) string, args ...string) testResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), args, &stdout, &stderr, getenv)
	return testResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// testUsageHeader is the first line of the usage text.
const testUsageHeader = "usage: marigold <command> [arguments]\n"

// testUsage returns the usage text: the bytes that a call without arguments
// writes to stderr. Tests compare other output with it instead of a literal,
// because later phases add command lines to it.
func testUsage(t *testing.T) string {
	t.Helper()
	res := testRun(t, testEnvEmpty)
	if !strings.HasPrefix(res.stderr, testUsageHeader) {
		t.Fatalf("run without arguments wrote %q to stderr, want the usage text", res.stderr)
	}
	return res.stderr
}

// testCommandLine matches one line of the command block of the usage text and
// captures the name of the subcommand.
var testCommandLine = regexp.MustCompile(`^  ([a-z][a-z0-9-]*) +\S.*$`)

// testUsageCommands checks the frame of the usage text (header, empty line,
// "commands:", then command lines and nothing else) and returns the names of
// the listed subcommands in the order in which they are written.
func testUsageCommands(t *testing.T, usage string) []string {
	t.Helper()
	if !strings.HasSuffix(usage, "\n") {
		t.Fatalf("usage text does not end in a newline: %q", usage)
	}
	lines := strings.Split(strings.TrimSuffix(usage, "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("usage text has %d lines, want the header, an empty line and the command block: %q", len(lines), usage)
	}
	if got, want := lines[0], strings.TrimSuffix(testUsageHeader, "\n"); got != want {
		t.Fatalf("usage line 1 = %q, want %q", got, want)
	}
	if lines[1] != "" {
		t.Fatalf("usage line 2 = %q, want an empty line", lines[1])
	}
	if lines[2] != "commands:" {
		t.Fatalf("usage line 3 = %q, want %q", lines[2], "commands:")
	}
	var names []string
	for i, line := range lines[3:] {
		m := testCommandLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("usage line %d = %q is not a command line (two spaces, name, summary)", i+4, line)
		}
		names = append(names, m[1])
	}
	return names
}
