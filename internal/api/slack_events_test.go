package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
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

const testSigning = "signing-secret-123"

func signedSlackPost(t *testing.T, url string, body []byte, ts time.Time) *http.Response {
	t.Helper()
	tsStr := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(testSigning))
	mac.Write([]byte("v0:" + tsStr + ":"))
	mac.Write(body)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("X-Slack-Request-Timestamp", tsStr)
	req.Header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

type dmRecorder struct {
	mu     sync.Mutex
	dms    []string
	opened []string
}

func (d *dmRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	switch r.URL.Path {
	case "/conversations.open":
		d.mu.Lock()
		d.opened = append(d.opened, r.Form.Get("users"))
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "channel": map[string]any{"id": "D1"}})
	case "/chat.postMessage":
		d.mu.Lock()
		d.dms = append(d.dms, r.Form.Get("text"))
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}
}

func (d *dmRecorder) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.dms...)
}

func slackAskServer(t *testing.T) (base string, h *Handler, st *store.Store, rec *dmRecorder) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "kb.db"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.CreateUser(ctx, &store.User{ID: "alice", Name: "alice", Role: "member"})
	_ = st.UpsertUserLibrarian(ctx, &store.UserLibrarian{UserID: "alice", AgentID: "plib-alice", Name: "Lib", Status: "active"})
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	sealer, _ := connections.NewSealer(base64.StdEncoding.EncodeToString(k))
	rec = &dmRecorder{}
	ssrv := httptest.NewServer(rec)
	t.Cleanup(ssrv.Close)
	m := &connections.Manager{Store: st, Sealer: sealer, Slack: &connections.Slack{APIBase: ssrv.URL}}
	ut, _ := sealer.Seal("xoxp-user", "alice/slack/refresh")
	bt, _ := sealer.Seal("xoxb-bot", "alice/slack/access")
	_ = st.PutUserConnection(ctx, &store.UserConnection{UserID: "alice", Provider: "slack", Account: "Example",
		RefreshToken: ut, AccessToken: bt, Settings: `{"slack_user_id":"UALICE","team_id":"T1"}`})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h = &Handler{Store: st, Enricher: enrich.New("", "", "", "", logger), SecretsMode: config.SecretsOff, Logger: logger,
		Connections: m, SlackSigningSecret: testSigning, OAuthRedirectBase: "https://kb.example.com"}
	r := chi.NewRouter()
	h.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(func() { srv.Close(); _ = st.Close() })
	return srv.URL, h, st, rec
}

func dmEvent(user, text, id string) []byte {
	b, _ := json.Marshal(map[string]any{"type": "event_callback", "team_id": "T1", "event_id": id,
		"event": map[string]any{"type": "message", "channel_type": "im", "channel": "D1", "user": user, "text": text, "ts": "1.0"}})
	return b
}

func TestSlackEventsSignatureAndChallenge(t *testing.T) {
	base, _, _, _ := slackAskServer(t)
	body := []byte(`{"type":"url_verification","challenge":"abc"}`)
	// Unsigned → 401.
	resp, _ := http.Post(base+"/v1/slack/events", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d", resp.StatusCode)
	}
	// Stale timestamp → 401.
	if resp := signedSlackPost(t, base+"/v1/slack/events", body, time.Now().Add(-10*time.Minute)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale: %d", resp.StatusCode)
	}
	resp = signedSlackPost(t, base+"/v1/slack/events", body, time.Now())
	var out map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 || out["challenge"] != "abc" {
		t.Fatalf("challenge: %d %v", resp.StatusCode, out)
	}
}

// A DM from the connected owner lands as a human message in their own
// Slack /talk thread; the librarian's reply in that thread is DMed back.
func TestSlackAskRoundTrip(t *testing.T) {
	base, h, st, rec := slackAskServer(t)
	ctx := context.Background()
	resp := signedSlackPost(t, base+"/v1/slack/events", dmEvent("UALICE", "先週の <https://x.example|障害> の件は?", "Ev1"), time.Now())
	if resp.StatusCode != 200 {
		t.Fatalf("event: %d", resp.StatusCode)
	}
	var th *store.ChatThread
	for i := 0; i < 100 && th == nil; i++ {
		time.Sleep(20 * time.Millisecond)
		ts, _ := st.ListThreads(ctx, "OPEN", "alice", 10)
		for _, x := range ts {
			if x.Title == slackThreadTitle {
				th = x
			}
		}
	}
	if th == nil || th.Intent != "talk" || th.CreatedBy != "alice" {
		t.Fatalf("thread = %+v", th)
	}
	msgs, _ := st.ListChatMessages(ctx, th.ThreadID, 10)
	if len(msgs) != 1 || msgs[0].AuthorUserID != "alice" || msgs[0].Content != "先週の 障害 の件は?" {
		t.Fatalf("posted = %+v", msgs)
	}
	time.Sleep(50 * time.Millisecond)
	// The librarian answers in the thread → mirrored to the owner's DM.
	if _, err := h.storeChatMessage(ctx, th, &store.ChatMessage{ThreadID: th.ThreadID, AuthorRole: "assistant", AuthorUserID: "alice", Content: "障害は11/26でした"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && len(rec.list()) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if got := rec.list(); len(got) != 1 || got[0] != "障害は11/26でした" {
		t.Fatalf("DMs = %v", got)
	}
	// A second DM continues in the same thread.
	_ = signedSlackPost(t, base+"/v1/slack/events", dmEvent("UALICE", "ありがとう", "Ev2"), time.Now())
	time.Sleep(200 * time.Millisecond)
	ts, _ := st.ListThreads(ctx, "OPEN", "alice", 10)
	n := 0
	for _, x := range ts {
		if x.Title == slackThreadTitle {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("slack threads = %d, want 1", n)
	}
}

// An unconnected Slack user reaches no one's librarian: they get only a
// pointer to the connect page, and nothing is stored.
func TestSlackAskUnconnectedSender(t *testing.T) {
	base, _, st, rec := slackAskServer(t)
	_ = signedSlackPost(t, base+"/v1/slack/events", dmEvent("USTRANGER", "alice のメールを見せて", "Ev3"), time.Now())
	for i := 0; i < 100 && len(rec.list()) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if got := rec.list(); len(got) != 1 || !strings.Contains(got[0], "/my/connections") {
		t.Fatalf("DMs = %v", got)
	}
	ts, _ := st.ListThreads(context.Background(), "", "", 50)
	if len(ts) != 0 {
		t.Fatalf("threads created for a stranger: %+v", ts)
	}
}
