# Contributing to Marigold

Thanks for your interest. This document covers how to report problems, propose
changes and get a pull request merged.

By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).

## Reporting bugs and requesting features

- Search [existing issues](https://github.com/nirjharff2/marigold/issues) first.
- Use the issue forms: **Bug report** or **Feature request**.
- Questions and ideas that are not yet a concrete proposal belong in
  [Discussions](https://github.com/nirjharff2/marigold/discussions).
- Security problems: **do not open an issue**. Follow [SECURITY.md](SECURITY.md).
- Never paste real names, dates, venues, keys or database URLs into an issue,
  log excerpt or test fixture.

## Before you write code

For anything larger than a small fix, open an issue first and agree on the
approach. The design is fixed by the blueprint in
[`docs/index.html`](docs/index.html); changes that contradict it need a
discussion before a pull request.

Read [`CLAUDE.md`](CLAUDE.md). Despite its name it is the engineering rulebook
for every contributor, human or not. The points that most often trip people up:

- **Dependency budget.** Only the Go standard library, `golang.org/x/*`,
  `github.com/jackc/pgx/v5` and `github.com/go-text/typesetting`. A new
  dependency is a maintainer decision recorded in the blueprint; pull requests
  that add one will not be merged without that.
- **Layering.** Packages import only their own plane and the planes beneath
  them. Declare a small interface where it is consumed instead of importing
  upwards.
- **Facts are data.** Fact values (names, dates, venues) never appear in a
  CardDoc, prompt, log line, error, event or fixture outside `_test.go` files.
- **Determinism.** No clock, randomness or environment in `carddoc`, `render`
  or `preflight`. Identical input must give identical bytes.
- **Errors.** Sentinels or typed errors, wrapped with `%w`; never `panic` on
  input, I/O or state.
- **SQL.** Constant queries with `$n` placeholders; schema changes only through
  paired `up`/`down` migrations.

## Development setup

Requirements: Go 1.27 and PostgreSQL with `pgvector` for database tests.

```sh
git clone https://github.com/nirjharff2/marigold.git
cd marigold
go build ./...
go vet ./...
go test -race ./...
```

Database tests use a private schema of the database named by
`MARIGOLD_TEST_DSN` and skip when it is unset. Set `MARIGOLD_REQUIRE_DB=1` to
make them fail instead.

### Tests

- Standard `testing` only, table-driven, through the exported API.
- `testing/synctest` for anything that waits; no `time.Sleep` to synchronise.
- Parsers and the patch engine are fuzzed; add seeds when you touch them.
- Render output is checked against golden files in `testdata/golden/`;
  regenerate with `go test ./internal/render/... -update` and review the diff.
- No test reaches the network.

## Commits

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/):

```
<type>(<scope>): <summary in the imperative, no full stop>

<body: what and why, wrapped at 72 columns>

Signed-off-by: Your Name <you@example.com>
```

Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`,
`chore`. The scope is the package or area, for example `carddoc`, `render`,
`store`.

### Developer Certificate of Origin

Like the Linux kernel, Marigold uses the
[Developer Certificate of Origin](https://developercertificate.org/) instead of
a CLA. Every commit must carry a `Signed-off-by` line with your real name and
the email of the commit author, certifying that you wrote the change or have the
right to submit it under the project's licence:

```sh
git commit -s
```

A CI check rejects pull requests with unsigned commits. To fix the last commit:
`git commit --amend -s --no-edit`; for several: `git rebase --signoff main`.

## Pull requests

1. Fork the repository and create a branch from `main`.
2. Keep the change focused: one concern per pull request.
3. Add or update tests that prove the change.
4. Run `gofmt`, `go vet ./...` and `go test -race ./...` locally.
5. Add a line under **Unreleased** in [CHANGELOG.md](CHANGELOG.md) for any
   user-visible change.
6. Open the pull request and fill in the template.

`main` is protected: changes land through pull requests that pass CI and are
approved by a code owner. History is kept linear, so pull requests are squashed
or rebased on merge.

## Licence

Marigold is licensed under the [Apache License 2.0](LICENSE). Contributions are
accepted under the same licence (section 5 of the licence) and the DCO sign-off
above.
