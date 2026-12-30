package store

import (
	"context"
	"database/sql"
	"time"
)

// GetWatchCursor returns the cursor for (user, source), "" when unset.
func (s *Store) GetWatchCursor(ctx context.Context, userID, source string) (string, error) {
	var c string
	err := s.db.QueryRowContext(ctx, `SELECT cursor FROM watch_cursors WHERE user_id = ? AND source = ?`, userID, source).Scan(&c)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return c, translateErr(err)
}

// SetWatchCursor stores the cursor for (user, source).
func (s *Store) SetWatchCursor(ctx context.Context, userID, source, cursor string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_cursors(user_id, source, cursor) VALUES (?, ?, ?)
		ON CONFLICT(user_id, source) DO UPDATE SET cursor = excluded.cursor, updated_at = CURRENT_TIMESTAMP`,
		userID, source, cursor)
	return translateErr(err)
}

// WatchNotification is one watch run's recorded decision.
type WatchNotification struct {
	ID        int64     `json:"id"`
	UserID    string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	ItemsSeen int       `json:"items_seen"`
	Notified  bool      `json:"notified"`
	Message   string    `json:"message"`
	Decisions string    `json:"decisions"`
	Feedback  string    `json:"feedback"`
}

// AddWatchNotification records a run and returns its id.
func (s *Store) AddWatchNotification(ctx context.Context, n *WatchNotification) (int64, error) {
	if n.Decisions == "" {
		n.Decisions = "[]"
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO watch_notifications(user_id, items_seen, notified, message, decisions)
		VALUES (?, ?, ?, ?, ?)`, n.UserID, n.ItemsSeen, n.Notified, n.Message, n.Decisions)
	if err != nil {
		return 0, translateErr(err)
	}
	return res.LastInsertId()
}

// SetWatchFeedback stores the owner's reaction to a notification.
func (s *Store) SetWatchFeedback(ctx context.Context, userID string, id int64, feedback string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE watch_notifications SET feedback = ? WHERE id = ? AND user_id = ?`, feedback, id, userID)
	if err != nil {
		return translateErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListWatchNotifications returns the user's most recent runs that sent
// a message (the context the judge reads: what was told, and how the
// owner reacted), newest first.
func (s *Store) ListWatchNotifications(ctx context.Context, userID string, limit int) ([]*WatchNotification, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return s.watchRuns(ctx, userID, `notified = 1 ORDER BY id DESC LIMIT ?`, limit)
}

func (s *Store) watchRuns(ctx context.Context, userID, cond string, arg any) ([]*WatchNotification, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, created_at, items_seen, notified, message, decisions, feedback
		  FROM watch_notifications WHERE user_id = ? AND `+cond, userID, arg)
	if err != nil {
		return nil, translateErr(err)
	}
	defer rows.Close()
	var out []*WatchNotification
	for rows.Next() {
		n := &WatchNotification{UserID: userID}
		if err := rows.Scan(&n.ID, &n.CreatedAt, &n.ItemsSeen, &n.Notified, &n.Message, &n.Decisions, &n.Feedback); err != nil {
			return nil, translateErr(err)
		}
		out = append(out, n)
	}
	return out, translateErr(rows.Err())
}

// WatchRunsSince returns every recorded run of the user after since, the
// ones that told nothing included, newest first.
func (s *Store) WatchRunsSince(ctx context.Context, userID string, since time.Time) ([]*WatchNotification, error) {
	return s.watchRuns(ctx, userID, `created_at > ? ORDER BY id DESC`, since.UTC().Format("2006-01-02 15:04:05"))
}

// DeleteWatchNotification removes a run record (used when its DM could
// not be delivered).
func (s *Store) DeleteWatchNotification(ctx context.Context, userID string, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM watch_notifications WHERE id = ? AND user_id = ?`, id, userID)
	return translateErr(err)
}
