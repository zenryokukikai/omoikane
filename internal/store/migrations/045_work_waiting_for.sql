-- Who or what a blocked task waits for, as a short name of its own: the
-- reason (status_note) is a sentence and cannot be grouped.
-- '' = stopped before this column existed.
--
-- NOTE: shipped migration version numbers are never reusable.
ALTER TABLE work_tasks ADD COLUMN waiting_for TEXT NOT NULL DEFAULT '';
