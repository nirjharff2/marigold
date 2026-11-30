package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// The statements of the identity repositories. A uuid.UUID is an argument and a
// scan destination as it is: the driver encodes and decodes the uuid type itself.
const (
	// An empty locale takes the value that the column has as its default.
	insertUser = `INSERT INTO users (id, contact, locale)
VALUES ($1, $2, COALESCE(NULLIF($3, ''), 'en'))
RETURNING id, contact, locale, created_at`
	selectUserByID      = `SELECT id, contact, locale, created_at FROM users WHERE id = $1`
	selectUserByContact = `SELECT id, contact, locale, created_at FROM users WHERE contact = $1`

	// A NULL created_at is the database's now().
	insertProject = `INSERT INTO projects (id, owner_id, title, tradition, wedding_date, retention_until, created_at)
VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7, now()))
RETURNING id, owner_id, title, tradition, wedding_date, retention_until, created_at`
	selectProjectByID = `SELECT id, owner_id, title, tradition, wedding_date, retention_until, created_at
FROM projects WHERE id = $1`
	// The membership is a predicate of the statement: a project without a
	// row for the user is never a candidate.
	selectProjectsOfMember = `SELECT p.id, p.owner_id, p.title, p.tradition, p.wedding_date, p.retention_until, p.created_at
FROM projects p
JOIN project_members m ON m.project_id = p.id
WHERE m.user_id = $1
ORDER BY p.created_at DESC, p.id DESC`

	insertMember     = `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, $3)`
	selectMemberRole = `SELECT role FROM project_members WHERE project_id = $1 AND user_id = $2`
)

// scanner is the Scan of *sql.Row and of *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// Users is the repository of the users table. It has no state: use store.Users{}.
type Users struct{}

// Create inserts a user with a new version 7 UUID and returns the stored row.
// contact is stored as given; an empty locale becomes the column default "en". A
// contact that exists already fails with an error for which IsUniqueViolation is
// true.
func (Users) Create(ctx context.Context, q DBTX, contact, locale string) (User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, insertUser, uuid.NewV7(), contact, locale))
	if err != nil {
		return User{}, fmt.Errorf("insert a user: %w", err)
	}
	return u, nil
}

// ByID returns the user with that id, or ErrNotFound.
func (Users) ByID(ctx context.Context, q DBTX, id uuid.UUID) (User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, selectUserByID, id))
	if err != nil {
		return User{}, fmt.Errorf("select a user by id: %w", err)
	}
	return u, nil
}

// ByContact returns the user whose contact equals contact byte for byte, or
// ErrNotFound.
func (Users) ByContact(ctx context.Context, q DBTX, contact string) (User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, selectUserByContact, contact))
	if err != nil {
		return User{}, fmt.Errorf("select a user by contact: %w", err)
	}
	return u, nil
}

// scanUser reads one row of the user columns. No row is ErrNotFound.
func scanUser(row scanner) (User, error) {
	var u User
	if err := row.Scan(&u.ID, &u.Contact, &u.Locale, &u.CreatedAt); err != nil {
		return User{}, notFound(err)
	}
	return u, nil
}

// Projects is the repository of the projects table. It has no state: use
// store.Projects{}.
type Projects struct{}

// Create inserts p and returns the stored row. A zero p.ID becomes a new version 7
// UUID and a zero p.CreatedAt the database's now(). It adds no membership. An
// owner that is not a user fails with an error for which IsForeignKeyViolation is
// true.
func (Projects) Create(ctx context.Context, q DBTX, p Project) (Project, error) {
	id := p.ID
	if id == uuid.Nil() {
		id = uuid.NewV7()
	}
	// A nil pointer is NULL.
	var weddingDate, createdAt *time.Time
	if p.WeddingDate != nil {
		day := calendarDay(*p.WeddingDate)
		weddingDate = &day
	}
	if !p.CreatedAt.IsZero() {
		createdAt = &p.CreatedAt
	}
	stored, err := scanProject(q.QueryRowContext(ctx, insertProject,
		id, p.OwnerID, p.Title, p.Tradition, weddingDate, p.RetentionUntil, createdAt))
	if err != nil {
		return Project{}, fmt.Errorf("insert a project: %w", err)
	}
	return stored, nil
}

// ByID returns the project with that id, or ErrNotFound.
func (Projects) ByID(ctx context.Context, q DBTX, id uuid.UUID) (Project, error) {
	p, err := scanProject(q.QueryRowContext(ctx, selectProjectByID, id))
	if err != nil {
		return Project{}, fmt.Errorf("select a project by id: %w", err)
	}
	return p, nil
}

// ListForUser returns the projects in which userID has a membership of any role,
// newest first: by created_at descending, then by id descending. It returns no
// project and a nil error when there is none.
func (Projects) ListForUser(ctx context.Context, q DBTX, userID uuid.UUID) ([]Project, error) {
	rows, err := q.QueryContext(ctx, selectProjectsOfMember, userID)
	if err != nil {
		return nil, fmt.Errorf("select the projects of a member: %w", err)
	}
	defer rows.Close()
	var projects []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("select the projects of a member: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("select the projects of a member: %w", err)
	}
	return projects, nil
}

// scanProject reads one row of the project columns. No row is ErrNotFound.
func scanProject(row scanner) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.OwnerID, &p.Title, &p.Tradition, &p.WeddingDate, &p.RetentionUntil, &p.CreatedAt)
	if err != nil {
		return Project{}, notFound(err)
	}
	if p.WeddingDate != nil {
		day := calendarDay(*p.WeddingDate)
		p.WeddingDate = &day
	}
	return p, nil
}

// calendarDay returns midnight UTC of the calendar day that t shows in its own
// location, whatever its time of day: the form in which a date column is written
// and read.
func calendarDay(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// Members is the repository of the project_members table. It has no state: use
// store.Members{}.
type Members struct{}

// Add inserts the membership of userID in projectID with role. A membership that
// exists already fails with an error for which IsUniqueViolation is true; a
// project or a user that does not exist fails with one for which
// IsForeignKeyViolation is true.
func (Members) Add(ctx context.Context, q DBTX, projectID, userID uuid.UUID, role Role) error {
	if _, err := q.ExecContext(ctx, insertMember, projectID, userID, string(role)); err != nil {
		return fmt.Errorf("insert a project member: %w", err)
	}
	return nil
}

// Role returns the role of userID in projectID, or ErrNotFound when there is no
// such membership.
func (Members) Role(ctx context.Context, q DBTX, projectID, userID uuid.UUID) (Role, error) {
	var role string
	if err := q.QueryRowContext(ctx, selectMemberRole, projectID, userID).Scan(&role); err != nil {
		return "", fmt.Errorf("select the role of a project member: %w", notFound(err))
	}
	return Role(role), nil
}

// notFound returns ErrNotFound for the error of a scan that found no row, and
// every other error as it is.
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
