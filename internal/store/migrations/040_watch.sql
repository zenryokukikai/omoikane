-- New-arrival watch (issue #166 step 5). Per (user, source) cursor so
-- each periodic run fetches only what is new since the last one, and a
-- log of every run's decision — what was notified and what was not —
-- so "why was I (not) told?" can be answered later.
--
-- NOTE: shipped migration version numbers are never reusable.
CREATE TABLE IF NOT EXISTS watch_cursors (
    user_id    TEXT NOT NULL,
    source     TEXT NOT NULL,            -- gmail | slack | drive
    cursor     TEXT NOT NULL DEFAULT '', -- source-specific (epoch secs / slack ts / RFC3339)
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_id, source)
);

CREATE TABLE IF NOT EXISTS watch_notifications (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     TEXT NOT NULL,
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    items_seen  INTEGER NOT NULL DEFAULT 0, -- new items the run looked at
    notified    INTEGER NOT NULL DEFAULT 0, -- 1 = a message was sent
    message     TEXT NOT NULL DEFAULT '',   -- what the owner was told
    decisions   TEXT NOT NULL DEFAULT '[]', -- JSON: [{ref, notify, reason}]
    feedback    TEXT NOT NULL DEFAULT ''    -- owner reaction: useful | not_needed | ''
);
CREATE INDEX IF NOT EXISTS idx_watch_notifications_user ON watch_notifications(user_id, created_at);
