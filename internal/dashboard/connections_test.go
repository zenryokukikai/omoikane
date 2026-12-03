package dashboard

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/connections"
	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestParseDriveFolder(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "",
		"1AbCdEfGhIjKlMnOp": "1AbCdEfGhIjKlMnOp",
		"https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOp?usp=sharing": "1AbCdEfGhIjKlMnOp",
		"https://drive.google.com/drive/u/0/folders/1AbC-dEf_GhIjKl":           "1AbC-dEf_GhIjKl",
	} {
		got, ok := parseDriveFolder(in)
		if !ok || got != want {
			t.Errorf("parseDriveFolder(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"short", "has space in it here", "javascript:alert(1)"} {
		if _, ok := parseDriveFolder(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

// connectionsServer is mountAuthed with the connections feature on and
// the Google endpoints pointed at a fake.
func connectionsServer(t *testing.T) (*httptest.Server, string, *Handler) {
	t.Helper()
	st := newDashStore(t)
	ctx := context.Background()
	if err := st.CreateUser(ctx, &store.User{ID: "alice", Name: "Alice", Role: "member", Email: "alice@x.com"}); err != nil {
		t.Fatal(err)
	}
	tok, err := st.CreateToken(ctx, "alice", "test", []string{"read", "write"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(st, false)
	if err != nil {
		t.Fatal(err)
	}
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	sealer, _ := connections.NewSealer(base64.StdEncoding.EncodeToString(k))
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "AT", "refresh_token": "RT", "expires_in": 3600, "scope": "s"})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"email": "alice@x.com", "email_verified": true})
		}
	}))
	t.Cleanup(fake.Close)
	r := chi.NewRouter()
	h.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	h.Connections = &connections.Manager{Store: st, Sealer: sealer, Google: &connections.Google{
		ClientID: "cid", ClientSecret: "cs", RedirectURI: srv.URL + "/my/connections/google/callback",
		AuthURL: fake.URL + "/auth", TokenURL: fake.URL + "/token", UserInfoURL: fake.URL + "/userinfo"}}
	return srv, tok, h
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func TestConnectGoogleFlow(t *testing.T) {
	srv, tok, h := connectionsServer(t)
	c := noRedirect()

	// Cross-site POST (no Origin) is refused.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/my/connections/google/connect?token="+tok, nil)
	if resp, _ := c.Do(req); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without Origin: %d, want 403", resp.StatusCode)
	}
	// Same-origin POST → redirect to Google with offline + state; the
	// state cookie is bound to the user.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/my/connections/google/connect?token="+tok, nil)
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("connect: %v %v", resp.StatusCode, err)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	if loc.Query().Get("access_type") != "offline" || state == "" {
		t.Fatalf("authorize url = %s", loc)
	}
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == connStateCookie {
			cookie = ck
		}
	}
	if cookie == nil || !strings.HasPrefix(cookie.Value, state+":") {
		t.Fatalf("state cookie = %+v", cookie)
	}

	// Callback with a forged state → refused, nothing stored.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/my/connections/google/callback?code=c&state=forged&token="+tok, nil)
	req.AddCookie(cookie)
	resp, _ = c.Do(req)
	if !strings.Contains(resp.Header.Get("Location"), "msg=state") {
		t.Fatalf("forged state: %s", resp.Header.Get("Location"))
	}
	if _, err := h.Store.GetUserConnection(req.Context(), "alice", "google"); err == nil {
		t.Fatal("stored a connection on a forged state")
	}

	// Real callback → connected, tokens sealed.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/my/connections/google/callback?code=c&state="+state+"&token="+tok, nil)
	req.AddCookie(cookie)
	resp, _ = c.Do(req)
	if !strings.Contains(resp.Header.Get("Location"), "msg=connected") {
		t.Fatalf("callback: %s", resp.Header.Get("Location"))
	}
	row, err := h.Store.GetUserConnection(req.Context(), "alice", "google")
	if err != nil || row.Account != "alice@x.com" || strings.Contains(string(row.RefreshToken), "RT") {
		t.Fatalf("row = %+v err=%v", row, err)
	}

	// The page shows the account, never a token.
	_, body := get(t, srv, "/my/connections", tok)
	if !strings.Contains(string(body), "alice@x.com") || strings.Contains(string(body), "refresh_token") {
		t.Fatalf("page:\n%s", body)
	}
}

func TestConnectionsOffWithoutConfig(t *testing.T) {
	srv, _, tok := mountAuthed(t)
	if code, _ := get(t, srv, "/my/connections", tok); code != http.StatusNotFound {
		t.Fatalf("/my/connections with the feature off: %d, want 404", code)
	}
}

// The browser returns from Google without ?token= (token-only sign-in
// has no session cookie): the callback must still complete for the
// user bound in the state cookie, and refuse a different signed-in user.
func TestGoogleCallbackWithoutToken(t *testing.T) {
	srv, tok, h := connectionsServer(t)
	c := noRedirect()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/my/connections/google/connect?token="+tok, nil)
	req.Header.Set("Origin", srv.URL)
	resp, _ := c.Do(req)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == connStateCookie {
			cookie = ck
		}
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/my/connections/google/callback?code=c&state="+state, nil)
	req.AddCookie(cookie)
	resp, _ = c.Do(req)
	if !strings.Contains(resp.Header.Get("Location"), "msg=connected") {
		t.Fatalf("token-less callback: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// …and lands signed in: the ?token= the page was opened with is
	// carried back (token-only sign-in has no session cookie).
	if !strings.Contains(resp.Header.Get("Location"), "token="+tok) {
		t.Fatalf("callback redirect dropped the sign-in token: %s", resp.Header.Get("Location"))
	}
	if _, err := h.Store.GetUserConnection(req.Context(), "alice", "google"); err != nil {
		t.Fatalf("connection not stored: %v", err)
	}
	// No state cookie at all → refused.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/my/connections/google/callback?code=c&state="+state, nil)
	resp, _ = c.Do(req)
	if !strings.Contains(resp.Header.Get("Location"), "msg=state") {
		t.Fatalf("no cookie: %s", resp.Header.Get("Location"))
	}
	// A different signed-in user returning with alice's state → refused.
	bobTok, _ := h.Store.CreateToken(req.Context(), "", "bob", []string{"read"}, nil)
	_ = h.Store.CreateUser(req.Context(), &store.User{ID: "bob", Name: "Bob", Role: "member"})
	bobTok, _ = h.Store.CreateToken(req.Context(), "bob", "bob", []string{"read"}, nil)
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/my/connections/google/callback?code=c&state="+state+"&token="+bobTok, nil)
	req.AddCookie(cookie)
	resp, _ = c.Do(req)
	if !strings.Contains(resp.Header.Get("Location"), "msg=state") {
		t.Fatalf("mismatched user: %s", resp.Header.Get("Location"))
	}
}

// Slack connect: same state/user binding as Google; the callback stores
// the owner's grant.
func TestSlackConnectFlow(t *testing.T) {
	srv, tok, h := connectionsServer(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "access_token": "xoxb-bot",
			"team":        map[string]any{"id": "T1", "name": "Example Co"},
			"authed_user": map[string]any{"id": "U1", "scope": "search:read", "access_token": "xoxp-user"}})
	}))
	t.Cleanup(fake.Close)
	h.Connections.Slack = &connections.Slack{ClientID: "cid", ClientSecret: "cs",
		RedirectURI: srv.URL + "/my/connections/slack/callback", AuthURL: fake.URL + "/authorize", APIBase: fake.URL}
	c := noRedirect()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/my/connections/slack/connect?token="+tok, nil)
	if resp, _ := c.Do(req); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site connect: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/my/connections/slack/connect?token="+tok, nil)
	req.Header.Set("Origin", srv.URL)
	resp, _ := c.Do(req)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == connStateCookie {
			cookie = ck
		}
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/my/connections/slack/callback?code=c&state="+state, nil)
	req.AddCookie(cookie)
	resp, _ = c.Do(req)
	if !strings.Contains(resp.Header.Get("Location"), "msg=slack_connected") || !strings.Contains(resp.Header.Get("Location"), "token="+tok) {
		t.Fatalf("callback: %s", resp.Header.Get("Location"))
	}
	if row, err := h.Store.GetUserConnection(req.Context(), "alice", "slack"); err != nil || row.Account != "Example Co" {
		t.Fatalf("slack row: %+v %v", row, err)
	}
	_, body := get(t, srv, "/my/connections", tok)
	if !strings.Contains(string(body), "Example Co") || strings.Contains(string(body), "xoxp") {
		t.Fatalf("page:\n%s", body)
	}
}

func TestWatchFeedback(t *testing.T) {
	srv, tok, h := connectionsServer(t)
	ctx := context.Background()
	id, _ := h.Store.AddWatchNotification(ctx, &store.WatchNotification{UserID: "alice", ItemsSeen: 1, Notified: true, Message: "m"})
	_ = h.Store.CreateUser(ctx, &store.User{ID: "bob", Name: "Bob", Role: "member"})
	bobID, _ := h.Store.AddWatchNotification(ctx, &store.WatchNotification{UserID: "bob", ItemsSeen: 1, Notified: true, Message: "m"})
	if code, _ := get(t, srv, fmt.Sprintf("/my/watch/%d/feedback?v=useful", id), tok); code != 200 {
		t.Fatalf("own feedback: %d", code)
	}
	list, _ := h.Store.ListWatchNotifications(ctx, "alice", 5)
	if len(list) != 1 || list[0].Feedback != "useful" {
		t.Fatalf("feedback not stored: %+v", list)
	}
	if code, _ := get(t, srv, fmt.Sprintf("/my/watch/%d/feedback?v=useful", bobID), tok); code != 404 {
		t.Fatalf("another user's row: %d, want 404", code)
	}
	if code, _ := get(t, srv, fmt.Sprintf("/my/watch/%d/feedback?v=hack", id), tok); code != 400 {
		t.Fatalf("bad value: %d", code)
	}
}
