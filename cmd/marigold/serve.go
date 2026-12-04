package main

import (
	"context"
	"io"
)

// runServe is the subcommand serve: it runs the HTTP server, and with -all also
// one queue worker and the outbox relay, until ctx ends or the process receives
// SIGINT or SIGTERM. It parses args before it reads its configuration through
// getenv, and returns the exit code: 0 after a clean stop, 1 runtime failure,
// 2 usage error.
func runServe(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	panic("harness:stub phase-03")
}
