CREATE TABLE users (
  id         uuid        PRIMARY KEY,
  contact    text        NOT NULL UNIQUE,
  locale     text        NOT NULL DEFAULT 'en',
  auth       jsonb       NOT NULL DEFAULT '{}', -- one-time code and sessions, written by internal/auth
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE projects (
  id              uuid        PRIMARY KEY,
  owner_id        uuid        NOT NULL REFERENCES users(id),
  title           text        NOT NULL,
  tradition       text        NOT NULL DEFAULT '',
  wedding_date    date,
  retention_until timestamptz NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE project_members (
  project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id    uuid NOT NULL REFERENCES users(id),
  role       text NOT NULL CHECK (role IN ('owner', 'family', 'press')),
  PRIMARY KEY (project_id, user_id)
);
CREATE INDEX project_members_user_id ON project_members (user_id);
