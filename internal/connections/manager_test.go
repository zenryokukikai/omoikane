package connections

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zenryokukikai/omoikane/internal/store"
)

type fakeGoogle struct {
	srv       *httptest.Server
	refreshes atomic.Int32
	revoked   atomic.Value
	failGrant bool
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	f := &fakeGoogle{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT-1", "refresh_token": "RT-1",
				"expires_in": 3600, "scope": strings.Join(GoogleScopes, " ")})
		case "refresh_token":
			if f.failGrant {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				return
			}
			n := f.refreshes.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT-R" + string(rune('0'+n)), "expires_in": 3600})
		}
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer AT-1" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"email": "owner@example.com", "email_verified": true})
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.revoked.Store(r.Form.Get("token"))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func newTestManager(t *testing.T, fg *fakeGoogle) (*Manager, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "kb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_ = st.CreateUser(context.Background(), &store.User{ID: "alice", Name: "alice", Role: "member"})
	s, _ := NewSealer(testKey(t))
	return &Manager{Store: st, Sealer: s, Google: &Google{ClientID: "cid", ClientSecret: "cs",
		RedirectURI: "https://kb.example.com/my/connections/google/callback",
		TokenURL:    fg.srv.URL + "/token", UserInfoURL: fg.srv.URL + "/userinfo", RevokeURL: fg.srv.URL + "/revoke"}}, st
}

func TestAuthorizeURLAsksOfflineNarrowScopes(t *testing.T) {
	g := &Google{ClientID: "cid", RedirectURI: "https://kb.example.com/cb"}
	u, _ := url.Parse(g.AuthorizeURL("st", "a@example.com"))
	q := u.Query()
	if q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("state") != "st" || q.Get("login_hint") != "a@example.com" {
		t.Fatalf("authorize query = %v", q)
	}
	scope := q.Get("scope")
	for _, bad := range []string{"gmail.send", "gmail.modify", "auth/drive ", "gmail.compose"} {
		if strings.Contains(scope+" ", bad) {
			t.Fatalf("scope requests %q: %s", bad, scope)
		}
	}
}

func TestExchangeSaveRefreshDisconnect(t *testing.T) {
	fg := newFakeGoogle(t)
	m, st := newTestManager(t, fg)
	ctx := context.Background()
	tok, err := m.Google.Exchange(ctx, "code-1")
	if err != nil || tok.Email != "owner@example.com" {
		t.Fatalf("exchange = %+v err=%v", tok, err)
	}
	if err := m.SaveGoogle(ctx, "alice", tok); err != nil {
		t.Fatal(err)
	}
	row, _ := st.GetUserConnection(ctx, "alice", ProviderGoogle)
	if strings.Contains(string(row.RefreshToken), "RT-1") || strings.Contains(string(row.AccessToken), "AT-1") {
		t.Fatal("tokens stored in plaintext")
	}
	// Fresh token: no refresh call.
	if at, err := m.GoogleAccessToken(ctx, "alice"); err != nil || at != "AT-1" || fg.refreshes.Load() != 0 {
		t.Fatalf("access = %q err=%v refreshes=%d", at, err, fg.refreshes.Load())
	}
	// Expired: refresh once, persist.
	_ = st.UpdateUserConnectionAccess(ctx, "alice", ProviderGoogle, row.AccessToken, row.CreatedAt.Add(-1))
	if at, err := m.GoogleAccessToken(ctx, "alice"); err != nil || at != "AT-R1" {
		t.Fatalf("refreshed = %q err=%v", at, err)
	}
	if at, _ := m.GoogleAccessToken(ctx, "alice"); at != "AT-R1" || fg.refreshes.Load() != 1 {
		t.Fatalf("second call should reuse the refreshed token: %q refreshes=%d", at, fg.refreshes.Load())
	}
	if _, err := m.GoogleAccessToken(ctx, "bob"); err != ErrNotConnected {
		t.Fatalf("unconnected user: %v", err)
	}
	if err := m.DisconnectGoogle(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if fg.revoked.Load() != "RT-1" {
		t.Fatalf("revoke sent %v, want the refresh token", fg.revoked.Load())
	}
	if _, err := st.GetUserConnection(ctx, "alice", ProviderGoogle); err != store.ErrNotFound {
		t.Fatal("row survived disconnect")
	}
}

func TestRevokedGrantSurfaces(t *testing.T) {
	fg := newFakeGoogle(t)
	m, st := newTestManager(t, fg)
	ctx := context.Background()
	tok, _ := m.Google.Exchange(ctx, "code-1")
	_ = m.SaveGoogle(ctx, "alice", tok)
	row, _ := st.GetUserConnection(ctx, "alice", ProviderGoogle)
	_ = st.UpdateUserConnectionAccess(ctx, "alice", ProviderGoogle, row.AccessToken, row.CreatedAt.Add(-1))
	fg.failGrant = true
	if _, err := m.GoogleAccessToken(ctx, "alice"); err != ErrRevoked {
		t.Fatalf("revoked grant: %v", err)
	}
}
