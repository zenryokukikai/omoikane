-- A fixed shape for progress, so a reader finds the same thing in the
-- same place every time: a task says when it is finished, a report says
-- where things stand (body), what got done and what comes next.
-- Rows written before this keep their text; the new columns are ''.
--
-- NOTE: shipped migration version numbers are never reusable.
ALTER TABLE work_tasks   ADD COLUMN done_when  TEXT NOT NULL DEFAULT '';
ALTER TABLE work_reports ADD COLUMN done_items TEXT NOT NULL DEFAULT '';
ALTER TABLE work_reports ADD COLUMN next_step  TEXT NOT NULL DEFAULT '';
-- The task's status_note as of this report: the note on the task is
-- cleared when it moves on, the history keeps what was asked.
ALTER TABLE work_reports ADD COLUMN status_note TEXT NOT NULL DEFAULT '';

-- Numbers measured at a report. The same name on the same task (or
-- project) over several reports is one line on a chart. Visibility is
-- the report's.
CREATE TABLE IF NOT EXISTS work_metrics (
    report_id INTEGER NOT NULL REFERENCES work_reports(id) ON DELETE CASCADE,
    name      TEXT NOT NULL,
    value     REAL NOT NULL,
    unit      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (report_id, name)
);
