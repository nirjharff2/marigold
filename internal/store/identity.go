package store

import (
	"context"
	"time"
	"uuid"
)

// Role is what a member may do in a project. The database accepts exactly the
// three constants.
type Role string

// The values of project_members.role.
const (
	RoleOwner  Role = "owner"
	RoleFamily Role = "family"
	RolePress  Role = "press"
)

// User is a row of users, without its auth column.
type User struct {
	ID        uuid.UUID
	Contact   string
	Locale    string
	CreatedAt time.Time
}

// Project is a row of projects. WeddingDate is a calendar day: nil when the day is
// not set, and midnight UTC of the day when the row is read from the database.
type Project struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Title          string
	Tradition      string
	WeddingDate    *time.Time
	RetentionUntil time.Time
	CreatedAt      time.Time
}

// Users is the repository of the users table. It has no state: use store.Users{}.
type Users struct{}

// Create inserts a user with a new version 7 UUID and returns the stored row.
// contact is stored as given; an empty locale becomes the column default "en". A
// contact that exists already fails with an error for which IsUniqueViolation is
// true.
func (Users) Create(ctx context.Context, q DBTX, contact, locale string) (User, error) {
	panic("harness:stub phase-01")
}

// ByID returns the user with that id, or ErrNotFound.
func (Users) ByID(ctx context.Context, q DBTX, id uuid.UUID) (User, error) {
	panic("harness:stub phase-01")
}

// ByContact returns the user whose contact equals contact byte for byte, or
// ErrNotFound.
func (Users) ByContact(ctx context.Context, q DBTX, contact string) (User, error) {
	panic("harness:stub phase-01")
}

// Projects is the repository of the projects table. It has no state: use
// store.Projects{}.
type Projects struct{}

// Create inserts p and returns the stored row. A zero p.ID becomes a new version 7
// UUID and a zero p.CreatedAt the database's now(). It adds no membership. An
// owner that is not a user fails with an error for which IsForeignKeyViolation is
// true.
func (Projects) Create(ctx context.Context, q DBTX, p Project) (Project, error) {
	panic("harness:stub phase-01")
}

// ByID returns the project with that id, or ErrNotFound.
func (Projects) ByID(ctx context.Context, q DBTX, id uuid.UUID) (Project, error) {
	panic("harness:stub phase-01")
}

// ListForUser returns the projects in which userID has a membership of any role,
// newest first: by created_at descending, then by id descending. It returns no
// project and a nil error when there is none.
func (Projects) ListForUser(ctx context.Context, q DBTX, userID uuid.UUID) ([]Project, error) {
	panic("harness:stub phase-01")
}

// Members is the repository of the project_members table. It has no state: use
// store.Members{}.
type Members struct{}

// Add inserts the membership of userID in projectID with role. A membership that
// exists already fails with an error for which IsUniqueViolation is true; a
// project or a user that does not exist fails with one for which
// IsForeignKeyViolation is true.
func (Members) Add(ctx context.Context, q DBTX, projectID, userID uuid.UUID, role Role) error {
	panic("harness:stub phase-01")
}

// Role returns the role of userID in projectID, or ErrNotFound when there is no
// such membership.
func (Members) Role(ctx context.Context, q DBTX, projectID, userID uuid.UUID) (Role, error) {
	panic("harness:stub phase-01")
}
