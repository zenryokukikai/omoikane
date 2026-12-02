-- Per-user external account connections (issue #166): a personal
-- librarian acts on its owner's Google Workspace / Slack with the
-- OWNER's own grant. Tokens are stored ENCRYPTED (AES-256-GCM, key from
-- KB_CONNECTION_KEY — internal/connections); this table never holds a
-- plaintext secret. One row per (user, provider); reconnecting replaces
-- the row.
--
-- settings is provider-specific JSON the owner edits (e.g. the Drive
-- folder the librarian writes into). Not secret.
--
-- NOTE: shipped migration version numbers are never reusable.
CREATE TABLE IF NOT EXISTS user_connections (
    user_id        TEXT NOT NULL,
    provider       TEXT NOT NULL,
    account        TEXT NOT NULL DEFAULT '',
    scopes         TEXT NOT NULL DEFAULT '',
    refresh_token  BLOB,
    access_token   BLOB,
    expires_at     TIMESTAMP,
    settings       TEXT NOT NULL DEFAULT '{}',
    created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_id, provider)
);
