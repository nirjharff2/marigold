package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"marigold/internal/obs"
	"marigold/internal/queue"
	"marigold/internal/store"
)

// defaultWorkerQueues is the value of -queues when the flag is absent: the
// queues the product uses.
const defaultWorkerQueues = "agent,render,ingest"

// workerCall is what the arguments of worker ask for.
type workerCall struct {
	id     string   // the name of the worker in jobs.locked_by
	queues []string // the queues it claims from, at least one
}

// runWorker is the subcommand worker: it runs one queue worker and the outbox
// relay until ctx ends or the process receives SIGINT or SIGTERM. It parses args
// before it reads its configuration through getenv, and returns the exit code:
// 0 after a clean stop, 1 runtime failure, 2 usage error.
func runWorker(ctx context.Context, args []string, _, stderr io.Writer, getenv func(string) string) int {
	call, code, ok := parseWorker(args, stderr)
	if !ok {
		return code
	}

	cfg, err := LoadConfig(getenv)
	if err != nil {
		say(stderr, err.Error()+"\n")
		return exitFailure
	}
	if cfg.DatabaseURL.Reveal() == "" {
		say(stderr, "marigold worker: "+envDatabaseURL+" is not set\n")
		return exitFailure
	}
	// The text of an error of Open holds no part of the URL.
	db, err := store.Open(ctx, cfg.DatabaseURL.Reveal(), store.Options{})
	if err != nil {
		return workerFailed(stderr, err)
	}
	// The worker and the relay have stopped by then; a pool that does not
	// close cleanly changes nothing they did.
	defer func() { _ = db.Close() }()

	version, err := store.NewMigrator(db).Version(ctx)
	if err != nil {
		return workerFailed(stderr, err)
	}
	if version < store.LatestVersion() {
		return workerFailed(stderr, errors.New(`the database schema is not up to date: run "marigold migrate up"`))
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
	// No handler is registered here: the phases that own a job kind add it.
	worker := queue.NewWorker(queue.New(db, queue.Config{}), call.id, log, call.queues...)
	relay := queue.NewRelay(db, logPublisher{log: log}, log)

	log.InfoContext(ctx, "worker started", "worker", call.id, "queues", strings.Join(call.queues, ","))
	var (
		wg        sync.WaitGroup
		workerErr error
	)
	wg.Go(func() { workerErr = worker.Run(ctx) })
	// Relay.Run returns nil for every way its context ends.
	wg.Go(func() { _ = relay.Run(ctx) })
	wg.Wait()
	if workerErr != nil {
		return workerFailed(stderr, workerErr)
	}
	log.InfoContext(ctx, "worker stopped", "worker", call.id)
	return exitOK
}

// parseWorker parses the arguments of worker. It reports whether worker may go
// on. When it may not, what is wrong and the usage of worker are on stderr and
// code is the exit code: 0 after -h, -help or --help, 2 after a usage error.
func parseWorker(args []string, stderr io.Writer) (call workerCall, code int, ok bool) {
	usageError := func(message string) (workerCall, int, bool) {
		// The arguments are not echoed: they are whatever the caller typed.
		say(stderr, "marigold worker: "+message+"\n"+workerUsage())
		return workerCall{}, exitUsage, false
	}

	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { say(stderr, workerUsage()) }
	id := fs.String("id", "", "the name of this worker in jobs.locked_by")
	queues := fs.String("queues", defaultWorkerQueues, "the queues to work, comma-separated")
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return workerCall{}, exitOK, false
	case err != nil:
		// The flag package has written its message and the usage.
		return workerCall{}, exitUsage, false
	case fs.NArg() > 0:
		return usageError("unexpected argument")
	}

	call.queues = strings.Split(*queues, ",")
	for _, name := range call.queues {
		if name == "" || len(name) > queue.MaxNameLen {
			return usageError("-queues holds an invalid queue name")
		}
	}
	call.id = *id
	if call.id == "" {
		call.id = defaultWorkerID()
	}
	return call, exitOK, true
}

// defaultWorkerID returns the id of a worker started without -id: the host name,
// or "worker" when the system does not tell it, a hyphen and the process id.
func defaultWorkerID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "worker"
	}
	return host + "-" + strconv.Itoa(os.Getpid())
}

// workerUsage returns the usage text of worker: one line per flag.
func workerUsage() string {
	flags := [...]struct{ syntax, summary string }{
		{"-id name", "the name of this worker in jobs.locked_by; the host name and the process id when absent"},
		{"-queues a,b,c", "the queues to work, comma-separated; " + defaultWorkerQueues + " when absent"},
	}
	text := []byte("usage: marigold worker\n")
	for _, f := range flags {
		text = fmt.Appendf(text, "  %-17s %s\n", f.syntax, f.summary)
	}
	return string(text)
}

// workerFailed writes the line of a runtime failure to stderr and returns the
// exit code of one.
func workerFailed(stderr io.Writer, err error) int {
	say(stderr, "marigold worker: "+err.Error()+"\n")
	return exitFailure
}

// logPublisher is the publisher of the worker process until the event hub
// exists: it logs the topic of every outbox event and delivers it to nobody.
type logPublisher struct {
	log *slog.Logger
}

// Publish logs the topic at level DEBUG. The payload is never logged.
func (p logPublisher) Publish(ctx context.Context, topic string, _ []byte) error {
	p.log.DebugContext(ctx, "outbox event", "topic", topic)
	return nil
}
