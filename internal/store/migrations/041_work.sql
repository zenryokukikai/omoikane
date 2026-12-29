-- Work tracking: what is in progress, how far along, what came out of it.
--
-- Four generic types only: project (the existing projects table plus a
-- work_projects row that puts it on the board), task, report, artifact.
-- Nothing here is specific to software development, so sales or contract
-- work fits the same shape. librarian_tasks is a different thing (the
-- librarians' own job queue) and is deliberately not reused.
--
-- Tasks, reports and artifacts each live in exactly one space. A report
-- or artifact attached to a task always carries the task's space.
--
-- NOTE: shipped migration version numbers are never reusable.
CREATE TABLE IF NOT EXISTS work_projects (
    project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    state      TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active','done')),
    goal       TEXT NOT NULL DEFAULT ''   -- what "finished" means, one or two lines
);

CREATE TABLE IF NOT EXISTS work_tasks (
    id           TEXT PRIMARY KEY,        -- "wt-<8 hex>"
    project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    space_id     TEXT NOT NULL DEFAULT 'internal' REFERENCES spaces(id),
    title        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'todo'
                 CHECK (status IN ('todo','doing','blocked','needs_decision','done','cancelled')),
    status_note  TEXT NOT NULL DEFAULT '', -- why it is stopped / what has to be decided
    assignee     TEXT NOT NULL DEFAULT '', -- user id or a plain name
    due_on       TEXT NOT NULL DEFAULT '', -- YYYY-MM-DD or ''
    created_by   TEXT NOT NULL,
    created_at   TIMESTAMP NOT NULL,
    updated_at   TIMESTAMP NOT NULL,       -- last edit, report or artifact
    completed_at TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_work_tasks_project ON work_tasks(project_id, status);

-- Append-only: who reported what, when. A status change is a row too
-- (from_status / to_status), so the history can be reconstructed.
CREATE TABLE IF NOT EXISTS work_reports (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id     TEXT REFERENCES work_tasks(id) ON DELETE CASCADE, -- NULL = about the whole project
    space_id    TEXT NOT NULL DEFAULT 'internal' REFERENCES spaces(id),
    body        TEXT NOT NULL DEFAULT '',
    from_status TEXT NOT NULL DEFAULT '',
    to_status   TEXT NOT NULL DEFAULT '',
    created_by  TEXT NOT NULL,
    created_at  TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_work_reports_project ON work_reports(project_id, id);
CREATE INDEX IF NOT EXISTS idx_work_reports_task ON work_reports(task_id, id);

-- An output: a link (PR, document) or an uploaded attachment.
CREATE TABLE IF NOT EXISTS work_artifacts (
    id            TEXT PRIMARY KEY,       -- "wa-<8 hex>"
    project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id       TEXT REFERENCES work_tasks(id) ON DELETE CASCADE,
    space_id      TEXT NOT NULL DEFAULT 'internal' REFERENCES spaces(id),
    title         TEXT NOT NULL,
    url           TEXT NOT NULL DEFAULT '',
    attachment_id TEXT REFERENCES attachments(id),
    created_by    TEXT NOT NULL,
    created_at    TIMESTAMP NOT NULL,
    CHECK ((url != '') != (attachment_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_work_artifacts_project ON work_artifacts(project_id, created_at);
