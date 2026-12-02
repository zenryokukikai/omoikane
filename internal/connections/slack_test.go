package connections

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func fakeSlack(t *testing.T, revoked *string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/oauth.v2.access":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "access_token": "xoxb-bot",
				"team":        map[string]any{"id": "T123", "name": "Example Co"},
				"authed_user": map[string]any{"id": "U999", "scope": "search:read,channels:history", "access_token": "xoxp-user"}})
		case "/search.messages":
			if auth != "Bearer xoxp-user" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": map[string]any{"matches": []map[string]any{
				{"channel": map[string]any{"id": "C0123456", "name": "dev"}, "username": "alice", "ts": "1700000000.000100", "text": "deploy done", "permalink": "https://x.slack.com/p1"}}}})
		case "/conversations.replies":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": []map[string]any{
				{"user": "U1", "ts": "1700000000.000100", "text": "parent"}, {"user": "U1", "ts": "1700000001.000100", "thread_ts": "1700000000.000100", "text": "reply"}}})
		case "/users.info":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{"name": "bob", "profile": map[string]any{"display_name": "Bob"}}})
		case "/auth.revoke":
			*revoked = strings.TrimPrefix(auth, "Bearer ")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSlackConnectSearchThreadDisconnect(t *testing.T) {
	fg := newFakeGoogle(t)
	m, st := newTestManager(t, fg)
	var revoked string
	srv := fakeSlack(t, &revoked)
	m.Slack = &Slack{ClientID: "cid", ClientSecret: "cs", RedirectURI: "https://kb.example.com/my/connections/slack/callback", APIBase: srv.URL}
	ctx := context.Background()

	u, _ := url.Parse(m.Slack.AuthorizeURL("st"))
	if q := u.Query(); q.Get("state") != "st" || !strings.Contains(q.Get("user_scope"), "search:read") ||
		strings.Contains(q.Get("user_scope"), "chat:write") || q.Get("scope") != "chat:write,im:write" {
		t.Fatalf("authorize = %v", q)
	}
	g, err := m.Slack.Exchange(ctx, "code")
	if err != nil || g.UserToken != "xoxp-user" || g.TeamName != "Example Co" {
		t.Fatalf("exchange = %+v %v", g, err)
	}
	if err := m.SaveSlack(ctx, "alice", g); err != nil {
		t.Fatal(err)
	}
	row, _ := st.GetUserConnection(ctx, "alice", ProviderSlack)
	if strings.Contains(string(row.RefreshToken), "xoxp") || strings.Contains(string(row.AccessToken), "xoxb") {
		t.Fatal("slack tokens stored in plaintext")
	}
	w := &Workspace{M: m, UserID: "alice"}
	msgs, err := w.SlackSearch(ctx, "deploy", 5)
	if err != nil || len(msgs) != 1 || msgs[0].Channel != "dev" || msgs[0].Permalink == "" {
		t.Fatalf("search = %+v %v", msgs, err)
	}
	th, err := w.SlackThread(ctx, "C0123456", "1700000000.000100", 10)
	if err != nil || len(th) != 2 || th[0].User != "Bob" {
		t.Fatalf("thread = %+v %v", th, err)
	}
	if _, err := w.SlackThread(ctx, "not-a-channel", "1", 10); err == nil {
		t.Fatal("bad channel id accepted")
	}
	if _, err := (&Workspace{M: m, UserID: "bob"}).SlackSearch(ctx, "x", 1); err != ErrNotConnected {
		t.Fatalf("unconnected: %v", err)
	}
	if err := m.DisconnectSlack(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if revoked != "xoxp-user" {
		t.Fatalf("revoked %q, want the user token", revoked)
	}
	if _, err := st.GetUserConnection(ctx, "alice", ProviderSlack); err != store.ErrNotFound {
		t.Fatal("row survived disconnect")
	}
}
