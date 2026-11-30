package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// classification is what the three helpers report for one error.
type classification struct {
	unique, foreignKey, retryable bool
}

// classify asks the three helpers about err.
func classify(err error) classification {
	return classification{
		unique:     store.IsUniqueViolation(err),
		foreignKey: store.IsForeignKeyViolation(err),
		retryable:  store.IsRetryable(err),
	}
}

// classOf returns the classification of the contract for a SQLSTATE: each
// helper is true only for its own codes.
func classOf(code string) classification {
	return classification{
		unique:     code == "23505",
		foreignKey: code == "23503",
		retryable:  code == "40001" || code == "40P01",
	}
}

// sqlStates lists the codes of the contract's table: the four the helpers
// know, and five they must not confuse with them.
var sqlStates = []string{"23505", "23503", "40001", "40P01", "23514", "23502", "22012", "42P01", ""}

// AC-01-12: IsUniqueViolation, IsForeignKeyViolation and IsRetryable are true
// exactly for a *pgconn.PgError with their SQLSTATEs, also through %w and
// errors.Join.
func TestErrorHelpersClassifyAConstructedPgError(t *testing.T) {
	wrappers := []struct {
		name string
		wrap func(error) error
	}{
		{"as it is", func(err error) error { return err }},
		{"wrapped with %w", func(err error) error { return fmt.Errorf("x: %w", err) }},
		{"wrapped twice", func(err error) error { return fmt.Errorf("y: %w", fmt.Errorf("x: %w", err)) }},
		{"joined after another error", func(err error) error { return errors.Join(errors.New("other"), err) }},
		{"joined before another error", func(err error) error { return errors.Join(err, errors.New("other")) }},
		{"joined and wrapped", func(err error) error {
			return fmt.Errorf("x: %w", errors.Join(store.ErrNotFound, err))
		}},
	}
	for _, code := range sqlStates {
		for _, w := range wrappers {
			t.Run(fmt.Sprintf("code %q %s", code, w.name), func(t *testing.T) {
				err := w.wrap(&pgconn.PgError{Code: code})
				if got, want := classify(err), classOf(code); got != want {
					t.Errorf("SQLSTATE %q %s: unique, foreign key, retryable = %+v, want %+v", code, w.name, got, want)
				}
			})
		}
	}
}

// AC-01-12: the three helpers are false for nil and for every error that holds
// no *pgconn.PgError, whatever its text says.
func TestErrorHelpersAreFalseForOtherErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"nil", nil},
		{"sql.ErrNoRows", sql.ErrNoRows},
		{"store.ErrNotFound", store.ErrNotFound},
		{"context.Canceled", context.Canceled},
		{"context.DeadlineExceeded", context.DeadlineExceeded},
		{"io.EOF", io.EOF},
		{"a wrapped sql.ErrNoRows", fmt.Errorf("x: %w", sql.ErrNoRows)},
		{"a text that names 23505", errors.New("ERROR: duplicate key value (SQLSTATE 23505)")},
		{"a text that names 23503", errors.New("ERROR: foreign key violation (SQLSTATE 23503)")},
		{"a text that names 40001", errors.New("ERROR: could not serialize access (SQLSTATE 40001)")},
		{"a text that names 40P01", errors.New("ERROR: deadlock detected (SQLSTATE 40P01)")},
		{"a join without a PostgreSQL error", errors.Join(io.EOF, context.Canceled)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.err); got != (classification{}) {
				t.Errorf("unique, foreign key, retryable = %+v, want all false", got)
			}
		})
	}
}

// AC-01-12: an error the server raised classifies as a constructed one with
// the same SQLSTATE does.
func TestErrorHelpersClassifyAnErrorTheServerRaised(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	tests := []struct {
		name      string
		statement string
		code      string
	}{
		{"unique violation", raise("23505"), "23505"},
		{"foreign-key violation", raise("23503"), "23503"},
		{"serialization failure", raise("40001"), "40001"},
		{"deadlock detected", raise("40P01"), "40P01"},
		{"check violation", raise("23514"), "23514"},
		{"not-null violation", raise("23502"), "23502"},
		{"division by zero", "SELECT 1/0", "22012"},
		{"undefined table", "SELECT 1 FROM zz_no_such_table_7f3a", "42P01"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, tc.statement)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Fatalf("errors.As finds no *pgconn.PgError in the %T of the statement: %v", err, err)
			}
			if pgErr.Code != tc.code {
				t.Fatalf("test error: the server raised SQLSTATE %q, want %q", pgErr.Code, tc.code)
			}
			if got, want := classify(err), classOf(tc.code); got != want {
				t.Errorf("SQLSTATE %s from the server: unique, foreign key, retryable = %+v, want %+v", tc.code, got, want)
			}
			wrapped := fmt.Errorf("x: %w", errors.Join(errors.New("other"), err))
			if got, want := classify(wrapped), classOf(tc.code); got != want {
				t.Errorf("SQLSTATE %s from the server, joined and wrapped: unique, foreign key, retryable = %+v, want %+v", tc.code, got, want)
			}
		})
	}
}
