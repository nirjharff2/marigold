package store

import "context"

// Audit is the repository of the audit_log table, which is append-only: the
// database rejects every UPDATE, DELETE and TRUNCATE of it with SQLSTATE 23001.
// It has no state: use store.Audit{}.
type Audit struct{}

// Append adds one row: who (actor) did what (action) to what (target), with
// detail encoded as JSON. A nil detail is stored as {}. An empty actor or action
// is ErrInvalidArgument and a detail that cannot be encoded ErrInvalidJSON.
// detail carries ids and fact keys, never a fact value.
func (Audit) Append(ctx context.Context, q DBTX, actor, action, target string, detail any) error {
	panic("harness:stub phase-02")
}
