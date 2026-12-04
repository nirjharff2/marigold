package store

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"
)

// ErrInFlight is the error of Idempotency.Begin for a key that another caller
// began and has not finished.
var ErrInFlight = errors.New("store: request with this idempotency key is in flight")

// ErrInvalidArgument is the error of Idempotency and Audit for an argument the
// contract rejects: an empty or over-long scope or key, a ttl that is not
// positive, an empty actor or action.
var ErrInvalidArgument = errors.New("store: invalid argument")

// ErrInvalidJSON is the error of Idempotency.Finish for a response that is not
// one valid JSON value, and of Audit.Append for a detail that cannot be encoded.
var ErrInvalidJSON = errors.New("store: invalid JSON")

// maxIdempotencyLen is the greatest length in bytes of a scope and of a key.
const maxIdempotencyLen = 255

// The statements of the idempotency repository.
const (
	// The insert claims an absent key and the update an expired one. A key
	// that is neither returns no row. A concurrent claim of the same key is
	// waited for: the conflict is decided on the row it committed.
	claimIdempotencyKey = `INSERT INTO idempotency_keys (key, scope, expires_at)
VALUES ($1, $2, now() + $3::bigint * interval '1 microsecond')
ON CONFLICT (key, scope) DO UPDATE
SET response = NULL, created_at = now(), expires_at = EXCLUDED.expires_at
WHERE idempotency_keys.expires_at <= now()
RETURNING key`
	selectIdempotencyResponse = `SELECT response::text FROM idempotency_keys WHERE key = $1 AND scope = $2`
	updateIdempotencyResponse = `UPDATE idempotency_keys SET response = $3::jsonb WHERE key = $1 AND scope = $2`
	deleteExpiredKeys         = `DELETE FROM idempotency_keys WHERE expires_at <= $1`
)

// Idempotency is the repository of the idempotency_keys table. It has no state:
// use store.Idempotency{}.
type Idempotency struct{}

// Begin claims key in scope for ttl. The first caller gets replay == false and
// goes on to do the work. A later caller gets replay == true and the response
// that Finish stored, or ErrInFlight while no response is stored. A key whose
// expires_at has passed counts as absent and is claimed anew. An empty scope or
// key, one longer than 255 bytes and a ttl that is not positive are
// ErrInvalidArgument.
func (Idempotency) Begin(ctx context.Context, q DBTX, scope, key string, ttl time.Duration) (response []byte, replay bool, err error) {
	if err := checkIdempotencyKey(scope, key); err != nil {
		return nil, false, err
	}
	if ttl <= 0 {
		return nil, false, fmt.Errorf("%w: the ttl is not positive", ErrInvalidArgument)
	}

	var claimed string
	err = q.QueryRowContext(ctx, claimIdempotencyKey, key, scope, ttl.Microseconds()).Scan(&claimed)
	if err == nil {
		return nil, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, fmt.Errorf("claim an idempotency key: %w", err)
	}

	// The key is held by an earlier caller.
	var stored sql.Null[string]
	err = q.QueryRowContext(ctx, selectIdempotencyResponse, key, scope).Scan(&stored)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Purged between the two statements: the caller tries again.
		return nil, false, ErrInFlight
	case err != nil:
		return nil, false, fmt.Errorf("select the response of an idempotency key: %w", err)
	case !stored.Valid:
		return nil, false, ErrInFlight
	}
	return []byte(stored.V), true, nil
}

// Finish stores response, one JSON value, as the response of key in scope. It is
// ErrNotFound when the key was not begun and ErrInvalidJSON when response is not
// valid JSON.
func (Idempotency) Finish(ctx context.Context, q DBTX, scope, key string, response []byte) error {
	if err := checkIdempotencyKey(scope, key); err != nil {
		return err
	}
	// Duplicate member names are JSON, and jsonb keeps the last of them.
	if !jsontext.Value(response).IsValid(jsontext.AllowDuplicateNames(true)) {
		return fmt.Errorf("%w: the response is not one JSON value", ErrInvalidJSON)
	}
	res, err := q.ExecContext(ctx, updateIdempotencyResponse, key, scope, string(response))
	if err != nil {
		return fmt.Errorf("store the response of an idempotency key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store the response of an idempotency key: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("store the response of an idempotency key: %w", ErrNotFound)
	}
	return nil
}

// Purge deletes every key whose expires_at is not after now and returns how many
// it deleted.
func (Idempotency) Purge(ctx context.Context, q DBTX, now time.Time) (int, error) {
	res, err := q.ExecContext(ctx, deleteExpiredKeys, now)
	if err != nil {
		return 0, fmt.Errorf("purge the idempotency keys: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("purge the idempotency keys: %w", err)
	}
	return int(n), nil
}

// checkIdempotencyKey returns ErrInvalidArgument for a scope or a key that is
// empty or longer than 255 bytes. The text names the argument, never its value.
func checkIdempotencyKey(scope, key string) error {
	if scope == "" || len(scope) > maxIdempotencyLen {
		return fmt.Errorf("%w: the scope must hold 1 to 255 bytes", ErrInvalidArgument)
	}
	if key == "" || len(key) > maxIdempotencyLen {
		return fmt.Errorf("%w: the key must hold 1 to 255 bytes", ErrInvalidArgument)
	}
	return nil
}
