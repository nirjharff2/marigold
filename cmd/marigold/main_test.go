package main

import (
	"bytes"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

// testModuleVersion returns the module version the way the contract defines
// it: the version of the main module in the build information, or "(devel)"
// when there is none.
func testModuleVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// AC-00-1: run with "version" prints "marigold <module version> <Go version>"
// as one line to stdout, nothing to stderr, and returns 0.
func TestRunVersionPrintsTheModuleAndGoVersion(t *testing.T) {
	want := "marigold " + testModuleVersion() + " " + runtime.Version() + "\n"
	res := testRun(t, testEnvEmpty, "version")
	if res.code != 0 {
		t.Errorf("run(version) returned %d, want 0", res.code)
	}
	if res.stdout != want {
		t.Errorf("run(version) wrote %q to stdout, want %q", res.stdout, want)
	}
	if res.stderr != "" {
		t.Errorf("run(version) wrote %q to stderr, want nothing", res.stderr)
	}
}

// AC-00-1: without arguments run writes the usage text to stderr, nothing to
// stdout, and returns 2.
func TestRunWithoutArgumentsWritesUsageAndReturns2(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"nil arguments", nil},
		{"empty arguments", []string{}},
	}
	usage := testUsage(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), tc.args, &stdout, &stderr, testEnvEmpty)
			if code != 2 {
				t.Errorf("run returned %d, want 2", code)
			}
			if stdout.Len() != 0 {
				t.Errorf("run wrote %q to stdout, want nothing", stdout.String())
			}
			if !strings.HasPrefix(stderr.String(), testUsageHeader) {
				t.Errorf("stderr = %q, want it to begin with %q", stderr.String(), testUsageHeader)
			}
			if stderr.String() != usage {
				t.Errorf("stderr = %q, want the same usage text on every call: %q", stderr.String(), usage)
			}
		})
	}
}

// AC-00-1: a first argument that selects no subcommand writes the line
// "marigold: unknown subcommand" and then the usage text to stderr, nothing to
// stdout, and returns 2. Subcommands are selected by exact, case-sensitive
// comparison, and the argument itself is not written.
func TestRunUnknownSubcommandWritesUsageAndReturns2(t *testing.T) {
	usage := testUsage(t)
	want := "marigold: unknown subcommand\n" + usage
	tests := []struct {
		name   string
		args   []string
		absent string // must not occur in stderr; "" when the usage text may hold it
	}{
		{"a name no phase registers", []string{"frobnicate"}, "frobnicate"},
		{"another name no phase registers", []string{"zz-loud-7f3a"}, "zz-loud-7f3a"},
		{"an unregistered name before a registered one", []string{"frobnicate", "version"}, "frobnicate"},
		{"an unregistered name before -h", []string{"frobnicate", "-h"}, "frobnicate"},
		{"a registered name in upper case", []string{"VERSION"}, ""},
		{"a registered name capitalised", []string{"Help"}, ""},
		{"a registered name with a trailing space", []string{"version "}, ""},
		{"a registered name with a leading space", []string{" help"}, ""},
		{"the flag -v", []string{"-v"}, ""},
		{"the flag --version", []string{"--version"}, ""},
		{"the flag -H", []string{"-H"}, ""},
		{"the flag --h", []string{"--h"}, ""},
		{"the empty string", []string{""}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := testRun(t, testEnvEmpty, tc.args...)
			if res.code != 2 {
				t.Errorf("run(%q) returned %d, want 2", tc.args, res.code)
			}
			if res.stdout != "" {
				t.Errorf("run(%q) wrote %q to stdout, want nothing", tc.args, res.stdout)
			}
			if res.stderr != want {
				t.Errorf("run(%q) wrote %q to stderr, want %q", tc.args, res.stderr, want)
			}
			if tc.absent != "" && strings.Contains(res.stderr, tc.absent) {
				t.Errorf("run(%q) echoed its argument on stderr: %q", tc.args, res.stderr)
			}
		})
	}
}

// AC-00-9: help, -h, -help and --help as the only argument return 0, write
// nothing to stdout and write to stderr exactly the usage text that a call
// without arguments writes.
func TestRunHelpWritesTheUsageTextAndReturns0(t *testing.T) {
	usage := testUsage(t)
	for _, arg := range []string{"help", "-h", "-help", "--help"} {
		t.Run(arg, func(t *testing.T) {
			res := testRun(t, testEnvEmpty, arg)
			if res.code != 0 {
				t.Errorf("run(%s) returned %d, want 0", arg, res.code)
			}
			if res.stdout != "" {
				t.Errorf("run(%s) wrote %q to stdout, want nothing", arg, res.stdout)
			}
			if res.stderr != usage {
				t.Errorf("run(%s) wrote %q to stderr, want the usage text %q", arg, res.stderr, usage)
			}
		})
	}
}

// AC-00-9: the usage text is the header, an empty line, "commands:" and then
// command lines only; the command block lists help and version once each, the
// names in ascending byte order, each line formatted as "  %-10s %s".
func TestRunUsageListsHelpAndVersionInAscendingOrder(t *testing.T) {
	usage := testUsage(t)
	names := testUsageCommands(t, usage)

	for _, want := range []string{"help", "version"} {
		n := 0
		for _, name := range names {
			if name == want {
				n++
			}
		}
		if n != 1 {
			t.Errorf("the command block lists %q %d times, want once; names: %q", want, n, names)
		}
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Errorf("command names are not in strictly ascending byte order: %q before %q in %q", names[i-1], names[i], names)
		}
	}

	summaries := []struct{ name, summary string }{
		{"help", "show this text"},
		{"version", "print the module version and the Go version"},
	}
	for _, s := range summaries {
		line := fmt.Sprintf("  %-10s %s\n", s.name, s.summary)
		if !strings.Contains(usage, "\n"+line) {
			t.Errorf("usage text lacks the line %q:\n%s", line, usage)
		}
	}
}

// AC-00-9: every name that the usage text lists is a registered subcommand:
// "<name> -h" returns 0 with that subcommand's usage on stderr and nothing on
// stdout, while an unregistered name followed by -h is a usage error.
func TestRunUsageListsOnlyRegisteredSubcommands(t *testing.T) {
	names := testUsageCommands(t, testUsage(t))
	if len(names) == 0 {
		t.Fatal("the usage text lists no subcommand")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			res := testRun(t, testEnvEmpty, name, "-h")
			if res.code != 0 {
				t.Errorf("run(%s -h) returned %d, want 0: the usage text lists %q, so it must be registered", name, res.code, name)
			}
			if res.stdout != "" {
				t.Errorf("run(%s -h) wrote %q to stdout, want nothing", name, res.stdout)
			}
			if want := "usage: marigold " + name + "\n"; !strings.HasPrefix(res.stderr, want) {
				t.Errorf("run(%s -h) wrote %q to stderr, want it to begin with %q", name, res.stderr, want)
			}
		})
	}
	if res := testRun(t, testEnvEmpty, "frobnicate", "-h"); res.code != 2 {
		t.Errorf("run(frobnicate -h) returned %d, want 2: frobnicate is not registered", res.code)
	}
}

// AC-00-10: after help and after version, each of -h, -help and --help returns
// 0 with exactly that subcommand's usage on stderr and nothing on stdout. The
// spellings -h, -help and --help of help itself take flags the same way.
func TestRunSubcommandHelpFlagWritesItsUsage(t *testing.T) {
	tests := []struct {
		selector string // first argument
		name     string // the subcommand it selects
	}{
		{"help", "help"},
		{"version", "version"},
		{"-h", "help"},
		{"-help", "help"},
		{"--help", "help"},
	}
	for _, tc := range tests {
		for _, flag := range []string{"-h", "-help", "--help"} {
			t.Run(tc.selector+" "+flag, func(t *testing.T) {
				res := testRun(t, testEnvEmpty, tc.selector, flag)
				if res.code != 0 {
					t.Errorf("run(%s %s) returned %d, want 0", tc.selector, flag, res.code)
				}
				if res.stdout != "" {
					t.Errorf("run(%s %s) wrote %q to stdout, want nothing", tc.selector, flag, res.stdout)
				}
				if want := "usage: marigold " + tc.name + "\n"; res.stderr != want {
					t.Errorf("run(%s %s) wrote %q to stderr, want %q", tc.selector, flag, res.stderr, want)
				}
			})
		}
	}
}

// AC-00-10: help and version take no positional argument. One returns 2 with
// the line "marigold <name>: unexpected argument" and that subcommand's usage
// on stderr, and nothing on stdout. "-h extra" is that error of help.
func TestRunSubcommandRejectsAPositionalArgument(t *testing.T) {
	tests := []struct {
		args []string
		name string // the subcommand whose usage is written
	}{
		{[]string{"help", "extra"}, "help"},
		{[]string{"version", "extra"}, "version"},
		{[]string{"help", "version"}, "help"},
		{[]string{"version", "version"}, "version"},
		{[]string{"version", "zz-loud-7f3a"}, "version"},
		{[]string{"-h", "extra"}, "help"},
		{[]string{"-help", "extra"}, "help"},
		{[]string{"--help", "extra"}, "help"},
	}
	for _, tc := range tests {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			res := testRun(t, testEnvEmpty, tc.args...)
			if res.code != 2 {
				t.Errorf("run(%q) returned %d, want 2", tc.args, res.code)
			}
			if res.stdout != "" {
				t.Errorf("run(%q) wrote %q to stdout, want nothing", tc.args, res.stdout)
			}
			want := "marigold " + tc.name + ": unexpected argument\nusage: marigold " + tc.name + "\n"
			if res.stderr != want {
				t.Errorf("run(%q) wrote %q to stderr, want %q", tc.args, res.stderr, want)
			}
		})
	}
}

// AC-00-10: help and version define no flag. An undefined flag returns 2;
// stderr holds the message of the flag package and ends with that subcommand's
// usage; nothing is written to stdout.
func TestRunSubcommandRejectsAnUndefinedFlag(t *testing.T) {
	for _, name := range []string{"help", "version"} {
		for _, flag := range []string{"-bogus", "--bogus", "-v", "-n=1"} {
			t.Run(name+" "+flag, func(t *testing.T) {
				res := testRun(t, testEnvEmpty, name, flag)
				if res.code != 2 {
					t.Errorf("run(%s %s) returned %d, want 2", name, flag, res.code)
				}
				if res.stdout != "" {
					t.Errorf("run(%s %s) wrote %q to stdout, want nothing", name, flag, res.stdout)
				}
				usage := "usage: marigold " + name + "\n"
				message, ok := strings.CutSuffix(res.stderr, usage)
				if !ok {
					t.Fatalf("run(%s %s) wrote %q to stderr, want it to end with %q", name, flag, res.stderr, usage)
				}
				// The wording belongs to the flag package; only its presence
				// on lines of its own before the usage is fixed.
				if message == "" || !strings.HasSuffix(message, "\n") {
					t.Errorf("run(%s %s) wrote %q before the usage, want the flag package's message on its own line", name, flag, message)
				}
			})
		}
	}
}

// AC-00-11: version, help, the call without arguments, the call with an
// unknown subcommand and the flag paths of a subcommand write the same bytes
// and return the same values under an empty environment and under one whose
// getenv answers every name with the same unusable text.
func TestRunDoesNotDependOnTheEnvironment(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"version", []string{"version"}, 0},
		{"help", []string{"help"}, 0},
		{"-h", []string{"-h"}, 0},
		{"no arguments", nil, 2},
		{"unknown subcommand", []string{"frobnicate"}, 2},
		{"help of a subcommand", []string{"version", "-h"}, 0},
		{"positional argument", []string{"help", "extra"}, 2},
		{"undefined flag", []string{"version", "-bogus"}, 2},
	}
	loud := testEnvConst("zz-invalid")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			quiet := testRun(t, testEnvEmpty, tc.args...)
			noisy := testRun(t, loud, tc.args...)
			if quiet.code != tc.code {
				t.Errorf("run(%q) returned %d under an empty environment, want %d", tc.args, quiet.code, tc.code)
			}
			if noisy.code != quiet.code {
				t.Errorf("run(%q) returned %d under an unusable environment and %d under an empty one", tc.args, noisy.code, quiet.code)
			}
			if noisy.stdout != quiet.stdout {
				t.Errorf("run(%q) stdout depends on the environment: %q and %q", tc.args, noisy.stdout, quiet.stdout)
			}
			if noisy.stderr != quiet.stderr {
				t.Errorf("run(%q) stderr depends on the environment: %q and %q", tc.args, noisy.stderr, quiet.stderr)
			}
			if strings.Contains(noisy.stdout+noisy.stderr, "zz-invalid") {
				t.Errorf("run(%q) wrote a value of the environment: stdout %q, stderr %q", tc.args, noisy.stdout, noisy.stderr)
			}
		})
	}
}

// AC-00-11: version returns 1 when stdout cannot be written.
func TestRunVersionReturns1WhenStdoutFails(t *testing.T) {
	tests := []struct {
		name   string
		stderr io.Writer
	}{
		{"stderr works", new(bytes.Buffer)},
		{"stderr fails too", testBrokenWriter{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code := run(t.Context(), []string{"version"}, testBrokenWriter{}, tc.stderr, testEnvEmpty)
			if code != 1 {
				t.Errorf("run(version) with a failing stdout returned %d, want 1", code)
			}
		})
	}
}

// AC-00-11: a stderr that cannot be written changes no return value: the call
// without arguments still returns 2 and help still returns 0, and so do the
// other paths that write to stderr. Nothing leaks to stdout instead.
func TestRunReturnValueSurvivesAFailingStderr(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"no arguments", nil, 2},
		{"help", []string{"help"}, 0},
		{"-h", []string{"-h"}, 0},
		{"-help", []string{"-help"}, 0},
		{"--help", []string{"--help"}, 0},
		{"unknown subcommand", []string{"frobnicate"}, 2},
		{"help of a subcommand", []string{"version", "-h"}, 0},
		{"positional argument", []string{"help", "extra"}, 2},
		{"undefined flag", []string{"version", "-bogus"}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout bytes.Buffer
			code := run(t.Context(), tc.args, &stdout, testBrokenWriter{}, testEnvEmpty)
			if code != tc.code {
				t.Errorf("run(%q) with a failing stderr returned %d, want %d", tc.args, code, tc.code)
			}
			if stdout.Len() != 0 {
				t.Errorf("run(%q) with a failing stderr wrote %q to stdout, want nothing", tc.args, stdout.String())
			}
		})
	}

	t.Run("version does not need stderr", func(t *testing.T) {
		var stdout bytes.Buffer
		code := run(t.Context(), []string{"version"}, &stdout, testBrokenWriter{}, testEnvEmpty)
		if code != 0 {
			t.Errorf("run(version) with a failing stderr returned %d, want 0", code)
		}
		if want := "marigold " + testModuleVersion() + " " + runtime.Version() + "\n"; stdout.String() != want {
			t.Errorf("run(version) with a failing stderr wrote %q to stdout, want %q", stdout.String(), want)
		}
	})
}
