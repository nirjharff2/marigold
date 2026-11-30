package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"

	"marigold/internal/store"
	"marigold/internal/store/storetest"
)

// The query surface of a repository is DBTX: the pool, a transaction and a
// single connection all satisfy it.
var (
	_ store.DBTX = (*sql.DB)(nil)
	_ store.DBTX = (*sql.Tx)(nil)
	_ store.DBTX = (*sql.Conn)(nil)
)

// retention is an instant with whole microseconds.
var retention = time.Date(2027, 3, 31, 12, 0, 0, 123456000, time.UTC)

// newUser creates a user and fails the test when that fails.
func newUser(t *testing.T, q store.DBTX, contact string) store.User {
	t.Helper()
	u, err := usersRepo.Create(t.Context(), q, contact, "")
	if err != nil {
		t.Fatalf("Users.Create(%q): %v", contact, err)
	}
	return u
}

// newProject creates a project of owner with the title and fails the test when
// that fails.
func newProject(t *testing.T, q store.DBTX, owner uuid.UUID, title string) store.Project {
	t.Helper()
	p, err := projectsRepo.Create(t.Context(), q, store.Project{OwnerID: owner, Title: title, RetentionUntil: retention})
	if err != nil {
		t.Fatalf("Projects.Create(%q): %v", title, err)
	}
	return p
}

// isVersion7 reports whether id is a version 7 UUID of the RFC 9562 variant.
func isVersion7(id uuid.UUID) bool {
	return id[6]>>4 == 7 && id[8]>>6 == 2
}

// checkSameUser asserts that got is the row want: the same id, contact and
// locale and the same instant of creation.
func checkSameUser(t *testing.T, what string, got, want store.User) {
	t.Helper()
	if got.ID != want.ID || got.Contact != want.Contact || got.Locale != want.Locale || !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("%s returned %+v, want the row %+v", what, got, want)
	}
}

// checkSameProject asserts that got is the row want. Instants are compared
// with Equal and the wedding day by its value.
func checkSameProject(t *testing.T, what string, got, want store.Project) {
	t.Helper()
	sameDay := (got.WeddingDate == nil) == (want.WeddingDate == nil)
	if sameDay && got.WeddingDate != nil {
		sameDay = got.WeddingDate.Equal(*want.WeddingDate)
	}
	if got.ID != want.ID || got.OwnerID != want.OwnerID || got.Title != want.Title || got.Tradition != want.Tradition ||
		!sameDay || !got.RetentionUntil.Equal(want.RetentionUntil) || !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("%s returned %s, want the row %s", what, projectText(got), projectText(want))
	}
}

// projectText formats a project with its wedding day instead of a pointer.
func projectText(p store.Project) string {
	day := "nil"
	if p.WeddingDate != nil {
		day = p.WeddingDate.String()
	}
	return fmt.Sprintf("{ID:%v OwnerID:%v Title:%q Tradition:%q WeddingDate:%s RetentionUntil:%v CreatedAt:%v}",
		p.ID, p.OwnerID, p.Title, p.Tradition, day, p.RetentionUntil, p.CreatedAt)
}

// checkNotFound asserts that a lookup found nothing: ErrNotFound and the zero
// value.
func checkNotFound[T comparable](t *testing.T, what string, got T, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("%s returned the error %v, want one that is ErrNotFound", what, err)
	}
	var zero T
	if got != zero {
		t.Errorf("%s returned %+v together with its error, want the zero value", what, got)
	}
}

// countRows returns the result of a count(*) statement.
func countRows(t *testing.T, q store.DBTX, statement string, args ...any) int {
	t.Helper()
	var n int
	if err := q.QueryRowContext(t.Context(), statement, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return n
}

// AC-01-6: Users.Create with a contact that a row already has fails with an
// error for which IsUniqueViolation is true and adds no row. Contacts are
// compared byte for byte, so the same letters in another case are another
// contact.
func TestUsersCreateRejectsADuplicateContact(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "dup-1@example.test"
	first := newUser(t, db, contact)

	again, err := usersRepo.Create(ctx, db, contact, "bn")
	if !store.IsUniqueViolation(err) {
		t.Fatalf("a second Users.Create with the contact returned the error %v, want one for which IsUniqueViolation is true", err)
	}
	if store.IsForeignKeyViolation(err) || store.IsRetryable(err) || errors.Is(err, store.ErrNotFound) {
		t.Errorf("the error of a duplicate contact is also a foreign-key violation, retryable or ErrNotFound: %v", err)
	}
	if again != (store.User{}) {
		t.Errorf("a second Users.Create returned %+v together with its error, want the zero value", again)
	}
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE contact = $1", contact); n != 1 {
		t.Errorf("the table holds %d users with the contact, want 1", n)
	}
	got, err := usersRepo.ByContact(ctx, db, contact)
	if err != nil {
		t.Fatalf("Users.ByContact after the refused duplicate: %v", err)
	}
	checkSameUser(t, "Users.ByContact after the refused duplicate", got, first)

	upper, err := usersRepo.Create(ctx, db, "DUP-1@example.test", "")
	if err != nil {
		t.Fatalf("Users.Create with the contact in another case returned the error %v, want a second user", err)
	}
	if upper.ID == first.ID {
		t.Errorf("the contact in another case received the id of the first user")
	}
	if n := countRows(t, db, "SELECT count(*) FROM users"); n != 2 {
		t.Errorf("the table holds %d users, want 2", n)
	}
}

// AC-01-6: a lookup that finds no row returns the zero value and ErrNotFound:
// a user by id and by contact, a project by id, a role of a pair without a
// membership.
func TestRepositoryLookupsOfMissingRowsReturnErrNotFound(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	// Rows that exist do not make other keys found.
	owner := newUser(t, db, "owner-1@example.test")
	project := newProject(t, db, owner.ID, "Card A")
	if err := membersRepo.Add(ctx, db, project.ID, owner.ID, store.RoleOwner); err != nil {
		t.Fatalf("Members.Add: %v", err)
	}
	stranger := newUser(t, db, "stranger-1@example.test")

	t.Run("Users.ByID", func(t *testing.T) {
		got, err := usersRepo.ByID(ctx, db, uuid.NewV7())
		checkNotFound(t, "Users.ByID of an id no user has", got, err)
	})
	t.Run("Users.ByID of a project id", func(t *testing.T) {
		got, err := usersRepo.ByID(ctx, db, project.ID)
		checkNotFound(t, "Users.ByID of the id of a project", got, err)
	})
	t.Run("Users.ByContact", func(t *testing.T) {
		const unused = "zz-unused-7f3a@example.test"
		got, err := usersRepo.ByContact(ctx, db, unused)
		checkNotFound(t, "Users.ByContact of an unused contact", got, err)
		if err != nil && strings.Contains(err.Error(), "zz-unused-7f3a") {
			t.Errorf("the error text of Users.ByContact contains the contact: %q", err.Error())
		}
	})
	t.Run("Users.ByContact in another case", func(t *testing.T) {
		got, err := usersRepo.ByContact(ctx, db, "Owner-1@example.test")
		checkNotFound(t, "Users.ByContact of the contact in another case", got, err)
	})
	t.Run("Users.ByContact of the empty contact", func(t *testing.T) {
		got, err := usersRepo.ByContact(ctx, db, "")
		checkNotFound(t, "Users.ByContact of the empty contact", got, err)
	})
	t.Run("Projects.ByID", func(t *testing.T) {
		got, err := projectsRepo.ByID(ctx, db, uuid.NewV7())
		checkNotFound(t, "Projects.ByID of an id no project has", got, err)
	})
	t.Run("Projects.ByID of a user id", func(t *testing.T) {
		got, err := projectsRepo.ByID(ctx, db, owner.ID)
		checkNotFound(t, "Projects.ByID of the id of a user", got, err)
	})
	t.Run("Members.Role of unknown ids", func(t *testing.T) {
		got, err := membersRepo.Role(ctx, db, uuid.NewV7(), uuid.NewV7())
		checkNotFound(t, "Members.Role of a pair of unknown ids", got, err)
	})
	t.Run("Members.Role of a user without a membership", func(t *testing.T) {
		got, err := membersRepo.Role(ctx, db, project.ID, stranger.ID)
		checkNotFound(t, "Members.Role of a user without a membership", got, err)
	})
	t.Run("Members.Role with the ids exchanged", func(t *testing.T) {
		got, err := membersRepo.Role(ctx, db, owner.ID, project.ID)
		checkNotFound(t, "Members.Role with the project and the user exchanged", got, err)
	})
}

// AC-01-6: Members.Role returns the role that Members.Add stored, for each of
// the three roles.
func TestMembersRoleReturnsTheStoredRole(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	owner := newUser(t, db, "owner-1@example.test")
	project := newProject(t, db, owner.ID, "Card A")

	roles := []store.Role{store.RoleOwner, store.RoleFamily, store.RolePress}
	members := make([]store.User, len(roles))
	for i, role := range roles {
		members[i] = newUser(t, db, fmt.Sprintf("member-%d@example.test", i+1))
		if err := membersRepo.Add(ctx, db, project.ID, members[i].ID, role); err != nil {
			t.Fatalf("Members.Add with the role %q returned the error %v, want nil", role, err)
		}
	}
	for i, role := range roles {
		got, err := membersRepo.Role(ctx, db, project.ID, members[i].ID)
		if err != nil {
			t.Fatalf("Members.Role of the member with the role %q returned the error %v", role, err)
		}
		if got != role {
			t.Errorf("Members.Role = %q, want the stored role %q", got, role)
		}
		var stored string
		err = db.QueryRowContext(ctx, "SELECT role FROM project_members WHERE project_id = $1 AND user_id = $2", project.ID, members[i].ID).Scan(&stored)
		if err != nil {
			t.Fatalf("read the stored role: %v", err)
		}
		if stored != string(role) {
			t.Errorf("the column role holds %q, want %q", stored, role)
		}
	}
	if store.RoleOwner != "owner" || store.RoleFamily != "family" || store.RolePress != "press" {
		t.Errorf("the role constants are %q, %q and %q, want owner, family and press", store.RoleOwner, store.RoleFamily, store.RolePress)
	}
}

// AC-01-19: a user reads back as it was created: a new version 7 id, the
// contact byte for byte, the locale as given or the default en when it is
// empty, the column defaults for auth and created_at.
func TestUsersCreateStoresTheRowAndReadsItBack(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	tests := []struct {
		name       string
		contact    string
		locale     string
		wantLocale string
	}{
		{"an empty locale becomes en", "owner-1@example.test", "", "en"},
		{"a locale is stored as given", "owner-2@example.test", "bn", "bn"},
		{"a locale is not validated", "owner-3@example.test", "Zz-Not-A-Locale", "Zz-Not-A-Locale"},
		{"a telephone number", "+8801700000001", "ur", "ur"},
		{"a contact is not normalised", "  Mixed.Case+Tag@Example.TEST ", "hi", "hi"},
		{"a contact with quotes and SQL in it", `it's"; DROP TABLE users; --@example.test`, "", "en"},
	}
	ids := make(map[uuid.UUID]bool)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := usersRepo.Create(ctx, db, tc.contact, tc.locale)
			if err != nil {
				t.Fatalf("Users.Create(%q, %q) returned the error %v, want nil", tc.contact, tc.locale, err)
			}
			if !isVersion7(u.ID) {
				t.Errorf("the id %v is not a version 7 UUID", u.ID)
			}
			if ids[u.ID] {
				t.Errorf("the id %v was given to two users", u.ID)
			}
			ids[u.ID] = true
			if u.Contact != tc.contact {
				t.Errorf("Contact = %q, want %q as given", u.Contact, tc.contact)
			}
			if u.Locale != tc.wantLocale {
				t.Errorf("Locale = %q, want %q", u.Locale, tc.wantLocale)
			}
			if u.CreatedAt.IsZero() {
				t.Errorf("CreatedAt is the zero time, want the database's now()")
			}

			byID, err := usersRepo.ByID(ctx, db, u.ID)
			if err != nil {
				t.Fatalf("Users.ByID of the new user returned the error %v", err)
			}
			checkSameUser(t, "Users.ByID", byID, u)
			byContact, err := usersRepo.ByContact(ctx, db, tc.contact)
			if err != nil {
				t.Fatalf("Users.ByContact of the new user returned the error %v", err)
			}
			checkSameUser(t, "Users.ByContact", byContact, u)

			var (
				contact, locale, auth string
				recent                bool
			)
			err = db.QueryRowContext(ctx,
				"SELECT contact, locale, auth::text, created_at <= now() AND created_at > now() - interval '1 hour' FROM users WHERE id = $1",
				u.ID).Scan(&contact, &locale, &auth, &recent)
			if err != nil {
				t.Fatalf("read the stored row: %v", err)
			}
			if contact != tc.contact || locale != tc.wantLocale {
				t.Errorf("the row holds the contact %q and the locale %q, want %q and %q", contact, locale, tc.contact, tc.wantLocale)
			}
			if auth != "{}" {
				t.Errorf("the column auth holds %s, want its default {}", auth)
			}
			if !recent {
				t.Errorf("created_at is not the database's now() of a moment ago")
			}
		})
	}
}

// AC-01-19: a project reads back as it was created: a new version 7 id for a
// zero ID, the owner, title and tradition as given, the calendar day of the
// wedding as midnight UTC, the instants to the microsecond, the database's
// now() for a zero CreatedAt; and Create adds no membership.
func TestProjectsCreateStoresTheRowAndReadsItBack(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	owner := newUser(t, db, "owner-1@example.test")
	day := time.Date(2027, 2, 14, 23, 30, 0, 0, time.FixedZone("x", 6*3600))
	given := day
	const title = "Card A বিয়ে شادی विवाह"

	p, err := projectsRepo.Create(ctx, db, store.Project{
		OwnerID:        owner.ID,
		Title:          title,
		Tradition:      "tradition-a",
		WeddingDate:    &given,
		RetentionUntil: retention,
	})
	if err != nil {
		t.Fatalf("Projects.Create returned the error %v, want nil", err)
	}
	if !isVersion7(p.ID) {
		t.Errorf("the id %v is not a version 7 UUID", p.ID)
	}
	if p.OwnerID != owner.ID || p.Title != title || p.Tradition != "tradition-a" {
		t.Errorf("Create returned the owner %v, the title %q and the tradition %q, want them as given: %v, %q, %q",
			p.OwnerID, p.Title, p.Tradition, owner.ID, title, "tradition-a")
	}
	wantDay := time.Date(2027, 2, 14, 0, 0, 0, 0, time.UTC)
	if p.WeddingDate == nil {
		t.Fatalf("Create returned a nil WeddingDate, want %v", wantDay)
	}
	if !p.WeddingDate.Equal(wantDay) || p.WeddingDate.Location() != time.UTC {
		t.Errorf("WeddingDate = %v, want midnight UTC of the day, %v", *p.WeddingDate, wantDay)
	}
	if p.WeddingDate == &given {
		t.Errorf("Create returned the caller's pointer as WeddingDate, want a new one")
	}
	if !given.Equal(day) {
		t.Errorf("Create changed the time its argument points to: %v, was %v", given, day)
	}
	if !p.RetentionUntil.Equal(retention) {
		t.Errorf("RetentionUntil = %v, want the instant %v", p.RetentionUntil, retention)
	}
	if p.CreatedAt.IsZero() {
		t.Errorf("CreatedAt is the zero time, want the database's now()")
	}

	var (
		storedDay string
		recent    bool
	)
	err = db.QueryRowContext(ctx,
		"SELECT wedding_date::text, created_at <= now() AND created_at > now() - interval '1 hour' FROM projects WHERE id = $1",
		p.ID).Scan(&storedDay, &recent)
	if err != nil {
		t.Fatalf("read the stored row: %v", err)
	}
	if storedDay != "2027-02-14" {
		t.Errorf("the column wedding_date holds %s, want 2027-02-14", storedDay)
	}
	if !recent {
		t.Errorf("created_at is not the database's now() of a moment ago")
	}

	byID, err := projectsRepo.ByID(ctx, db, p.ID)
	if err != nil {
		t.Fatalf("Projects.ByID of the new project returned the error %v", err)
	}
	checkSameProject(t, "Projects.ByID", byID, p)
	if byID.WeddingDate != nil && byID.WeddingDate.Location() != time.UTC {
		t.Errorf("Projects.ByID returned the WeddingDate %v, want it in UTC", *byID.WeddingDate)
	}

	if n := countRows(t, db, "SELECT count(*) FROM project_members WHERE project_id = $1", p.ID); n != 0 {
		t.Errorf("Projects.Create added %d memberships, want none", n)
	}

	second := newProject(t, db, owner.ID, "Card B")
	if second.ID == p.ID {
		t.Errorf("two projects created with a zero ID received the same id %v", p.ID)
	}
}

// AC-01-19: the wedding day is the calendar day of the given time in that
// time's own location, whatever its time of day and whatever day that instant
// is in UTC; a nil day is stored as NULL and read as nil.
func TestProjectsCreateStoresTheWeddingDayOfTheGivenLocation(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	owner := newUser(t, db, "owner-1@example.test")
	east := time.FixedZone("x", 6*3600)
	west := time.FixedZone("w", -8*3600)
	wantDay := time.Date(2027, 2, 14, 0, 0, 0, 0, time.UTC)

	days := []struct {
		name string
		day  time.Time
	}{
		{"late evening east of UTC", time.Date(2027, 2, 14, 23, 30, 0, 0, east)},
		{"early morning east of UTC, the 13th in UTC", time.Date(2027, 2, 14, 1, 30, 0, 0, east)},
		{"late evening west of UTC, the 15th in UTC", time.Date(2027, 2, 14, 23, 30, 0, 0, west)},
		{"midnight UTC", time.Date(2027, 2, 14, 0, 0, 0, 0, time.UTC)},
		{"the last nanosecond of the day in UTC", time.Date(2027, 2, 14, 23, 59, 59, 999999999, time.UTC)},
	}
	for i, tc := range days {
		t.Run(tc.name, func(t *testing.T) {
			given := tc.day
			p, err := projectsRepo.Create(ctx, db, store.Project{
				OwnerID:        owner.ID,
				Title:          fmt.Sprintf("Card %d", i+1),
				WeddingDate:    &given,
				RetentionUntil: retention,
			})
			if err != nil {
				t.Fatalf("Projects.Create returned the error %v, want nil", err)
			}
			var stored string
			if err := db.QueryRowContext(ctx, "SELECT wedding_date::text FROM projects WHERE id = $1", p.ID).Scan(&stored); err != nil {
				t.Fatalf("read the stored day: %v", err)
			}
			if stored != "2027-02-14" {
				t.Errorf("the day %v is stored as %s, want 2027-02-14", tc.day, stored)
			}
			if p.WeddingDate == nil || !p.WeddingDate.Equal(wantDay) || p.WeddingDate.Location() != time.UTC {
				t.Errorf("Create returned the WeddingDate %v, want midnight UTC of the day, %v", p.WeddingDate, wantDay)
			}
			byID, err := projectsRepo.ByID(ctx, db, p.ID)
			if err != nil {
				t.Fatalf("Projects.ByID returned the error %v", err)
			}
			if byID.WeddingDate == nil || !byID.WeddingDate.Equal(wantDay) || byID.WeddingDate.Location() != time.UTC {
				t.Errorf("Projects.ByID returned the WeddingDate %v, want midnight UTC of the day, %v", byID.WeddingDate, wantDay)
			}
		})
	}

	t.Run("no day", func(t *testing.T) {
		p, err := projectsRepo.Create(ctx, db, store.Project{OwnerID: owner.ID, Title: "Card without a day", RetentionUntil: retention})
		if err != nil {
			t.Fatalf("Projects.Create without a WeddingDate returned the error %v, want nil", err)
		}
		if p.WeddingDate != nil {
			t.Errorf("Create returned the WeddingDate %v for a nil day, want nil", *p.WeddingDate)
		}
		if n := countRows(t, db, "SELECT count(*) FROM projects WHERE id = $1 AND wedding_date IS NULL", p.ID); n != 1 {
			t.Errorf("the column wedding_date of a project without a day is not NULL")
		}
		byID, err := projectsRepo.ByID(ctx, db, p.ID)
		if err != nil {
			t.Fatalf("Projects.ByID returned the error %v", err)
		}
		if byID.WeddingDate != nil {
			t.Errorf("Projects.ByID returned the WeddingDate %v for a NULL day, want nil", *byID.WeddingDate)
		}
	})
}

// AC-01-19: a given non-zero ID and a given CreatedAt with whole microseconds
// are stored as given, and so is the title and the tradition without
// validation.
func TestProjectsCreateKeepsAGivenIDAndCreatedAt(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	owner := newUser(t, db, "owner-1@example.test")
	id := uuid.NewV7()
	createdAt := time.Date(2026, 5, 1, 8, 30, 15, 654321000, time.FixedZone("x", 6*3600))
	until := time.Date(2031, 12, 31, 23, 59, 59, 999999000, time.UTC)

	p, err := projectsRepo.Create(ctx, db, store.Project{
		ID:             id,
		OwnerID:        owner.ID,
		Title:          "",
		Tradition:      "",
		RetentionUntil: until,
		CreatedAt:      createdAt,
	})
	if err != nil {
		t.Fatalf("Projects.Create with a given ID and CreatedAt returned the error %v, want nil", err)
	}
	if p.ID != id {
		t.Errorf("ID = %v, want the given %v", p.ID, id)
	}
	if !p.CreatedAt.Equal(createdAt) {
		t.Errorf("CreatedAt = %v, want the given instant %v", p.CreatedAt, createdAt)
	}
	if !p.RetentionUntil.Equal(until) {
		t.Errorf("RetentionUntil = %v, want the given instant %v", p.RetentionUntil, until)
	}
	if p.Title != "" || p.Tradition != "" {
		t.Errorf("Create returned the title %q and the tradition %q, want both empty as given", p.Title, p.Tradition)
	}

	byID, err := projectsRepo.ByID(ctx, db, id)
	if err != nil {
		t.Fatalf("Projects.ByID of the given id returned the error %v", err)
	}
	checkSameProject(t, "Projects.ByID", byID, p)
	if !byID.CreatedAt.Equal(createdAt) || !byID.RetentionUntil.Equal(until) {
		t.Errorf("Projects.ByID returned CreatedAt %v and RetentionUntil %v, want the given instants %v and %v",
			byID.CreatedAt, byID.RetentionUntil, createdAt, until)
	}
	n := countRows(t, db,
		"SELECT count(*) FROM projects WHERE id = $1 AND created_at = $2::text::timestamptz AND retention_until = $3::text::timestamptz",
		id, "2026-05-01 02:30:15.654321+00", "2031-12-31 23:59:59.999999+00")
	if n != 1 {
		t.Errorf("the row does not hold the given instants to the microsecond")
	}

	// A non-version-7 id is stored as given too.
	odd := uuid.UUID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	q, err := projectsRepo.Create(ctx, db, store.Project{ID: odd, OwnerID: owner.ID, Title: "Card B", RetentionUntil: retention})
	if err != nil {
		t.Fatalf("Projects.Create with an id that is no version 7 UUID returned the error %v, want nil", err)
	}
	if q.ID != odd {
		t.Errorf("ID = %v, want the given %v", q.ID, odd)
	}
}

// AC-01-19: the repositories are empty structs, and a call on a transaction
// takes part in it: the rows are visible inside it, invisible outside it and
// gone after its rollback.
func TestRepositoryCallsOnATransactionAreUndoneByItsRollback(t *testing.T) {
	if n := reflect.TypeFor[store.Users]().Size(); n != 0 {
		t.Errorf("store.Users has the size %d, want 0", n)
	}
	if n := reflect.TypeFor[store.Projects]().Size(); n != 0 {
		t.Errorf("store.Projects has the size %d, want 0", n)
	}
	if n := reflect.TypeFor[store.Members]().Size(); n != 0 {
		t.Errorf("store.Members has the size %d, want 0", n)
	}

	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "rolled-back-1@example.test"

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin a transaction: %v", err)
	}
	// After the explicit rollback below, this one returns sql.ErrTxDone.
	defer func() { _ = tx.Rollback() }()

	u, err := usersRepo.Create(ctx, tx, contact, "")
	if err != nil {
		t.Fatalf("Users.Create on the transaction: %v", err)
	}
	p, err := projectsRepo.Create(ctx, tx, store.Project{OwnerID: u.ID, Title: "Card A", RetentionUntil: retention})
	if err != nil {
		t.Fatalf("Projects.Create on the transaction: %v", err)
	}
	if err := membersRepo.Add(ctx, tx, p.ID, u.ID, store.RoleOwner); err != nil {
		t.Fatalf("Members.Add on the transaction: %v", err)
	}

	// Inside the transaction the rows are there.
	inside, err := usersRepo.ByContact(ctx, tx, contact)
	if err != nil {
		t.Fatalf("Users.ByContact on the transaction: %v", err)
	}
	checkSameUser(t, "Users.ByContact on the transaction", inside, u)
	if _, err := usersRepo.ByID(ctx, tx, u.ID); err != nil {
		t.Errorf("Users.ByID on the transaction: %v", err)
	}
	if _, err := projectsRepo.ByID(ctx, tx, p.ID); err != nil {
		t.Errorf("Projects.ByID on the transaction: %v", err)
	}
	if role, err := membersRepo.Role(ctx, tx, p.ID, u.ID); err != nil || role != store.RoleOwner {
		t.Errorf("Members.Role on the transaction = %q, %v; want owner", role, err)
	}
	listed, err := projectsRepo.ListForUser(ctx, tx, u.ID)
	if err != nil || len(listed) != 1 {
		t.Errorf("Projects.ListForUser on the transaction returned %d projects and the error %v, want 1", len(listed), err)
	}

	// Outside it they are not: the calls opened no transaction of their own.
	outside, err := usersRepo.ByContact(ctx, db, contact)
	checkNotFound(t, "Users.ByContact on the pool before the transaction ended", outside, err)

	if err := tx.Rollback(); err != nil {
		t.Fatalf("roll the transaction back: %v", err)
	}
	after, err := usersRepo.ByContact(ctx, db, contact)
	checkNotFound(t, "Users.ByContact on the pool after the rollback", after, err)
	gone, err := projectsRepo.ByID(ctx, db, p.ID)
	checkNotFound(t, "Projects.ByID on the pool after the rollback", gone, err)
	role, err := membersRepo.Role(ctx, db, p.ID, u.ID)
	checkNotFound(t, "Members.Role on the pool after the rollback", role, err)
}

// recordingDBTX is a DBTX that hands every call to the DBTX behind it and
// records the text of the statement.
type recordingDBTX struct {
	next       store.DBTX
	statements []string
}

func (r *recordingDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r.statements = append(r.statements, query)
	return r.next.ExecContext(ctx, query, args...)
}

func (r *recordingDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.statements = append(r.statements, query)
	return r.next.QueryContext(ctx, query, args...)
}

func (r *recordingDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.statements = append(r.statements, query)
	return r.next.QueryRowContext(ctx, query, args...)
}

// AC-01-19: every repository method executes one constant SQL statement on the
// DBTX it is given and nothing else: one call for one method call, also when
// it fails or finds nothing, with the same text for other values, and with the
// values as parameters, never in the text.
func TestRepositoryMethodsExecuteOneConstantStatement(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	rec := &recordingDBTX{next: db}

	// statement returns the one statement executed since the last call and
	// asserts that its text holds none of the values.
	statement := func(what string, values ...string) string {
		t.Helper()
		got := rec.statements
		rec.statements = nil
		if len(got) != 1 {
			t.Fatalf("%s executed %d statements on its DBTX, want exactly 1: %q", what, len(got), got)
		}
		for _, value := range values {
			if strings.Contains(got[0], value) {
				t.Errorf("%s: the text of the statement holds the value %q, want it as a parameter:\n%s", what, value, got[0])
			}
		}
		return got[0]
	}
	// same asserts that two calls of one method executed the same text.
	same := func(what, first, second string) {
		t.Helper()
		if first != second {
			t.Errorf("%s executed two different statements for two sets of values, want one constant text:\n%s\n%s", what, first, second)
		}
	}

	const (
		contactA, contactB     = "zz-contact-a-7f3a@example.test", "zz-contact-b-91c4@example.test"
		titleA, titleB         = "zz-title-a-55e0", "zz-title-b-c61e"
		traditionA, traditionB = "zz-tradition-a-2b8d", "zz-tradition-b-0d47"
	)

	a, err := usersRepo.Create(ctx, rec, contactA, "")
	if err != nil {
		t.Fatalf("Users.Create: %v", err)
	}
	createA := statement("Users.Create", contactA)
	b, err := usersRepo.Create(ctx, rec, contactB, "")
	if err != nil {
		t.Fatalf("Users.Create: %v", err)
	}
	same("Users.Create", createA, statement("Users.Create", contactB))
	if _, err := usersRepo.Create(ctx, rec, contactA, ""); !store.IsUniqueViolation(err) {
		t.Fatalf("Users.Create with a duplicate contact returned the error %v, want a unique violation", err)
	}
	same("Users.Create", createA, statement("Users.Create that fails", contactA))

	if _, err := usersRepo.ByID(ctx, rec, a.ID); err != nil {
		t.Fatalf("Users.ByID: %v", err)
	}
	byID := statement("Users.ByID", a.ID.String())
	if _, err := usersRepo.ByID(ctx, rec, uuid.NewV7()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Users.ByID of an unknown id returned the error %v, want ErrNotFound", err)
	}
	same("Users.ByID", byID, statement("Users.ByID that finds nothing"))

	if _, err := usersRepo.ByContact(ctx, rec, contactA); err != nil {
		t.Fatalf("Users.ByContact: %v", err)
	}
	byContact := statement("Users.ByContact", contactA)
	if _, err := usersRepo.ByContact(ctx, rec, contactB); err != nil {
		t.Fatalf("Users.ByContact: %v", err)
	}
	same("Users.ByContact", byContact, statement("Users.ByContact", contactB))

	p, err := projectsRepo.Create(ctx, rec, store.Project{OwnerID: a.ID, Title: titleA, Tradition: traditionA, RetentionUntil: retention})
	if err != nil {
		t.Fatalf("Projects.Create: %v", err)
	}
	createProject := statement("Projects.Create", titleA, traditionA, a.ID.String(), p.ID.String())
	q, err := projectsRepo.Create(ctx, rec, store.Project{OwnerID: b.ID, Title: titleB, Tradition: traditionB, RetentionUntil: retention})
	if err != nil {
		t.Fatalf("Projects.Create: %v", err)
	}
	same("Projects.Create", createProject, statement("Projects.Create", titleB, traditionB, b.ID.String(), q.ID.String()))

	if _, err := projectsRepo.ByID(ctx, rec, p.ID); err != nil {
		t.Fatalf("Projects.ByID: %v", err)
	}
	projectByID := statement("Projects.ByID", p.ID.String())
	if _, err := projectsRepo.ByID(ctx, rec, q.ID); err != nil {
		t.Fatalf("Projects.ByID: %v", err)
	}
	same("Projects.ByID", projectByID, statement("Projects.ByID", q.ID.String()))

	if err := membersRepo.Add(ctx, rec, p.ID, a.ID, store.RoleOwner); err != nil {
		t.Fatalf("Members.Add: %v", err)
	}
	add := statement("Members.Add", p.ID.String(), a.ID.String())
	if err := membersRepo.Add(ctx, rec, q.ID, a.ID, store.RolePress); err != nil {
		t.Fatalf("Members.Add: %v", err)
	}
	same("Members.Add", add, statement("Members.Add", q.ID.String(), a.ID.String()))

	if _, err := membersRepo.Role(ctx, rec, p.ID, a.ID); err != nil {
		t.Fatalf("Members.Role: %v", err)
	}
	role := statement("Members.Role", p.ID.String(), a.ID.String())
	if _, err := membersRepo.Role(ctx, rec, q.ID, b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Members.Role without a membership returned the error %v, want ErrNotFound", err)
	}
	same("Members.Role", role, statement("Members.Role that finds nothing", q.ID.String(), b.ID.String()))

	listed, err := projectsRepo.ListForUser(ctx, rec, a.ID)
	if err != nil || len(listed) != 2 {
		t.Fatalf("Projects.ListForUser returned %d projects and the error %v, want 2 and nil", len(listed), err)
	}
	list := statement("Projects.ListForUser", a.ID.String())
	none, err := projectsRepo.ListForUser(ctx, rec, b.ID)
	if err != nil || len(none) != 0 {
		t.Fatalf("Projects.ListForUser returned %d projects and the error %v, want none and nil", len(none), err)
	}
	same("Projects.ListForUser", list, statement("Projects.ListForUser that finds nothing", b.ID.String()))
}

// AC-01-19: a repository runs on a single connection as it does on the pool.
func TestRepositoriesRunOnASingleConnection(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("take a connection of the pool: %v", err)
	}
	defer conn.Close()

	u, err := usersRepo.Create(ctx, conn, "conn-1@example.test", "")
	if err != nil {
		t.Fatalf("Users.Create on a connection: %v", err)
	}
	got, err := usersRepo.ByID(ctx, db, u.ID)
	if err != nil {
		t.Fatalf("Users.ByID on the pool of a user created on a connection: %v", err)
	}
	checkSameUser(t, "Users.ByID on the pool", got, u)
}

// AC-01-20: ListForUser returns exactly the projects in which the user has a
// membership, whatever the role, newest first, with ties broken by id in
// descending byte order. Owning a project without a membership does not list
// it, and a user without memberships and an unknown id give no project.
func TestProjectsListForUserReturnsTheMembershipsNewestFirst(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	u := newUser(t, db, "member-1@example.test")
	v := newUser(t, db, "owner-1@example.test")

	p1 := newProject(t, db, v.ID, "Card 1")
	p2 := newProject(t, db, v.ID, "Card 2")
	p3 := newProject(t, db, v.ID, "Card 3")
	p4 := newProject(t, db, v.ID, "Card 4")
	// Three more at the instant of p1 and p4, with ids whose order is neither
	// that of their creation nor its reverse.
	tied := []store.Project{p1, p4}
	for i, first := range []byte{0x50, 0x10, 0x90} {
		id := uuid.NewV7()
		id[0] = first
		p, err := projectsRepo.Create(ctx, db, store.Project{ID: id, OwnerID: v.ID, Title: fmt.Sprintf("Card tied %d", i+1), RetentionUntil: retention})
		if err != nil {
			t.Fatalf("Projects.Create with a given id: %v", err)
		}
		tied = append(tied, p)
	}

	memberships := []struct {
		project store.Project
		role    store.Role
	}{
		{p1, store.RoleOwner},
		{p2, store.RoleFamily},
		{p4, store.RolePress},
		{tied[2], store.RoleFamily},
		{tied[3], store.RolePress},
		{tied[4], store.RoleOwner},
	}
	for _, m := range memberships {
		if err := membersRepo.Add(ctx, db, m.project.ID, u.ID, m.role); err != nil {
			t.Fatalf("Members.Add(%q, %q): %v", m.project.Title, m.role, err)
		}
	}
	// Another user's membership of p3 does not list it for u.
	other := newUser(t, db, "member-2@example.test")
	if err := membersRepo.Add(ctx, db, p3.ID, other.ID, store.RoleFamily); err != nil {
		t.Fatalf("Members.Add for another user: %v", err)
	}

	base := time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)
	setCreated := func(p store.Project, at time.Time) {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE projects SET created_at = $1 WHERE id = $2", at, p.ID); err != nil {
			t.Fatalf("set created_at of %q: %v", p.Title, err)
		}
	}
	for _, p := range tied {
		setCreated(p, base)
	}
	setCreated(p2, base.Add(time.Hour))
	setCreated(p3, base.Add(2*time.Hour))

	// p2 is the newest; the five of one instant follow, the greater id first.
	slices.SortFunc(tied, func(x, y store.Project) int { return y.ID.Compare(x.ID) })
	want := []uuid.UUID{p2.ID}
	for _, p := range tied {
		want = append(want, p.ID)
	}

	got, err := projectsRepo.ListForUser(ctx, db, u.ID)
	if err != nil {
		t.Fatalf("ListForUser returned the error %v, want nil", err)
	}
	var gotIDs []uuid.UUID
	for _, p := range got {
		gotIDs = append(gotIDs, p.ID)
	}
	if !slices.Equal(gotIDs, want) {
		t.Errorf("ListForUser returned the projects\n %v\nwant, newest first and the greater id first among equals,\n %v", gotIDs, want)
	}
	for _, p := range got {
		byID, err := projectsRepo.ByID(ctx, db, p.ID)
		if err != nil {
			t.Fatalf("Projects.ByID of a listed project: %v", err)
		}
		checkSameProject(t, "ListForUser, for the project "+byID.Title+",", p, byID)
	}

	none, err := projectsRepo.ListForUser(ctx, db, v.ID)
	if err != nil || len(none) != 0 {
		t.Errorf("ListForUser for the owner without a membership returned %d projects and the error %v, want none and nil", len(none), err)
	}
	none, err = projectsRepo.ListForUser(ctx, db, uuid.NewV7())
	if err != nil || len(none) != 0 {
		t.Errorf("ListForUser for an id that is no user returned %d projects and the error %v, want none and nil", len(none), err)
	}
	one, err := projectsRepo.ListForUser(ctx, db, other.ID)
	if err != nil || len(one) != 1 || one[0].ID != p3.ID {
		t.Errorf("ListForUser for the member of one project returned %d projects and the error %v, want that project", len(one), err)
	}
}

// AC-01-20: Members.Add fails with a unique violation for a second membership
// of a pair and leaves the stored role, with a foreign-key violation for an
// unknown project or user, and with a check violation, SQLSTATE 23514, for a
// role that is none of the three. None of them adds a row.
func TestMembersAddRejectsDuplicatesUnknownIdsAndUnknownRoles(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	owner := newUser(t, db, "owner-1@example.test")
	member := newUser(t, db, "member-1@example.test")
	project := newProject(t, db, owner.ID, "Card A")
	if err := membersRepo.Add(ctx, db, project.ID, member.ID, store.RoleFamily); err != nil {
		t.Fatalf("Members.Add: %v", err)
	}
	const memberships = "SELECT count(*) FROM project_members"

	t.Run("a second membership of the pair", func(t *testing.T) {
		for _, role := range []store.Role{store.RolePress, store.RoleFamily} {
			err := membersRepo.Add(ctx, db, project.ID, member.ID, role)
			if !store.IsUniqueViolation(err) {
				t.Errorf("a second Members.Add of the pair with the role %q returned the error %v, want one for which IsUniqueViolation is true", role, err)
			}
			if store.IsForeignKeyViolation(err) {
				t.Errorf("the error of a second membership is also a foreign-key violation: %v", err)
			}
		}
		got, err := membersRepo.Role(ctx, db, project.ID, member.ID)
		if err != nil || got != store.RoleFamily {
			t.Errorf("Members.Role after the refused second membership = %q, %v; want the first role, family", got, err)
		}
	})

	t.Run("an unknown project", func(t *testing.T) {
		err := membersRepo.Add(ctx, db, uuid.NewV7(), member.ID, store.RoleFamily)
		if !store.IsForeignKeyViolation(err) {
			t.Errorf("Members.Add with an unknown project returned the error %v, want one for which IsForeignKeyViolation is true", err)
		}
		if store.IsUniqueViolation(err) {
			t.Errorf("the error of an unknown project is also a unique violation: %v", err)
		}
	})

	t.Run("an unknown user", func(t *testing.T) {
		err := membersRepo.Add(ctx, db, project.ID, uuid.NewV7(), store.RoleFamily)
		if !store.IsForeignKeyViolation(err) {
			t.Errorf("Members.Add with an unknown user returned the error %v, want one for which IsForeignKeyViolation is true", err)
		}
	})

	for _, role := range []store.Role{"admin", "", "Owner", "owner ", "OWNER"} {
		t.Run(fmt.Sprintf("the role %q", role), func(t *testing.T) {
			err := membersRepo.Add(ctx, db, project.ID, owner.ID, role)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Fatalf("errors.As finds no *pgconn.PgError in the error of Members.Add with the role %q: %v", role, err)
			}
			if pgErr.Code != "23514" {
				t.Errorf("Members.Add with the role %q failed with SQLSTATE %q, want 23514", role, pgErr.Code)
			}
			if store.IsUniqueViolation(err) || store.IsForeignKeyViolation(err) {
				t.Errorf("the error of a role the CHECK refuses is a unique or a foreign-key violation: %v", err)
			}
		})
	}

	if n := countRows(t, db, memberships); n != 1 {
		t.Errorf("the table holds %d memberships after the refused calls, want the 1 that was added", n)
	}
}

// AC-01-20: Projects.Create fails with a foreign-key violation for an owner
// that is no user and with a unique violation for an id that a project already
// has. Neither adds a row.
func TestProjectsCreateRejectsAnUnknownOwnerAndADuplicateID(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	owner := newUser(t, db, "owner-1@example.test")
	p1 := newProject(t, db, owner.ID, "Card A")

	got, err := projectsRepo.Create(ctx, db, store.Project{OwnerID: uuid.NewV7(), Title: "Card B", RetentionUntil: retention})
	if !store.IsForeignKeyViolation(err) {
		t.Errorf("Projects.Create with an unknown owner returned the error %v, want one for which IsForeignKeyViolation is true", err)
	}
	if got != (store.Project{}) {
		t.Errorf("Projects.Create with an unknown owner returned %s together with its error, want the zero value", projectText(got))
	}

	got, err = projectsRepo.Create(ctx, db, store.Project{ID: p1.ID, OwnerID: owner.ID, Title: "Card C", RetentionUntil: retention})
	if !store.IsUniqueViolation(err) {
		t.Errorf("Projects.Create with the id of another project returned the error %v, want one for which IsUniqueViolation is true", err)
	}
	if got != (store.Project{}) {
		t.Errorf("Projects.Create with a duplicate id returned %s together with its error, want the zero value", projectText(got))
	}

	if n := countRows(t, db, "SELECT count(*) FROM projects"); n != 1 {
		t.Errorf("the table holds %d projects after the refused calls, want the 1 that was created", n)
	}
	kept, err := projectsRepo.ByID(ctx, db, p1.ID)
	if err != nil {
		t.Fatalf("Projects.ByID of the first project: %v", err)
	}
	checkSameProject(t, "Projects.ByID after the refused duplicate", kept, p1)
}

// AC-01-20: the text of a repository error contains no contact: neither that
// of a duplicate contact nor that of a lookup that finds nothing.
func TestRepositoryErrorsDoNotContainTheContact(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "zz-dup-7f3a@example.test"
	newUser(t, db, contact)

	_, err := usersRepo.Create(ctx, db, contact, "")
	if !store.IsUniqueViolation(err) {
		t.Fatalf("a second Users.Create with the contact returned the error %v, want a unique violation", err)
	}
	if text := err.Error(); strings.Contains(text, contact) || strings.Contains(text, "zz-dup-7f3a") {
		t.Errorf("the error text of a duplicate contact contains the contact: %q", text)
	}

	const missing = "zz-missing-5e2b@example.test"
	_, err = usersRepo.ByContact(ctx, db, missing)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Users.ByContact of an unused contact returned the error %v, want ErrNotFound", err)
	}
	if text := err.Error(); strings.Contains(text, "zz-missing-5e2b") {
		t.Errorf("the error text of a lookup contains the contact: %q", text)
	}
}

// AC-01-20: the foreign keys are those of the DDL: deleting a project deletes
// its memberships, and deleting a user that owns a project or holds a
// membership fails with a foreign-key violation.
func TestIdentityForeignKeysCascadeFromProjectsAndProtectUsers(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	u := newUser(t, db, "member-1@example.test")
	v := newUser(t, db, "owner-1@example.test")
	p1 := newProject(t, db, v.ID, "Card 1")
	p2 := newProject(t, db, v.ID, "Card 2")
	for _, p := range []store.Project{p1, p2} {
		if err := membersRepo.Add(ctx, db, p.ID, u.ID, store.RoleFamily); err != nil {
			t.Fatalf("Members.Add: %v", err)
		}
	}

	if _, err := db.ExecContext(ctx, "DELETE FROM projects WHERE id = $1", p1.ID); err != nil {
		t.Fatalf("delete a project that has a membership: %v, want the membership to go with it", err)
	}
	role, err := membersRepo.Role(ctx, db, p1.ID, u.ID)
	checkNotFound(t, "Members.Role after its project was deleted", role, err)
	if got, err := membersRepo.Role(ctx, db, p2.ID, u.ID); err != nil || got != store.RoleFamily {
		t.Errorf("Members.Role of the other project = %q, %v; want family: only the memberships of the deleted project go", got, err)
	}
	gone, err := projectsRepo.ByID(ctx, db, p1.ID)
	checkNotFound(t, "Projects.ByID after the project was deleted", gone, err)

	_, err = db.ExecContext(ctx, "DELETE FROM users WHERE id = $1", v.ID)
	if !store.IsForeignKeyViolation(err) {
		t.Errorf("deleting a user that owns a project returned the error %v, want a foreign-key violation", err)
	}
	_, err = db.ExecContext(ctx, "DELETE FROM users WHERE id = $1", u.ID)
	if !store.IsForeignKeyViolation(err) {
		t.Errorf("deleting a user that holds a membership returned the error %v, want a foreign-key violation", err)
	}
	if n := countRows(t, db, "SELECT count(*) FROM users"); n != 2 {
		t.Errorf("the table holds %d users after the refused deletes, want 2", n)
	}
}

// AC-01-21: a uuid.UUID crosses database/sql as itself: as an argument and a
// scan destination, as NULL through a pointer and through sql.Null, and as an
// array.
func TestUUIDCrossesDatabaseSQLAsItself(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	id := uuid.NewV7()

	t.Run("an argument and a scan destination", func(t *testing.T) {
		var got uuid.UUID
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid", id).Scan(&got); err != nil {
			t.Fatalf("SELECT $1::uuid with a uuid.UUID: %v", err)
		}
		if got != id {
			t.Errorf("the uuid came back as %v, want %v", got, id)
		}
		var typ string
		if err := db.QueryRowContext(ctx, "SELECT pg_typeof($1::uuid)::text", id).Scan(&typ); err != nil {
			t.Fatalf("SELECT pg_typeof($1::uuid)::text: %v", err)
		}
		if typ != "uuid" {
			t.Errorf("pg_typeof = %q, want uuid", typ)
		}
		var text string
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid::text", id).Scan(&text); err != nil {
			t.Fatalf("SELECT $1::uuid::text: %v", err)
		}
		if text != id.String() {
			t.Errorf("the database holds the uuid as %q, want id.String(), %q", text, id.String())
		}
	})

	t.Run("NULL into a pointer", func(t *testing.T) {
		seed := uuid.NewV7()
		got := &seed
		if err := db.QueryRowContext(ctx, "SELECT NULL::uuid").Scan(&got); err != nil {
			t.Fatalf("scan NULL into a *uuid.UUID: %v", err)
		}
		if got != nil {
			t.Errorf("NULL scanned into a *uuid.UUID as %v, want nil", *got)
		}
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid", id).Scan(&got); err != nil {
			t.Fatalf("scan a uuid into a *uuid.UUID: %v", err)
		}
		if got == nil || *got != id {
			t.Errorf("a uuid scanned into a *uuid.UUID as %v, want %v", got, id)
		}
	})

	t.Run("NULL into sql.Null", func(t *testing.T) {
		got := sql.Null[uuid.UUID]{V: uuid.NewV7(), Valid: true}
		if err := db.QueryRowContext(ctx, "SELECT NULL::uuid").Scan(&got); err != nil {
			t.Fatalf("scan NULL into an sql.Null[uuid.UUID]: %v", err)
		}
		if got.Valid {
			t.Errorf("NULL scanned into an sql.Null[uuid.UUID] as valid: %v", got.V)
		}
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid", id).Scan(&got); err != nil {
			t.Fatalf("scan a uuid into an sql.Null[uuid.UUID]: %v", err)
		}
		if !got.Valid || got.V != id {
			t.Errorf("a uuid scanned into an sql.Null[uuid.UUID] as %+v, want %v", got, id)
		}
	})

	t.Run("a pointer argument", func(t *testing.T) {
		var none *uuid.UUID
		var isNull bool
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid IS NULL", none).Scan(&isNull); err != nil {
			t.Fatalf("SELECT $1::uuid IS NULL with a nil *uuid.UUID: %v", err)
		}
		if !isNull {
			t.Errorf("a nil *uuid.UUID argument is not NULL")
		}
		var got uuid.UUID
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid", &id).Scan(&got); err != nil {
			t.Fatalf("SELECT $1::uuid with a *uuid.UUID: %v", err)
		}
		if got != id {
			t.Errorf("a *uuid.UUID argument came back as %v, want %v", got, id)
		}
	})

	t.Run("an array", func(t *testing.T) {
		ids := []uuid.UUID{uuid.NewV7(), uuid.NewV7()}
		var got []uuid.UUID
		if err := db.QueryRowContext(ctx, "SELECT $1::uuid[]", ids).Scan(&got); err != nil {
			t.Fatalf("SELECT $1::uuid[] with a []uuid.UUID: %v", err)
		}
		if !slices.Equal(got, ids) {
			t.Errorf("the array came back as %v, want %v", got, ids)
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM unnest($1::uuid[]) AS e(id) WHERE e.id = ANY($2)", ids, ids[:1]).Scan(&n); err != nil {
			t.Fatalf("use a []uuid.UUID with ANY: %v", err)
		}
		if n != 1 {
			t.Errorf("uuid = ANY([]uuid.UUID) matched %d of 2 elements, want 1", n)
		}
	})
}

// AC-01-21: the id columns are of type uuid and hold the id as id.String():
// the stored text of a user's id is u.ID.String(), and a repository finds the
// row by the id that the database returns.
func TestUserIDIsStoredAsAUUID(t *testing.T) {
	db := storetest.DB(t)
	ctx := t.Context()
	const contact = "owner-1@example.test"
	u := newUser(t, db, contact)

	var text string
	if err := db.QueryRowContext(ctx, "SELECT id::text FROM users WHERE contact = $1", contact).Scan(&text); err != nil {
		t.Fatalf("SELECT id::text: %v", err)
	}
	if text != u.ID.String() {
		t.Errorf("the stored text of the id is %q, want u.ID.String(), %q", text, u.ID.String())
	}

	columns := []struct{ table, column string }{
		{"users", "id"},
		{"projects", "id"},
		{"projects", "owner_id"},
		{"project_members", "project_id"},
		{"project_members", "user_id"},
	}
	for _, c := range columns {
		var dataType string
		err := db.QueryRowContext(ctx,
			"SELECT data_type::text FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2",
			c.table, c.column).Scan(&dataType)
		if err != nil {
			t.Fatalf("read the type of %s.%s: %v", c.table, c.column, err)
		}
		if dataType != "uuid" {
			t.Errorf("the column %s.%s has the type %q, want uuid", c.table, c.column, dataType)
		}
	}

	var scanned uuid.UUID
	if err := db.QueryRowContext(ctx, "SELECT id FROM users WHERE contact = $1", contact).Scan(&scanned); err != nil {
		t.Fatalf("scan the id column into a uuid.UUID: %v", err)
	}
	if scanned != u.ID {
		t.Errorf("the id column scanned as %v, want %v", scanned, u.ID)
	}
	var found string
	if err := db.QueryRowContext(ctx, "SELECT contact FROM users WHERE id = $1", u.ID).Scan(&found); err != nil {
		t.Fatalf("find the user with its uuid.UUID as the argument: %v", err)
	}
	if found != contact {
		t.Errorf("the user found by its id has the contact %q, want %q", found, contact)
	}
}
