package store_test

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// idemRepo is the repository under test. It has no state.
var idemRepo = store.Idempotency{}

// idemResponse is the response of the worked example of the contract.
const idemResponse = `{"status":201,"id":"p1"}`

// idemSameJSON asserts that got and want are the same JSON value. The bytes
// read back from a jsonb column differ from those written, so both are
// decoded.
func idemSameJSON(t *testing.T, what string, got []byte, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Errorf("%s is %q, which is not one JSON value: %v", what, got, err)
		return
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("test error: %q is not JSON: %v", want, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s is the JSON value %s, want %s", what, got, want)
	}
}

// idemBegin calls Begin and asserts that it claimed the key: no response, no
// replay, no error.
func idemBegin(t *testing.T, q store.DBTX, scope, key string, ttl time.Duration) {
	t.Helper()
	resp, replay, err := idemRepo.Begin(t.Context(), q, scope, key, ttl)
	if err != nil || replay || resp != nil {
		t.Fatalf("Begin(%q, %q) returned %q, %v, %v, want nil, false, nil: the key is claimed", scope, key, resp, replay, err)
	}
}

// idemFinish calls Finish and fails the test when it fails.
func idemFinish(t *testing.T, q store.DBTX, scope, key, response string) {
	t.Helper()
	if err := idemRepo.Finish(t.Context(), q, scope, key, []byte(response)); err != nil {
		t.Fatalf("Finish(%q, %q, %s) returned the error %v, want nil", scope, key, response, err)
	}
}

// idemInFlight asserts that Begin reports the key as in flight.
func idemInFlight(t *testing.T, q store.DBTX, scope, key string) {
	t.Helper()
	resp, replay, err := idemRepo.Begin(t.Context(), q, scope, key, time.Hour)
	if !errors.Is(err, store.ErrInFlight) {
		t.Errorf("Begin(%q, %q) of a key that is begun and not finished returned the error %v, want one that is store.ErrInFlight", scope, key, err)
	}
	if replay || resp != nil {
		t.Errorf("Begin(%q, %q) of a key in flight returned the response %q and replay %v, want nil and false", scope, key, resp, replay)
	}
}

// idemReplays asserts that Begin replays the stored response.
func idemReplays(t *testing.T, q store.DBTX, scope, key, want string) {
	t.Helper()
	resp, replay, err := idemRepo.Begin(t.Context(), q, scope, key, time.Hour)
	if err != nil || !replay {
		t.Fatalf("Begin(%q, %q) of a finished key returned replay %v and the error %v, want true and nil", scope, key, replay, err)
	}
	idemSameJSON(t, "the replayed response", resp, want)
}

// idemRow is a row of idempotency_keys as the tests read it.
type idemRow struct {
	Response  sql.Null[string]
	CreatedAt time.Time
	ExpiresAt time.Time
	TTL       float64 // expires_at − created_at in seconds
	Live      bool    // expires_at > now()
}

// idemRead reads the row of (key, scope) and fails the test when there is
// none.
func idemRead(t *testing.T, q store.DBTX, scope, key string) idemRow {
	t.Helper()
	var r idemRow
	err := q.QueryRowContext(t.Context(),
		`SELECT response::text, created_at, expires_at, extract(epoch FROM expires_at - created_at)::float8, expires_at > now()
FROM idempotency_keys WHERE key = $1 AND scope = $2`, key, scope).Scan(&r.Response, &r.CreatedAt, &r.ExpiresAt, &r.TTL, &r.Live)
	if err != nil {
		t.Fatalf("read the key (%q, %q): %v", scope, key, err)
	}
	return r
}

// idemCount returns the number of rows of idempotency_keys.
func idemCount(t *testing.T, q store.DBTX) int {
	t.Helper()
	return countRows(t, q, "SELECT count(*) FROM idempotency_keys")
}

// idemExpire sets the expires_at of a key by an interval relative to the
// database's now().
func idemExpire(t *testing.T, db *sql.DB, scope, key string) {
	t.Helper()
	res, err := db.ExecContext(t.Context(),
		"UPDATE idempotency_keys SET expires_at = now() - interval '1 second' WHERE key = $1 AND scope = $2", key, scope)
	if err != nil {
		t.Fatalf("expire the key (%q, %q): %v", scope, key, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("expire the key (%q, %q): %d rows changed (%v), want 1", scope, key, n, err)
	}
}

// AC-02-10: the first Begin claims the key; a second caller gets ErrInFlight
// while the first is unfinished; after Finish every later Begin replays the
// stored response and changes nothing.
func TestIdempotencyBeginReplaysTheStoredResponse(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)

	idemBegin(t, db, "scope-a", "k1", time.Hour)
	row := idemRead(t, db, "scope-a", "k1")
	if row.Response.Valid {
		t.Errorf("after Begin the response is %q, want NULL", row.Response.V)
	}
	if math.Abs(row.TTL-3600) > 0.001 || !row.Live {
		t.Errorf("after Begin with a ttl of one hour, expires_at is %v s after created_at, want 3600 s", row.TTL)
	}
	if n := countRows(t, db, "SELECT count(*) FROM idempotency_keys WHERE created_at BETWEEN now() - interval '1 minute' AND now() + interval '1 minute'"); n != 1 {
		t.Errorf("created_at is %v, want the database's now()", row.CreatedAt)
	}

	idemInFlight(t, db, "scope-a", "k1")
	idemInFlight(t, db, "scope-a", "k1")
	if after := idemRead(t, db, "scope-a", "k1"); after.Response.Valid || !after.ExpiresAt.Equal(row.ExpiresAt) || !after.CreatedAt.Equal(row.CreatedAt) {
		t.Errorf("a Begin that found the key in flight changed the row: %+v, before %+v", after, row)
	}

	if err := idemRepo.Finish(ctx, db, "scope-a", "k1", []byte(idemResponse)); err != nil {
		t.Fatalf("Finish returned the error %v, want nil", err)
	}
	finished := idemRead(t, db, "scope-a", "k1")
	if !finished.Response.Valid {
		t.Fatalf("after Finish the response is NULL")
	}
	idemSameJSON(t, "the stored response", []byte(finished.Response.V), idemResponse)
	if !finished.ExpiresAt.Equal(row.ExpiresAt) {
		t.Errorf("Finish changed expires_at from %v to %v, want it unchanged", row.ExpiresAt, finished.ExpiresAt)
	}

	idemReplays(t, db, "scope-a", "k1", idemResponse)
	idemReplays(t, db, "scope-a", "k1", idemResponse)
	if after := idemRead(t, db, "scope-a", "k1"); !after.ExpiresAt.Equal(row.ExpiresAt) || !after.CreatedAt.Equal(row.CreatedAt) || !after.Response.Valid {
		t.Errorf("a Begin that replayed changed the row: %+v, before %+v", after, finished)
	}
	if n := idemCount(t, db); n != 1 {
		t.Errorf("idempotency_keys holds %d rows, want 1", n)
	}
}

// AC-02-10: the worked example of the contract: a response stored for a key
// in the scope of a route is replayed to the next Begin.
func TestIdempotencyReplaysTheWorkedExampleOfTheContract(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	const scope, key = "POST /v1/projects", "k-1"

	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		if _, replay, err := idemRepo.Begin(ctx, tx, scope, key, 24*time.Hour); err != nil || replay {
			return errors.Join(err, errBoom)
		}
		return idemRepo.Finish(ctx, tx, scope, key, []byte(idemResponse))
	})
	if err != nil {
		t.Fatalf("Begin and Finish in one transaction: %v", err)
	}
	resp, replay, err := idemRepo.Begin(ctx, db, scope, key, 24*time.Hour)
	if err != nil || !replay {
		t.Fatalf("the later Begin returned replay %v and the error %v, want true and nil", replay, err)
	}
	idemSameJSON(t, "the replayed response", resp, idemResponse)
}

// AC-02-10: Purge deletes every key whose expires_at is not after now,
// finished or not, returns their number and leaves the others.
func TestIdempotencyPurgeRemovesExpiredKeysOnly(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	if n, err := idemRepo.Purge(ctx, db, now); err != nil || n != 0 {
		t.Errorf("Purge on an empty table returned %d, %v, want 0, nil", n, err)
	}

	keys := []struct {
		key      string
		expires  time.Time
		finished bool
		kept     bool
	}{
		{"k-before", now.Add(-time.Second), true, false},
		{"k-exactly", now, false, false},
		{"k-after", now.Add(time.Second), false, true},
		{"k-after-finished", now.Add(time.Hour), true, true},
		{"k-long-ago", now.Add(-365 * 24 * time.Hour), false, false},
	}
	for _, k := range keys {
		idemBegin(t, db, "scope-a", k.key, time.Hour)
		if k.finished {
			idemFinish(t, db, "scope-a", k.key, idemResponse)
		}
		if _, err := db.ExecContext(ctx, "UPDATE idempotency_keys SET expires_at = $1 WHERE key = $2 AND scope = 'scope-a'", k.expires, k.key); err != nil {
			t.Fatalf("set expires_at of %s: %v", k.key, err)
		}
	}

	n, err := idemRepo.Purge(ctx, db, now)
	if err != nil || n != 3 {
		t.Errorf("Purge returned %d, %v, want 3, nil", n, err)
	}
	for _, k := range keys {
		got := countRows(t, db, "SELECT count(*) FROM idempotency_keys WHERE key = $1 AND scope = 'scope-a'", k.key) == 1
		if got != k.kept {
			t.Errorf("after Purge the key %s exists: %v, want %v", k.key, got, k.kept)
		}
	}
	if n, err := idemRepo.Purge(ctx, db, now); err != nil || n != 0 {
		t.Errorf("a second Purge returned %d, %v, want 0, nil", n, err)
	}
	if n := idemCount(t, db); n != 2 {
		t.Errorf("idempotency_keys holds %d rows after Purge, want 2", n)
	}

	// Purge uses its argument, not the clock of the database.
	if n, err := idemRepo.Purge(ctx, db, now.Add(time.Second)); err != nil || n != 1 {
		t.Errorf("Purge one second later returned %d, %v, want 1, nil", n, err)
	}
	if n := idemCount(t, db); n != 1 {
		t.Errorf("idempotency_keys holds %d rows, want 1", n)
	}
}

// AC-02-19: Purge on a transaction is undone by its rollback.
func TestIdempotencyPurgeIsUndoneByARollback(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	idemBegin(t, db, "scope-a", "k1", time.Hour)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }() // a second rollback only reports sql.ErrTxDone
	if n, err := idemRepo.Purge(ctx, tx, time.Now().Add(48*time.Hour)); err != nil || n != 1 {
		t.Fatalf("Purge on the transaction returned %d, %v, want 1, nil", n, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if n := idemCount(t, db); n != 1 {
		t.Errorf("idempotency_keys holds %d rows after the rollback, want 1", n)
	}
}

// AC-02-19: a key whose expires_at has passed counts as absent: Begin claims
// it anew, whether it was finished or not, with no response and a new expiry.
func TestIdempotencyBeginClaimsAnExpiredKeyAnew(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		finished bool
	}{
		{"a finished key", true},
		{"a key that was begun and never finished", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.DB(t)
			idemBegin(t, db, "scope-a", "k1", time.Hour)
			if tc.finished {
				idemFinish(t, db, "scope-a", "k1", idemResponse)
			}
			idemExpire(t, db, "scope-a", "k1")

			idemBegin(t, db, "scope-a", "k1", 2*time.Hour)
			row := idemRead(t, db, "scope-a", "k1")
			if row.Response.Valid {
				t.Errorf("after the new Begin the response is %q, want NULL", row.Response.V)
			}
			if !row.Live {
				t.Errorf("after the new Begin expires_at is %v, want it in the future", row.ExpiresAt)
			}
			if math.Abs(row.TTL-7200) > 0.001 {
				t.Errorf("after the new Begin with a ttl of two hours, expires_at is %v s after created_at, want 7200 s", row.TTL)
			}
			if n := idemCount(t, db); n != 1 {
				t.Errorf("idempotency_keys holds %d rows, want 1", n)
			}
			// The key is in flight again, and can be finished again.
			idemInFlight(t, db, "scope-a", "k1")
			idemFinish(t, db, "scope-a", "k1", `{"status":200}`)
			idemReplays(t, db, "scope-a", "k1", `{"status":200}`)
		})
	}
}

// AC-02-19: a key belongs to its scope and is compared byte for byte: the same
// key in another scope, and a key that differs in case or by a space, are
// other keys.
func TestIdempotencyKeysAreIndependentPerScope(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	idemBegin(t, db, "scope-a", "k1", time.Hour)
	idemFinish(t, db, "scope-a", "k1", idemResponse)

	others := []struct{ scope, key string }{
		{"scope-b", "k1"},
		{"scope-a", "K1"},
		{"scope-a", "k1 "},
		{"Scope-a", "k1"},
		{"k1", "scope-a"},
	}
	for _, o := range others {
		idemBegin(t, db, o.scope, o.key, time.Hour)
		idemInFlight(t, db, o.scope, o.key)
	}
	idemFinish(t, db, "scope-b", "k1", `{"status":204}`)

	idemReplays(t, db, "scope-a", "k1", idemResponse)
	idemReplays(t, db, "scope-b", "k1", `{"status":204}`)
	if n := idemCount(t, db); n != 1+len(others) {
		t.Errorf("idempotency_keys holds %d rows, want %d", n, 1+len(others))
	}
}

// AC-02-19: Begin and Finish execute on the DBTX they are given: on a
// transaction that is rolled back they leave no key and no response.
func TestIdempotencyIsUndoneByARollback(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	idemBegin(t, tx, "scope-a", "k1", time.Hour)
	idemFinish(t, tx, "scope-a", "k1", idemResponse)
	if n := idemCount(t, tx); n != 1 {
		t.Errorf("the transaction sees %d keys of its own, want 1", n)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if n := idemCount(t, db); n != 0 {
		t.Errorf("idempotency_keys holds %d rows after the rollback, want 0", n)
	}
	idemBegin(t, db, "scope-a", "k1", time.Hour)

	// A Finish that is rolled back leaves the key in flight.
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	idemFinish(t, tx, "scope-a", "k1", idemResponse)
	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	idemInFlight(t, db, "scope-a", "k1")
}

// AC-02-19: a Begin that races a transaction which has begun the same key
// waits for it: after a commit with a response it replays that response, after
// a commit without one the key is in flight, and after a rollback it claims
// the key itself.
func TestIdempotencyBeginWaitsForTheTransactionThatHoldsTheKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		finish bool
		commit bool
	}{
		{"committed with its response", true, true},
		{"committed without a response", false, true},
		{"rolled back", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := storetest.DB(t)
			ctx := bounded(t)

			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin a transaction: %v", err)
			}
			defer func() { _ = tx.Rollback() }() // a second end only reports sql.ErrTxDone
			idemBegin(t, tx, "scope-a", "k1", time.Hour)
			if tc.finish {
				idemFinish(t, tx, "scope-a", "k1", idemResponse)
			}

			type result struct {
				resp   []byte
				replay bool
				err    error
			}
			done := make(chan result, 1)
			go func() {
				resp, replay, err := idemRepo.Begin(ctx, db, "scope-a", "k1", time.Hour)
				done <- result{resp, replay, err}
			}()

			// Whether the second Begin started before this line or after it,
			// its result is the same: before, it waited.
			if tc.commit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil {
				t.Fatalf("end the first transaction: %v", err)
			}

			var res result
			select {
			case res = <-done:
			case <-ctx.Done():
				t.Fatal("the second Begin did not return within the bound of the test")
			}
			switch {
			case tc.commit && tc.finish:
				if res.err != nil || !res.replay {
					t.Fatalf("the second Begin returned replay %v and the error %v, want true and nil", res.replay, res.err)
				}
				idemSameJSON(t, "the replayed response", res.resp, idemResponse)
			case tc.commit:
				if !errors.Is(res.err, store.ErrInFlight) || res.replay || res.resp != nil {
					t.Errorf("the second Begin returned %q, %v, %v, want nil, false and an error that is store.ErrInFlight", res.resp, res.replay, res.err)
				}
			default:
				if res.err != nil || res.replay || res.resp != nil {
					t.Errorf("the second Begin returned %q, %v, %v, want nil, false, nil: the first transaction was rolled back", res.resp, res.replay, res.err)
				}
				if row := idemRead(t, db, "scope-a", "k1"); row.Response.Valid {
					t.Errorf("the key holds the response %q of the transaction that was rolled back", row.Response.V)
				}
			}
			if n := idemCount(t, db); n != 1 {
				t.Errorf("idempotency_keys holds %d rows, want 1", n)
			}
		})
	}
}

// AC-02-19: Finish returns ErrNotFound for a key that was not begun, in that
// scope, and stores nothing.
func TestIdempotencyFinishReturnsErrNotFoundForAnUnknownKey(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	idemBegin(t, db, "scope-a", "k1", time.Hour)

	unknown := []struct{ scope, key string }{
		{"scope-a", "k2"},
		{"scope-b", "k1"},
		{"k1", "scope-a"},
	}
	for _, u := range unknown {
		err := idemRepo.Finish(ctx, db, u.scope, u.key, []byte(idemResponse))
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Finish(%q, %q) of a key that was not begun returned the error %v, want one that is store.ErrNotFound", u.scope, u.key, err)
		}
	}
	if n := idemCount(t, db); n != 1 {
		t.Errorf("idempotency_keys holds %d rows, want 1", n)
	}
	idemInFlight(t, db, "scope-a", "k1")
}

// AC-02-19: Finish rejects a response that is not exactly one JSON value with
// ErrInvalidJSON and leaves the key in flight; JSON null is a response; a
// second Finish replaces the first and leaves expires_at alone.
func TestIdempotencyFinishStoresExactlyOneJSONValue(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	idemBegin(t, db, "scope-a", "k1", time.Hour)
	begun := idemRead(t, db, "scope-a", "k1")

	invalid := []struct {
		name     string
		response []byte
	}{
		{"nil", nil},
		{"empty", []byte("")},
		{"only white space", []byte("  \n")},
		{"truncated", []byte("{")},
		{"two values", []byte("1 2")},
		{"two objects", []byte(`{"a":1}{"b":2}`)},
		{"a bare word", []byte("status")},
		{"a truncated string", []byte(`{"status":"ok`)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := idemRepo.Finish(ctx, db, "scope-a", "k1", tc.response)
			if !errors.Is(err, store.ErrInvalidJSON) {
				t.Errorf("Finish(%q) returned the error %v, want one that is store.ErrInvalidJSON", tc.response, err)
			}
			if row := idemRead(t, db, "scope-a", "k1"); row.Response.Valid {
				t.Errorf("the rejected Finish(%q) stored the response %q", tc.response, row.Response.V)
			}
			idemInFlight(t, db, "scope-a", "k1")
		})
	}

	if err := idemRepo.Finish(ctx, db, "scope-a", "k1", []byte("null")); err != nil {
		t.Fatalf("Finish(null) returned the error %v, want nil: JSON null is a valid response", err)
	}
	resp, replay, err := idemRepo.Begin(ctx, db, "scope-a", "k1", time.Hour)
	if err != nil || !replay {
		t.Fatalf("Begin after Finish(null) returned replay %v and the error %v, want true and nil: null counts as finished", replay, err)
	}
	if got := strings.TrimSpace(string(resp)); got != "null" {
		t.Errorf("Begin replayed %q, want JSON null", resp)
	}

	valid := []string{idemResponse, `[1,2,3]`, `"text"`, `42`, `true`, `{"status":200}`}
	for _, response := range valid {
		idemFinish(t, db, "scope-a", "k1", response)
		idemReplays(t, db, "scope-a", "k1", response)
	}
	if row := idemRead(t, db, "scope-a", "k1"); !row.ExpiresAt.Equal(begun.ExpiresAt) {
		t.Errorf("Finish changed expires_at from %v to %v, want it unchanged", begun.ExpiresAt, row.ExpiresAt)
	}
	if n := idemCount(t, db); n != 1 {
		t.Errorf("idempotency_keys holds %d rows, want 1", n)
	}
}

// AC-02-19: Begin and Finish reject an empty scope or key and one longer than
// 255 bytes, and Begin a ttl that is not positive, with ErrInvalidArgument,
// and write nothing; 255 bytes are accepted.
func TestIdempotencyRejectsInvalidArguments(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	ctx := bounded(t)
	longest, tooLong := strings.Repeat("s", 255), strings.Repeat("s", 256)

	names := []struct {
		name       string
		scope, key string
	}{
		{"an empty scope", "", "k1"},
		{"an empty key", "scope-a", ""},
		{"both empty", "", ""},
		{"a scope of 256 bytes", tooLong, "k1"},
		{"a key of 256 bytes", "scope-a", tooLong},
	}
	for _, tc := range names {
		t.Run("Begin with "+tc.name, func(t *testing.T) {
			resp, replay, err := idemRepo.Begin(ctx, db, tc.scope, tc.key, time.Hour)
			if !errors.Is(err, store.ErrInvalidArgument) {
				t.Errorf("Begin returned the error %v, want one that is store.ErrInvalidArgument", err)
			}
			if resp != nil || replay {
				t.Errorf("Begin returned the response %q and replay %v together with its error, want nil and false", resp, replay)
			}
			if n := idemCount(t, db); n != 0 {
				t.Errorf("idempotency_keys holds %d rows after the rejected Begin, want 0", n)
			}
		})
		t.Run("Finish with "+tc.name, func(t *testing.T) {
			err := idemRepo.Finish(ctx, db, tc.scope, tc.key, []byte(idemResponse))
			if !errors.Is(err, store.ErrInvalidArgument) {
				t.Errorf("Finish returned the error %v, want one that is store.ErrInvalidArgument", err)
			}
		})
	}

	for _, ttl := range []time.Duration{0, -time.Second, -time.Hour, time.Duration(math.MinInt64)} {
		resp, replay, err := idemRepo.Begin(ctx, db, "scope-a", "k1", ttl)
		if !errors.Is(err, store.ErrInvalidArgument) {
			t.Errorf("Begin with the ttl %v returned the error %v, want one that is store.ErrInvalidArgument", ttl, err)
		}
		if resp != nil || replay {
			t.Errorf("Begin with the ttl %v returned the response %q and replay %v, want nil and false", ttl, resp, replay)
		}
	}
	if n := idemCount(t, db); n != 0 {
		t.Fatalf("idempotency_keys holds %d rows after the rejected calls, want 0", n)
	}

	idemBegin(t, db, longest, longest, time.Hour)
	idemFinish(t, db, longest, longest, idemResponse)
	idemReplays(t, db, longest, longest, idemResponse)
	if n := idemCount(t, db); n != 1 {
		t.Errorf("idempotency_keys holds %d rows after a Begin with 255-byte names, want 1", n)
	}
}

// AC-02-19: Idempotency and Audit are empty structs: they hold no state.
func TestIdempotencyAndAuditAreEmptyStructs(t *testing.T) {
	if size := reflect.TypeFor[store.Idempotency]().Size(); size != 0 {
		t.Errorf("store.Idempotency has the size %d, want 0", size)
	}
	if size := reflect.TypeFor[store.Audit]().Size(); size != 0 {
		t.Errorf("store.Audit has the size %d, want 0", size)
	}
}
