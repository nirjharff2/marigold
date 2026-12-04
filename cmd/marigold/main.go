// Command marigold is the single Marigold binary. Its subcommands are registered
// in commands and dispatched by run.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
)

// The exit codes of run.
const (
	exitOK      = 0 // success
	exitFailure = 1 // runtime failure
	exitUsage   = 2 // usage error
)

// main is the process entry point. Its whole body is
// os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, os.Getenv)).
func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

// run executes one marigold invocation and returns the process exit code:
// 0 success, 1 runtime failure, 2 usage error. args excludes the program name.
// It writes only to stdout and stderr, reads the environment only through getenv,
// and never calls os.Exit.
//
// With no arguments or an unknown subcommand it writes the usage text to stderr
// and returns 2. "version" writes "marigold <module version> <Go version>" to
// stdout. "help", also selected by -h, -help or --help as the first argument,
// writes the usage text to stderr and returns 0.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		say(stderr, usage())
		return exitUsage
	}
	name := args[0]
	switch name {
	case "-h", "-help", "--help":
		name = "help"
	}
	for _, c := range commands() {
		if c.name == name {
			return c.run(ctx, args[1:], stdout, stderr, getenv)
		}
	}
	// The argument is not echoed: it is whatever the caller typed.
	say(stderr, "marigold: unknown subcommand\n"+usage())
	return exitUsage
}

// command is one registered subcommand.
type command struct {
	name    string
	summary string // its line of the usage text
	// run receives what run received, without the name of the subcommand,
	// and returns the exit code. It parses args before it does anything
	// else, and only then reads its configuration through getenv: asking
	// a subcommand for its usage needs no valid environment.
	run func(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int
}

// commands returns the registered subcommands. They are listed in ascending
// order of their names, which is the order of the usage text.
func commands() []command {
	return []command{
		{name: "help", summary: "show this text", run: runHelp},
		{name: "migrate", summary: "apply, revert or report the database migrations", run: runMigrate},
		{name: "serve", summary: "run the HTTP server; with -all also the worker and the relay", run: runServe},
		{name: "version", summary: "print the module version and the Go version", run: runVersion},
		{name: "worker", summary: "run the job worker and the outbox relay", run: runWorker},
	}
}

// usage returns the usage text of marigold: one line per registered subcommand.
func usage() string {
	text := []byte("usage: marigold <command> [arguments]\n\ncommands:\n")
	for _, c := range commands() {
		text = fmt.Appendf(text, "  %-10s %s\n", c.name, c.summary)
	}
	return string(text)
}

// say writes text to stderr.
func say(stderr io.Writer, text string) {
	// A stderr that cannot be written leaves no place to report it, and the
	// exit code of the invocation stands.
	_, _ = io.WriteString(stderr, text)
}

// noArguments parses the arguments of the subcommand name, which defines no
// flag and takes no positional argument. It reports whether the subcommand may
// go on. When it may not, the usage of the subcommand is on stderr and code is
// the exit code: 0 after -h, -help or --help, 2 after a flag error or a
// positional argument.
func noArguments(name string, args []string, stderr io.Writer) (code int, ok bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { say(stderr, "usage: marigold "+name+"\n") }
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return exitOK, false
	case err != nil:
		// The flag package has written its message and the usage.
		return exitUsage, false
	case fs.NArg() > 0:
		say(stderr, "marigold "+name+": unexpected argument\n")
		fs.Usage()
		return exitUsage, false
	}
	return exitOK, true
}

// runHelp is the subcommand help: it writes the usage text to stderr.
func runHelp(_ context.Context, args []string, _, stderr io.Writer, _ func(string) string) int {
	if code, ok := noArguments("help", args, stderr); !ok {
		return code
	}
	say(stderr, usage())
	return exitOK
}

// runVersion is the subcommand version: it writes the version of the main
// module and the Go version to stdout.
func runVersion(_ context.Context, args []string, stdout, stderr io.Writer, _ func(string) string) int {
	if code, ok := noArguments("version", args, stderr); !ok {
		return code
	}
	if _, err := fmt.Fprintf(stdout, "marigold %s %s\n", moduleVersion(), runtime.Version()); err != nil {
		say(stderr, fmt.Sprintf("marigold version: %v\n", err))
		return exitFailure
	}
	return exitOK
}

// moduleVersion returns the version of the main module as the build recorded
// it, or "(devel)" when the build recorded none.
func moduleVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
