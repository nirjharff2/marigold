# Marigold constitution

Marigold is an AI design studio for wedding invitation cards: one Go 1.27 module, one static binary (`marigold serve | worker | migrate | ingest | eval`), PostgreSQL for everything. The blueprint is `docs/index.html`.

## Authority

1. `docs/index.html` decides behaviour.
2. `harness/PLAN.md` decides scope, order and names.
3. `harness/specs/phase-NN.md` is the locked contract of the phase in flight.
4. This file decides how code is written.

`go run ./harness/scripts verify` enforces the rules below in code. `go run ./harness/scripts verify -explain` prints them exactly. When prose and the verifier disagree, the verifier wins and the prose is the bug.

## Dependency budget

Allowed: the Go standard library, `golang.org/x/*`, `github.com/jackc/pgx/v5` (imported only under `internal/store`, `internal/queue`, `cmd`, `e2e`), `github.com/go-text/typesetting` (imported only under `internal/render`).

Forbidden: web frameworks and routers, ORMs and query builders, migration tools, agent frameworks and model or MCP SDKs, DI containers, CLI and config frameworks, YAML libraries, logging, UUID, JSON and test libraries, brokers and caches, PDF and graphics libraries. No `replace`, no `tool` directive, no `go.work`, no `vendor/`. A new dependency is a human decision recorded in the blueprint, never an agent's.

## Planes

Dependencies point downwards only. A package imports its own plane and the planes beneath it. Inside a plane it imports the same or a lower tier.

| Plane | Packages (highest tier first) |
|---|---|
| Composition root | `cmd/marigold`, `e2e` |
| A · Surfaces | `web`, `internal/mcp` |
| B · Edge | `internal/httpx`, `internal/auth` |
| C · Core | `studio` · `agent` · `gate`, `press`, `ingest` · `tool`, `preflight`, `kg`, `contextx` · `render`, `hook`, `memory`, `retrieve`, `graph` · `carddoc`, `llm`, `chain`, `skill` |
| D · Platform | `queue`, `eval` · `store` · `obs` |
| E · Data | `skills`, `packs`, `evals` (embedded content, no logic) |

- `internal/studio` is the application layer: it owns transactions and authorisation, and nothing in the core imports it.
- Pure packages have an allowlist of internal imports: `carddoc` and `chain` import nothing; `render` imports `carddoc`; `preflight` imports `carddoc` and `render`; `llm` imports `obs`; `graph` imports `obs` and `store`.
- To use something from a higher tier, declare a small interface where it is consumed and let `cmd/marigold` pass the implementation in. Never move code down to dodge the rule.
- New packages are not created outside this map.

## Domain invariants

1. **Facts are data, not prose.** Names, dates and venues live in the encrypted `facts` table, are confirmed by a person at gate G2, and are hashed with SHA-256. Everywhere else they are `fact:<key>` references plus the hash. A fact value never appears in a CardDoc, a prompt, a log line, a span, an error, a checkpoint, an event or a test fixture outside `_test.go` files and `evals/briefs`.
2. **`graph:"once"`.** The locked facts in run state are written once. A second write is an engine error.
3. **The model edits a document, never pixels.** A CardDoc changes only through `carddoc.Apply` with a typed patch and `base_version`. A stale version is a conflict, not a merge. Chat and drag use the same patch.
4. **Text nodes bind.** A text node has exactly one of `bind: "fact:<key>"` and `copy: "copy.<id>"`. No type that can bind may carry literal text.
5. **Printing is a compiler.** Resolve → shape → lay out → outline → display list → SVG, PDF/X-4, PNG. No model, no clock, no randomness, no environment. Identical input gives identical bytes. Text is outlined: no font travels.
6. **Code decides what code can decide.** Schema, licences, bleed, ink and line weights are checked in Go. Preflight has twelve checks, always all twelve.
7. **Gates block.** A red gate sends the run backwards. Four decisions always belong to a person: the facts (G2), the proof (G7), the payment (G8), the press acceptance (G9).
8. **Hooks enforce.** Policy that must always hold is a hook, not a prompt: allowlists, budgets, licence caps, fact immutability.
9. **The studio works without the model.** Everything by hand keeps working when no provider is configured.
10. **Exactly 29 tables**, those of sheet 13, created only by migrations.

## Go 1.27 idioms

- HTTP: `http.NewServeMux` with literal `"METHOD /path/{id}"` patterns, `r.PathValue`, middleware as `func(http.Handler) http.Handler`, `http.NewCrossOriginProtection`, `http.NewResponseController` for streaming, an explicit `http.Server` with timeouts and graceful `Shutdown`.
- JSON: `encoding/json/v2` and `jsontext`. External input: `json.RejectUnknownMembers(true)`. Stored or hashed output: `json.Deterministic(true)`. Optional members: `omitzero`. Raw values: `jsontext.Value`.
- Identifiers: `uuid.NewV7()` from the standard `uuid` package.
- SQL: `database/sql`, constant queries, `$n` placeholders, `…Context` methods, `store.InTx` for transactions.
- Logs and metrics: `log/slog` through `obs.NewLogger`, `expvar`, `pprof` mounted by `obs.RegisterPprof`.
- Concurrency: one `context.Context` from the request to the last call; `sync.WaitGroup.Go`; `golang.org/x/sync/semaphore` for bounded fan-out; `golang.org/x/time/rate` for backpressure; `signal.NotifyContext` for shutdown. Every goroutine has an owner that waits for it.
- Files an agent or a tenant can name go through `os.Root`.
- Generic methods are allowed where they read better (`Step.Then`, `Store.Get[T]`). `iter.Seq` for streams of rows and events. `for range n`. `errors.Join`.
- Clocks, randomness and environment are injected: `Now func() time.Time`, `Jitter func() float64`, `getenv func(string) string`. Only `cmd/marigold` reads the process environment.
- Constructors take their dependencies as arguments. No package-level mutable state, no `init` wiring, no service locators.

## Errors

- Expected failures are values: exported sentinels (`var ErrX = errors.New("pkg: …")`) or typed errors, wrapped with `%w`, tested with `errors.Is` and `errors.As`.
- Add context once, at the boundary that knows it: `fmt.Errorf("claim job %s: %w", id, err)`. Do not log and return the same error.
- Never `panic` for input, I/O or state. Never discard an error silently; a deliberate discard is `_ =` with a reason.
- HTTP errors are `application/problem+json` with a stable `code`. Tool errors are returned to the model as the tool result, with the reason.
- An error string never contains a fact value, a secret, a DSN, or user wording.

## SQL

- Migrations: `internal/store/migrations/NNNN_name.up.sql` and `.down.sql`, contiguous from `0001`. Every up has a down that drops what it created. Extensions are created `WITH SCHEMA public` and never dropped.
- A state change and the job or event that announces it commit in one transaction (queue, outbox). Every `POST` and every node side effect carries an idempotency key.
- Dynamic SQL is forbidden. The rare identifier that cannot be a parameter needs `// verify:allow-dynamic-sql <reason>` on the line above, and an allowlist check in code.
- Licence, tenancy and namespace conditions are predicates inside the query, never filters applied afterwards.

## Tests

- Standard `testing` only. Table-driven. Test through the exported API.
- `testing/synctest` for timeouts, retries, backoff and anything that waits. No `time.Sleep` to wait for another goroutine.
- Fuzz every parser and the patch engine, with a seed corpus. Golden files for renders, under `testdata/golden/`, rewritten with `-update`.
- Database tests use `storetest.DB(t)`. No test reaches the network. `-race` everywhere.
- Each acceptance criterion `AC-NN-k` is named in the doc comment of the test that proves it.

## Forbidden patterns

- `encoding/json` v1, `log`, `io/ioutil`, `math/rand` v1, `unsafe`, cgo, `plugin`; `os/exec` outside tests.
- `http.DefaultServeMux`, `http.HandleFunc`, `http.ListenAndServe`, `http.DefaultClient`, `http.Get`, `http.NewRequest` without a context, `context.TODO`.
- `os.Exit` and `fmt.Print*` outside `cmd/`.
- `time.Now`, `os.Getenv` or randomness in `carddoc`, `render`, `preflight`.
- Query strings built with `fmt.Sprintf`, concatenation or a builder. `CREATE TABLE` in Go, except the migrator's own bookkeeping table.
- A literal fact reference such as `"fact:bride"`, or Bangla, Devanagari or Arabic-script text, in `carddoc` or `render` source.
- Stubs, placeholders, `TODO: implement`, mocks standing in for production code, commented-out code.
- Interfaces declared next to their only implementation "for testing". Declare them where they are consumed.

## Working here

- The harness runs each phase as four isolated sessions: `spec-compiler`, `test-writer`, `builder`, `arch-auditor` (`.claude/agents/`). Each ends at a gate that is pure code: `go run ./harness/scripts gate <spec|tests|build|audit> NN`.
- Locked during implementation: `docs/`, `CLAUDE.md`, `.claude/`, `harness/` (except `harness/work/`), the phase specification, and every test and fixture written by the test-writer (`harness/locks/phase-NN.json`). Hooks deny edits to them and the runner restores them.
- Only the runner commits. Agents never run `git commit`, `git reset`, `git checkout`, `git stash` or `git push`.
- Before writing Go, read `.claude/skills/go-stdlib-craft/SKILL.md`. Then the skill for the area: `carddoc-print-engine` (carddoc, render, preflight, pdfx), `pregel-graph-runtime` (graph, checkpoints, the run graph), `sql-postgres-pgvector` (store, queue, retrieval, kg, memory).
- Useful commands: `go run ./harness/scripts plan show NN`, `go run ./harness/scripts api ./internal/graph`, `go run ./harness/scripts verify -checks static`.
