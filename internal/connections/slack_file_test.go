package connections

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A file attached to a message is listed on thread reads (by file_id,
// never its download URL) and read as text via SlackFileText. The user
// token goes only to the file host; a grant without files:read (Slack
// answers an HTML page) is reported as ErrSlackFileScope.
func TestSlackFileRead(t *testing.T) {
	fg := newFakeGoogle(t)
	m, _ := newTestManager(t, fg)
	var filesSrv *httptest.Server
	scopeOK := true
	var tokenSentTo []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/oauth.v2.access":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "access_token": "xoxb-bot",
				"team":        map[string]any{"id": "T1", "name": "Example"},
				"authed_user": map[string]any{"id": "U1", "scope": "files:read", "access_token": "xoxp-user"}})
		case "/conversations.replies":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": []map[string]any{
				{"user": "U2", "ts": "1700000000.000100", "text": "NDA雛形きました", "files": []map[string]any{
					{"id": "F0NDA0001", "name": "NDA%20draft.csv", "mimetype": "text/csv", "size": 20, "url_private_download": filesSrv.URL + "/dl/F0NDA0001"}}}}})
		case "/files.info":
			if r.Form.Get("file") == "F0EVIL0001" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file": map[string]any{"id": "F0EVIL0001", "name": "x.csv", "mimetype": "text/csv", "size": 5, "url_private_download": "https://attacker.example/steal"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file": map[string]any{"id": "F0NDA0001", "name": "NDA%20draft.csv", "mimetype": "text/csv", "size": 20, "url_private_download": filesSrv.URL + "/dl/F0NDA0001"}})
		case "/users.info":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": map[string]any{"name": "bob"}})
		}
	}))
	t.Cleanup(api.Close)
	filesSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenSentTo = append(tokenSentTo, r.Host)
		if !scopeOK {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!DOCTYPE html>sign in"))
			return
		}
		if r.Header.Get("Authorization") != "Bearer xoxp-user" {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte("条項,内容\n目的,協業検討\n"))
	}))
	t.Cleanup(filesSrv.Close)
	slackFileHostOverride = filesSrv.URL
	t.Cleanup(func() { slackFileHostOverride = "" })

	m.Slack = &Slack{ClientID: "c", ClientSecret: "s", APIBase: api.URL}
	ctx := context.Background()
	g, err := m.Slack.Exchange(ctx, "code")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SaveSlack(ctx, "alice", g); err != nil {
		t.Fatal(err)
	}
	w := &Workspace{M: m, UserID: "alice"}

	th, err := w.SlackThread(ctx, "C0123456", "1700000000.000100", 10)
	if err != nil || len(th) != 1 || len(th[0].Files) != 1 || th[0].Files[0].ID != "F0NDA0001" || th[0].Files[0].Name != "NDA draft.csv" {
		t.Fatalf("thread files = %+v %v", th, err)
	}
	if b, _ := json.Marshal(th); strings.Contains(string(b), "/dl/") {
		t.Fatal("download URL leaked to the caller")
	}
	f, text, _, err := w.SlackFileText(ctx, "F0NDA0001", 0)
	if err != nil || f.Name != "NDA draft.csv" || !strings.Contains(text, "協業検討") {
		t.Fatalf("file = %+v %q %v", f, text, err)
	}
	// The token is never sent anywhere but the file host.
	n := len(tokenSentTo)
	if _, _, _, err := w.SlackFileText(ctx, "F0EVIL0001", 0); err == nil || len(tokenSentTo) != n {
		t.Fatalf("foreign download host accepted: %v", err)
	}
	if _, _, _, err := w.SlackFileText(ctx, "../x", 0); err == nil {
		t.Fatal("bad file id accepted")
	}
	scopeOK = false
	if _, _, _, err := w.SlackFileText(ctx, "F0NDA0001", 0); !errors.Is(err, ErrSlackFileScope) {
		t.Fatalf("missing scope: %v", err)
	}
}
