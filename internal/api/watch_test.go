package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/config"
	"github.com/zenryokukikai/omoikane/internal/connections"
	"github.com/zenryokukikai/omoikane/internal/enrich"
	"github.com/zenryokukikai/omoikane/internal/store"
)

type fakeWatchSlack struct {
	mu     sync.Mutex
	posts  []string
	failDM bool
	nowTS  string
}

func (f *fakeWatchSlack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	switch r.URL.Path {
	case "/search.messages":
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": map[string]any{"matches": []map[string]any{
			{"channel": map[string]any{"id": "C0123456", "name": "dev"}, "user": "U2", "username": "bob", "ts": f.nowTS, "text": "@alice 至急: 本番の証明書が明日切れます", "permalink": "https://x.slack.com/p1"},
			{"channel": map[string]any{"id": "C0123456", "name": "dev"}, "user": "U1", "ts": f.nowTS, "text": "my own message"},
		}}})
	case "/conversations.replies", "/conversations.history":
		// The owner (U1) already answered in the conversation after the mention.
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": []map[string]any{
			{"user": "U2", "ts": f.nowTS, "text": "@alice 至急"},
			{"user": "U1", "ts": "9999999999.000200", "text": "対応済みです、更新しました"},
		}})
	case "/conversations.open":
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "channel": map[string]any{"id": "D1"}})
	case "/chat.postMessage":
		if f.failDM {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "ratelimited"})
			return
		}
		f.mu.Lock()
		f.posts = append(f.posts, r.Form.Get("text"))
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}
}

func watchServer(t *testing.T) (base, tok string, st *store.Store, fs *fakeWatchSlack) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "kb.db"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.CreateUser(ctx, &store.User{ID: "alice", Name: "alice", Role: "member"})
	tok, _ = st.CreateToken(ctx, "alice", "plib", []string{"read", "write"}, nil)
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	sealer, _ := connections.NewSealer(base64.StdEncoding.EncodeToString(k))
	fs = &fakeWatchSlack{nowTS: "9999999999.000100"}
	ssrv := httptest.NewServer(fs)
	t.Cleanup(ssrv.Close)
	m := &connections.Manager{Store: st, Sealer: sealer, Slack: &connections.Slack{APIBase: ssrv.URL}}
	ut, _ := sealer.Seal("xoxp-user", "alice/slack/refresh")
	bt, _ := sealer.Seal("xoxb-bot", "alice/slack/access")
	_ = st.PutUserConnection(ctx, &store.UserConnection{UserID: "alice", Provider: "slack", Account: "Example",
		RefreshToken: ut, AccessToken: bt, Settings: `{"slack_user_id":"U1","team_id":"T1"}`})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := &Handler{Store: st, Enricher: enrich.New("", "", "", "", logger), SecretsMode: config.SecretsOff, Logger: logger, Connections: m}
	r := chi.NewRouter()
	h.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(func() { srv.Close(); _ = st.Close() })
	return srv.URL, tok, st, fs
}

func TestWatchCollectJudgeCommit(t *testing.T) {
	base, tok, st, fs := watchServer(t)
	ctx := context.Background()

	// First run: cursors initialise to now; nothing old is reported.
	code, m := wsPost(t, base+"/v1/me/workspace/watch/collect", tok, `{}`)
	if code != 200 || len(m["items"].([]any)) != 0 || m["run"] == "" {
		t.Fatalf("first collect: %d %v", code, m)
	}
	code, m = wsPost(t, base+"/v1/me/workspace/watch/commit", tok, `{"run":"`+m["run"].(string)+`","items_seen":0,"notify":false}`)
	if code != 200 || m["sent"] != false {
		t.Fatalf("first commit: %d %v", code, m)
	}
	if c, _ := st.GetWatchCursor(ctx, "alice", "slack"); c == "" {
		t.Fatal("slack cursor not initialised")
	}

	// Second run: the new mention appears (own message filtered out);
	// collect alone sends nothing and moves no cursor.
	before, _ := st.GetWatchCursor(ctx, "alice", "slack")
	time.Sleep(1100 * time.Millisecond)
	code, m = wsPost(t, base+"/v1/me/workspace/watch/collect", tok, `{}`)
	items := m["items"].([]any)
	if code != 200 || len(items) != 1 || !strings.Contains(items[0].(map[string]any)["text"].(string), "証明書") || m["source"] != "external" {
		t.Fatalf("second collect: %d %v", code, m)
	}
	// The owner's own later reply in that conversation rides along as a
	// fact for the judge (it is not filtered out by rule).
	if fu, _ := items[0].(map[string]any)["owner_followup"].(string); !strings.Contains(fu, "対応済みです") || strings.Count(fu, "対応済みです") != 1 {
		t.Fatalf("owner_followup = %q", fu)
	}
	if after, _ := st.GetWatchCursor(ctx, "alice", "slack"); after != before || len(fs.posts) != 0 {
		t.Fatal("collect must not move cursors or send anything")
	}
	run := m["run"].(string)

	// A failed DM leaves the cursors where they were (next run retries).
	fs.failDM = true
	code, _ = wsPost(t, base+"/v1/me/workspace/watch/commit", tok, `{"run":"`+run+`","items_seen":1,"notify":true,"message":"証明書が明日切れます"}`)
	if code == 200 {
		t.Fatal("commit succeeded although the DM failed")
	}
	if after, _ := st.GetWatchCursor(ctx, "alice", "slack"); after != before {
		t.Fatal("cursor advanced although the DM failed")
	}
	fs.failDM = false

	// Tampered run token: refused.
	if code, _ := wsPost(t, base+"/v1/me/workspace/watch/commit", tok, `{"run":"AAAA","notify":false}`); code != http.StatusBadRequest {
		t.Fatalf("tampered run: %d", code)
	}
	// notify without a message: refused.
	if code, _ := wsPost(t, base+"/v1/me/workspace/watch/commit", tok, `{"run":"`+run+`","notify":true}`); code != http.StatusBadRequest {
		t.Fatalf("empty message: %d", code)
	}

	// Real commit: exactly one DM, cursors advanced, decision recorded.
	code, m = wsPost(t, base+"/v1/me/workspace/watch/commit", tok,
		`{"run":"`+run+`","items_seen":1,"notify":true,"message":"証明書が明日切れます(#dev bob)","decisions":[{"ref":"C0123456/9999999999.000100","notify":true,"reason":"期限が迫る"}]}`)
	if code != 200 || m["sent"] != true || len(fs.posts) != 1 {
		t.Fatalf("commit: %d %v posts=%v", code, m, fs.posts)
	}
	if after, _ := st.GetWatchCursor(ctx, "alice", "slack"); after == before {
		t.Fatal("cursor not advanced after a successful commit")
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/v1/me/workspace/watch/history", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := http.DefaultClient.Do(req)
	var hist struct {
		Notifications []store.WatchNotification `json:"notifications"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&hist)
	resp.Body.Close()
	if len(hist.Notifications) != 1 || !strings.Contains(hist.Notifications[0].Decisions, "期限が迫る") {
		t.Fatalf("history = %+v", hist.Notifications)
	}
}
