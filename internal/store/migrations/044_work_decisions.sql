-- Decisions as records: what was asked in a fixed shape, what was chosen,
-- and what the reader has already seen of the overview.
--
-- decision is the JSON of store.WorkDecision ('' = asked before this
-- format). The question itself stays in status_note.
--
-- NOTE: shipped migration version numbers are never reusable.
ALTER TABLE work_tasks   ADD COLUMN decision TEXT NOT NULL DEFAULT '';
ALTER TABLE work_answers ADD COLUMN decision TEXT NOT NULL DEFAULT '';
ALTER TABLE work_answers ADD COLUMN choice   TEXT NOT NULL DEFAULT ''; -- label of the option taken, '' = free answer

-- A decision also happens outside the answer box: the task simply moves
-- on with a report. That report keeps what had been asked.
ALTER TABLE work_reports ADD COLUMN decision TEXT NOT NULL DEFAULT '';
ALTER TABLE work_reports ADD COLUMN question TEXT NOT NULL DEFAULT '';
UPDATE work_reports SET question = COALESCE(
    (SELECT q.status_note FROM work_reports q
      WHERE q.task_id = work_reports.task_id AND q.id < work_reports.id AND q.status_note != ''
      ORDER BY q.id DESC LIMIT 1), '')
 WHERE from_status = 'needs_decision' AND body != '';

-- Repositories whose activity belongs to the project: JSON array of
-- "owner/name". A repository named like the project id needs no entry.
ALTER TABLE work_projects ADD COLUMN repos TEXT NOT NULL DEFAULT '[]';

-- "What changed since I last looked": since is where the current visit's
-- list starts, seen_at the last page load.
CREATE TABLE IF NOT EXISTS overview_visits (
    user_id TEXT PRIMARY KEY,
    since   TIMESTAMP NOT NULL,
    seen_at TIMESTAMP NOT NULL
);
