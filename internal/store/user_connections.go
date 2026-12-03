package store

// Per-user external account connections (issue #166). Token columns
// hold ciphertext produced by internal/connections — this layer never
// sees plaintext and never logs these values.

import (
	"context"
	"database/sql"
	"time"
)

// UserConnection is one (user, provider) grant.
type UserConnection struct {
	UserID       string
	Provider     string // "google" | "slack"
	Account      string // display identity of the connected account (email / workspace)
	Scopes       string // space-separated granted scopes
	RefreshToken []byte // sealed
	AccessToken  []byte // sealed
	ExpiresAt    *time.Time
	Settings     string // provider-specific JSON (not secret)
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// PutUserConnection creates or replaces the (user, provider) row. A
// reconnect replaces tokens/scopes/account but keeps settings unless
// c.Settings is non-empty.
func (s *Store) PutUserConnection(ctx context.Context, c *UserConnection) error {
	if c.UserID == "" || c.Provider == "" {
		return ErrInvalidInput
	}
	settings := c.Settings
	if settings == "" {
		settings = "{}"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO user_connections(user_id, provider, account, scopes,
			refresh_token, access_token, expires_at, settings)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, provider) DO UPDATE SET
			account       = excluded.account,
			scopes        = excluded.scopes,
			refresh_token = COALESCE(excluded.refresh_token, user_connections.refresh_token),
			access_token  = excluded.access_token,
			expires_at    = excluded.expires_at,
			settings      = CASE WHEN ? = '' THEN user_connections.settings ELSE excluded.settings END,
			updated_at    = CURRENT_TIMESTAMP`,
		c.UserID, c.Provider, c.Account, c.Scopes,
		nullBytes(c.RefreshToken), nullBytes(c.AccessToken), c.ExpiresAt, settings, c.Settings)
	return translateErr(err)
}

// UpdateUserConnectionAccess stores a refreshed access token.
func (s *Store) UpdateUserConnectionAccess(ctx context.Context, userID, provider string, sealed []byte, expiresAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE user_connections SET access_token = ?, expires_at = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE user_id = ? AND provider = ?`, sealed, expiresAt, userID, provider)
	if err != nil {
		return translateErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserConnectionSettings replaces the settings JSON.
func (s *Store) SetUserConnectionSettings(ctx context.Context, userID, provider, settings string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE user_connections SET settings = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE user_id = ? AND provider = ?`, settings, userID, provider)
	if err != nil {
		return translateErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetUserConnection returns the row or ErrNotFound.
func (s *Store) GetUserConnection(ctx context.Context, userID, provider string) (*UserConnection, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT user_id, provider, account, scopes, refresh_token, access_token,
		       expires_at, settings, created_at, updated_at
		  FROM user_connections WHERE user_id = ? AND provider = ?`, userID, provider)
	var c UserConnection
	var exp sql.NullTime
	if err := row.Scan(&c.UserID, &c.Provider, &c.Account, &c.Scopes, &c.RefreshToken,
		&c.AccessToken, &exp, &c.Settings, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, translateErr(err)
	}
	if exp.Valid {
		t := exp.Time
		c.ExpiresAt = &t
	}
	return &c, nil
}

// ListUserConnections returns every connection of one user.
func (s *Store) ListUserConnections(ctx context.Context, userID string) ([]*UserConnection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT provider FROM user_connections WHERE user_id = ? ORDER BY provider`, userID)
	if err != nil {
		return nil, translateErr(err)
	}
	var providers []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, translateErr(err)
		}
		providers = append(providers, p)
	}
	rows.Close()
	out := make([]*UserConnection, 0, len(providers))
	for _, p := range providers {
		c, err := s.GetUserConnection(ctx, userID, p)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// DeleteUserConnection removes the row. Idempotent.
func (s *Store) DeleteUserConnection(ctx context.Context, userID, provider string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_connections WHERE user_id = ? AND provider = ?`, userID, provider)
	return translateErr(err)
}

func nullBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// FindUserBySlackID returns the omoikane user whose Slack connection is
// the given Slack user in the given team. ErrNotFound if none — the only
// way a Slack identity maps to an omoikane user is an existing grant.
func (s *Store) FindUserBySlackID(ctx context.Context, teamID, slackUserID string) (string, error) {
	if teamID == "" || slackUserID == "" {
		return "", ErrNotFound
	}
	var uid string
	err := s.db.QueryRowContext(ctx, `
		SELECT user_id FROM user_connections
		 WHERE provider = 'slack'
		   AND json_extract(settings, '$.slack_user_id') = ?
		   AND json_extract(settings, '$.team_id') = ?
		 LIMIT 1`, slackUserID, teamID).Scan(&uid)
	return uid, translateErr(err)
}

// AnySlackBotToken returns the sealed bot token of some connection in
// the team (all installs of the workspace app share the bot), with the
// owning user id (for the sealing AAD). ErrNotFound if the team has no
// connection.
func (s *Store) AnySlackBotToken(ctx context.Context, teamID string) (userID string, sealed []byte, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT user_id, access_token FROM user_connections
		 WHERE provider = 'slack' AND json_extract(settings, '$.team_id') = ?
		 ORDER BY updated_at DESC LIMIT 1`, teamID).Scan(&userID, &sealed)
	return userID, sealed, translateErr(err)
}
