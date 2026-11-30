package main

import (
	"context"
	"io"
)

// runMigrate is the subcommand migrate: "up" applies every pending migration,
// "down [-steps N]" reverts the newest N, "version" prints the recorded version.
// It parses args before it reads its configuration through getenv, and returns the
// exit code: 0 success, 1 runtime failure, 2 usage error.
func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	panic("harness:stub phase-01")
}
