# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `marigold` binary with `serve`, `worker`, `migrate` and `version`
  subcommands, environment configuration and structured logging.
- PostgreSQL store with embedded, reversible migrations, transactions and a
  content-addressed blob store.
- Job queue with `SKIP LOCKED` claims, transactional outbox, idempotency keys,
  audit log and the worker.
- HTTP edge with identity, sessions and one-time-password sign-in.
- CardDoc schema with validation and `fact:` references.
- CardDoc patch engine with typed patches and version conflicts.
- Font packs (Cormorant Garamond, Tiro Bangla), text shaping and layout.

[Unreleased]: https://github.com/nirjharff2/marigold/commits/main
