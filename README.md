<p align="center">
  <img src=".github/assets/banner.jpg" width="440" alt="Marigold. Design the card at home. Print it down the street. An AI wedding invitation studio.">
</p>

<p align="center">
  <a href="https://github.com/nirjharff2/marigold/actions/workflows/ci.yml"><img src="https://github.com/nirjharff2/marigold/actions/workflows/ci.yml/badge.svg?branch=main" alt="ci"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="License: Apache-2.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.27-00ADD8.svg" alt="Go 1.27"></a>
</p>

<p align="center">
  <b>Design the card at home. Print it down the street.</b><br>
  An AI design studio for wedding invitation cards, written in Go.
</p>

A card is a typed document (CardDoc), not a picture. The model proposes typed
patches to that document; names, dates and venues are encrypted facts that a
person confirms and that the document only references. Printing is a
deterministic compiler: resolve → shape → lay out → outline → display list →
SVG, PNG and PDF/X-4. Identical input gives identical bytes, and the studio
keeps working by hand when no model provider is configured.

The full system design is in [`docs/index.html`](docs/index.html).

## Status

Early and under active development. Done so far:

- Module skeleton, CLI, configuration and observability
- PostgreSQL store: embedded migrations, transactions, blob store
- Job queue, transactional outbox, idempotency keys, audit log, worker
- HTTP edge and identity
- CardDoc schema, validation and fact references
- CardDoc patch engine
- Font loading, text shaping and layout (Latin and Bangla)

Next: display list with SVG and PNG back ends, the studio API, a hand-made
template pack and editor, then the model, the agent graph and press export.

## Requirements

- Go 1.27
- PostgreSQL with the `pgvector` extension

Dependencies are deliberately few: the standard library, `golang.org/x/*`,
`github.com/jackc/pgx/v5` and `github.com/go-text/typesetting`.

## Build and run

```sh
go build -o bin/marigold ./cmd/marigold

export MARIGOLD_DATABASE_URL=postgres://user:pass@localhost:5432/marigold
export MARIGOLD_FACT_KEY=$(head -c 32 /dev/urandom | base64)

bin/marigold migrate up
bin/marigold serve -all    # HTTP server plus worker and outbox relay
```

### CLI usage

After building the binary, you can check the available commands and version
without configuring a database:

```sh
bin/marigold --help
bin/marigold serve -h
bin/marigold version
```

| Command | Purpose |
|---|---|
| `marigold help` | list commands (aliases: `-h`, `-help`, `--help`) |
| `marigold migrate up \| down [-steps N] \| version` | apply, revert or report migrations |
| `marigold serve [-all]` | HTTP server; `-all` also runs the worker and relay |
| `marigold worker` | job worker and outbox relay |
| `marigold version` | module and Go version |

To run the HTTP server and background jobs separately, start
`bin/marigold serve` in one terminal and `bin/marigold worker` in another.
Use the same configuration in both terminals.

Help and usage messages go to stderr. The `version` command writes to stdout.

| Exit code | Meaning |
|---|---|
| `0` | Success, including a help request |
| `1` | Runtime failure |
| `2` | Usage error, such as an unknown command or invalid flag |

### Environment variables

| Variable | Default |
|---|---|
| `MARIGOLD_ADDR` | `:8080` |
| `MARIGOLD_DATABASE_URL` | none; `postgres://` or `postgresql://` URL |
| `MARIGOLD_FACT_KEY` | none; standard base64 of exactly 32 bytes |
| `MARIGOLD_BLOB_DIR` | `.data/blobs` |
| `MARIGOLD_LOG_LEVEL` | `info` (`debug`, `info`, `warn`, `error`) |
| `MARIGOLD_LOG_FORMAT` | `json` (`json`, `text`) |
| `MARIGOLD_SHUTDOWN_GRACE` | `20s` |

A container image builds from the `Dockerfile` (distroless, static binary).

## Tests

```sh
go vet ./...
go test -race ./...
```

Database tests run against `MARIGOLD_TEST_DSN`, each in a private schema; set
`MARIGOLD_REQUIRE_DB` to fail instead of skip when it is unset. No test reaches
the network.

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first: it
covers the engineering rules in [`CLAUDE.md`](CLAUDE.md), commit conventions
and the Developer Certificate of Origin sign-off every commit needs.

- Questions and ideas: [Discussions](https://github.com/nirjharff2/marigold/discussions)
- Bugs and feature requests: [Issues](https://github.com/nirjharff2/marigold/issues)
- Vulnerabilities: [SECURITY.md](SECURITY.md), never a public issue
- Conduct: [Code of Conduct](CODE_OF_CONDUCT.md)
- Changes: [CHANGELOG.md](CHANGELOG.md)

## Licence

Code: [Apache License 2.0](LICENSE); see [NOTICE](NOTICE).
Bundled fonts in `packs/fonts/` (Cormorant Garamond, Tiro Bangla): SIL Open
Font License 1.1, see the `OFL.txt` beside each font.
