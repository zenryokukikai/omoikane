-- Answers to the questions tasks stop on (needs_decision). Append-only
-- except for the receipt. Visibility is the task's.
--
-- NOTE: shipped migration version numbers are never reusable.
CREATE TABLE IF NOT EXISTS work_answers (
    id          TEXT PRIMARY KEY,
    task_id     TEXT NOT NULL REFERENCES work_tasks(id) ON DELETE CASCADE,
    question    TEXT NOT NULL,             -- status_note at the time
    answer      TEXT NOT NULL,
    asked_by    TEXT NOT NULL,             -- who is told about the answer
    answered_by TEXT NOT NULL,
    answered_at TIMESTAMP NOT NULL,
    received_by TEXT NOT NULL DEFAULT '',
    received_at TIMESTAMP                  -- NULL until acknowledged
);
CREATE INDEX IF NOT EXISTS idx_work_answers_task ON work_answers(task_id);
CREATE INDEX IF NOT EXISTS idx_work_answers_waiting ON work_answers(asked_by) WHERE received_at IS NULL;

-- Who wrote the question a task is stopped on.
ALTER TABLE work_tasks ADD COLUMN asked_by TEXT NOT NULL DEFAULT '';
UPDATE work_tasks SET asked_by = COALESCE(
    (SELECT r.created_by FROM work_reports r WHERE r.task_id = work_tasks.id AND r.to_status = 'needs_decision' ORDER BY r.id DESC LIMIT 1),
    created_by) WHERE status = 'needs_decision';
