package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"marigold/internal/auth"
	"marigold/internal/auth/otp"
	"marigold/internal/httpx"
	"marigold/internal/obs"
	"marigold/internal/queue"
	"marigold/internal/store"
)

// runServe is the subcommand serve: it runs the HTTP server, and with -all also
// one queue worker and the outbox relay, until ctx ends or the process receives
// SIGINT or SIGTERM. It parses args before it reads its configuration through
// getenv, and returns the exit code: 0 after a clean stop, 1 runtime failure,
// 2 usage error.
func runServe(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	all, code, ok := parseServe(args, stderr)
	if !ok {
		return code
	}

	cfg, err := LoadConfig(getenv)
	if err != nil {
		say(stderr, err.Error()+"\n")
		return exitFailure
	}
	if cfg.DatabaseURL.Reveal() == "" {
		say(stderr, "marigold serve: "+envDatabaseURL+" is not set\n")
		return exitFailure
	}
	// The text of an error of Open holds no part of the URL.
	db, err := store.Open(ctx, cfg.DatabaseURL.Reveal(), store.Options{})
	if err != nil {
		return serveFailed(stderr, err)
	}
	// Everything that used the pool has stopped by then; a pool that does
	// not close cleanly changes nothing it did.
	defer func() { _ = db.Close() }()

	version, err := store.NewMigrator(db).Version(ctx)
	if err != nil {
		return serveFailed(stderr, err)
	}
	if version < store.LatestVersion() {
		return serveFailed(stderr, errors.New(`the database schema is not up to date: run "marigold migrate up"`))
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The first signal asks for a clean stop. The default handling is back
	// as soon as it arrived, so that a second signal ends the process.
	restored := context.AfterFunc(ctx, stop)
	defer restored()

	log := obs.NewLogger(stderr, obs.Options{
		Level:   cfg.LogLevel,
		Format:  cfg.LogFormat,
		Service: "marigold",
		Version: moduleVersion(),
	})
	// Until a provider is wired, codes are delivered to nobody.
	identity := auth.New(db, otp.NewRecorder(), auth.Config{})
	server := httpx.New(httpx.Config{Addr: cfg.Addr, ShutdownGrace: cfg.ShutdownGrace}, log, identity, db.PingContext)
	httpx.RegisterAuth(server, identity)

	// The first part that fails stops the others.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	log.InfoContext(ctx, "serve started", "all", all)
	var (
		wg        sync.WaitGroup
		serverErr error
		workerErr error
	)
	wg.Go(func() {
		if serverErr = server.Run(ctx); serverErr != nil {
			cancel()
		}
	})
	if all {
		// What worker runs with its default flags. No handler is registered
		// here: the phases that own a job kind add it.
		worker := queue.NewWorker(queue.New(db, queue.Config{}), defaultWorkerID(), log, strings.Split(defaultWorkerQueues, ",")...)
		relay := queue.NewRelay(db, logPublisher{log: log}, log)
		wg.Go(func() {
			if workerErr = worker.Run(ctx); workerErr != nil {
				cancel()
			}
		})
		// Relay.Run returns nil for every way its context ends.
		wg.Go(func() { _ = relay.Run(ctx) })
	}
	wg.Wait()
	if err := cmp.Or(serverErr, workerErr); err != nil {
		return serveFailed(stderr, err)
	}
	log.InfoContext(ctx, "serve stopped")
	return exitOK
}

// parseServe parses the arguments of serve. It reports whether serve may go on.
// When it may not, what is wrong and the usage of serve are on stderr and code
// is the exit code: 0 after -h, -help or --help, 2 after a usage error.
func parseServe(args []string, stderr io.Writer) (all bool, code int, ok bool) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { say(stderr, serveUsage()) }
	fs.BoolVar(&all, "all", false, "also run a job worker and the outbox relay in this process")
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return false, exitOK, false
	case err != nil:
		// The flag package has written its message and the usage.
		return false, exitUsage, false
	case fs.NArg() > 0:
		// The arguments are not echoed: they are whatever the caller typed.
		say(stderr, "marigold serve: unexpected argument\n"+serveUsage())
		return false, exitUsage, false
	}
	return all, exitOK, true
}

// serveUsage returns the usage text of serve: one line per flag.
func serveUsage() string {
	return "usage: marigold serve\n" +
		fmt.Sprintf("  %-17s %s\n", "-all", "also run a job worker and the outbox relay in this process")
}

// serveFailed writes the line of a runtime failure to stderr and returns the
// exit code of one.
func serveFailed(stderr io.Writer, err error) int {
	say(stderr, "marigold serve: "+err.Error()+"\n")
	return exitFailure
}
