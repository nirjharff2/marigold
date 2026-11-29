// Command marigold is the single Marigold binary. Its subcommands are dispatched
// by run; this phase registers help and version.
package main

import (
	"context"
	"io"
)

// main is the process entry point. Its whole body is
// os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, os.Getenv)).
func main() {
	panic("harness:stub phase-00")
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
	panic("harness:stub phase-00")
}
