package connections

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// ProviderGoogle is the provider key in user_connections.
const ProviderGoogle = "google"

// ErrNotConnected means the user has no connection for the provider.
var ErrNotConnected = errors.New("connections: not connected")

// Manager seals/opens tokens and keeps access tokens fresh. It is the
// one place plaintext token material exists in kb-server, and only in
// memory for the duration of a call.
type Manager struct {
	Store  *store.Store
	Sealer *Sealer
	Google *Google

	mu    sync.Mutex
	locks map[string]*sync.Mutex // per (user,provider) refresh serialization
}

func aad(userID, provider, field string) string {
	return userID + "/" + provider + "/" + field
}

// SaveGoogle stores a freshly exchanged grant.
func (m *Manager) SaveGoogle(ctx context.Context, userID string, t *Token) error {
	rt, err := m.Sealer.Seal(t.RefreshToken, aad(userID, ProviderGoogle, "refresh"))
	if err != nil {
		return err
	}
	at, err := m.Sealer.Seal(t.AccessToken, aad(userID, ProviderGoogle, "access"))
	if err != nil {
		return err
	}
	exp := t.ExpiresAt
	return m.Store.PutUserConnection(ctx, &store.UserConnection{
		UserID: userID, Provider: ProviderGoogle, Account: t.Email, Scopes: t.Scope,
		RefreshToken: rt, AccessToken: at, ExpiresAt: &exp,
	})
}

func (m *Manager) lock(key string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.locks == nil {
		m.locks = map[string]*sync.Mutex{}
	}
	l, ok := m.locks[key]
	if !ok {
		l = &sync.Mutex{}
		m.locks[key] = l
	}
	return l
}

// GoogleAccessToken returns a valid access token for userID, refreshing
// it when it expires within a minute.
func (m *Manager) GoogleAccessToken(ctx context.Context, userID string) (string, error) {
	l := m.lock(userID + "/" + ProviderGoogle)
	l.Lock()
	defer l.Unlock()
	c, err := m.Store.GetUserConnection(ctx, userID, ProviderGoogle)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", ErrNotConnected
		}
		return "", err
	}
	if c.ExpiresAt != nil && time.Until(*c.ExpiresAt) > time.Minute {
		if at, err := m.Sealer.Open(c.AccessToken, aad(userID, ProviderGoogle, "access")); err == nil && at != "" {
			return at, nil
		}
	}
	rt, err := m.Sealer.Open(c.RefreshToken, aad(userID, ProviderGoogle, "refresh"))
	if err != nil || rt == "" {
		return "", ErrRevoked
	}
	t, err := m.Google.Refresh(ctx, rt)
	if err != nil {
		return "", err
	}
	sealed, err := m.Sealer.Seal(t.AccessToken, aad(userID, ProviderGoogle, "access"))
	if err != nil {
		return "", err
	}
	if err := m.Store.UpdateUserConnectionAccess(ctx, userID, ProviderGoogle, sealed, t.ExpiresAt); err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

// DisconnectGoogle revokes the grant at Google and deletes the row. The
// row is deleted even when the revoke call fails (the owner asked to
// disconnect; a dangling grant is cleaned up from Google's side by the
// owner's account settings).
func (m *Manager) DisconnectGoogle(ctx context.Context, userID string) error {
	c, err := m.Store.GetUserConnection(ctx, userID, ProviderGoogle)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	var revokeErr error
	if rt, oErr := m.Sealer.Open(c.RefreshToken, aad(userID, ProviderGoogle, "refresh")); oErr == nil {
		revokeErr = m.Google.Revoke(ctx, rt)
	}
	if err := m.Store.DeleteUserConnection(ctx, userID, ProviderGoogle); err != nil {
		return err
	}
	return revokeErr
}

// HasScope reports whether a connection's granted scopes include s.
func HasScope(c *store.UserConnection, s string) bool {
	for _, g := range strings.Fields(c.Scopes) {
		if g == s {
			return true
		}
	}
	return false
}
