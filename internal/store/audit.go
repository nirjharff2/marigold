package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
)

// insertAudit appends one row; id and at are the database's.
const insertAudit = `INSERT INTO audit_log (actor, action, target, detail) VALUES ($1, $2, $3, $4::jsonb)`

// Audit is the repository of the audit_log table, which is append-only: the
// database rejects every UPDATE, DELETE and TRUNCATE of it with SQLSTATE 23001.
// It has no state: use store.Audit{}.
type Audit struct{}

// Append adds one row: who (actor) did what (action) to what (target), with
// detail encoded as JSON. A nil detail is stored as {}. An empty actor or action
// is ErrInvalidArgument and a detail that cannot be encoded ErrInvalidJSON.
// detail carries ids and fact keys, never a fact value.
func (Audit) Append(ctx context.Context, q DBTX, actor, action, target string, detail any) error {
	if actor == "" {
		return fmt.Errorf("%w: the actor is empty", ErrInvalidArgument)
	}
	if action == "" {
		return fmt.Errorf("%w: the action is empty", ErrInvalidArgument)
	}
	encoded := "{}"
	if detail != nil {
		text, err := json.Marshal(detail, json.Deterministic(true))
		if err != nil {
			// The encoder's error can quote the value: it is not kept.
			return fmt.Errorf("%w: the audit detail cannot be encoded", ErrInvalidJSON)
		}
		encoded = string(text)
	}
	if _, err := q.ExecContext(ctx, insertAudit, actor, action, target, encoded); err != nil {
		return fmt.Errorf("append to the audit log: %w", err)
	}
	return nil
}
