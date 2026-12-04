package connections

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// The owner's reply (a SENT message later in the same thread) is
// reported; earlier SENT messages and other people's replies are not.
func TestMailOwnerFollowup(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "kb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.CreateUser(ctx, &store.User{ID: "alice", Name: "alice", Role: "member"})
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	sealer, _ := NewSealer(base64.StdEncoding.EncodeToString(k))
	rt, _ := sealer.Seal("refresh", aad("alice", ProviderGoogle, "refresh"))
	at, _ := sealer.Seal("access", aad("alice", ProviderGoogle, "access"))
	exp := time.Now().Add(time.Hour)
	_ = st.PutUserConnection(ctx, &store.UserConnection{UserID: "alice", Provider: ProviderGoogle, Account: "a@example.com",
		RefreshToken: rt, AccessToken: at, ExpiresAt: &exp})
	gs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/messages/m1"):
			_ = json.NewEncoder(w).Encode(map[string]any{"threadId": "t1", "internalDate": "2000"})
		case strings.HasSuffix(r.URL.Path, "/threads/t1"):
			_ = json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]any{
				{"labelIds": []string{"SENT"}, "internalDate": "1000", "snippet": "earlier question from me"},
				{"labelIds": []string{"INBOX"}, "internalDate": "2000", "snippet": "the request"},
				{"labelIds": []string{"INBOX"}, "internalDate": "2500", "snippet": "someone else"},
				{"labelIds": []string{"SENT"}, "internalDate": "3000", "snippet": "16時で参加します"},
			}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer gs.Close()
	w := &Workspace{M: &Manager{Store: st, Sealer: sealer, Google: &Google{}}, UserID: "alice", GmailBase: gs.URL}
	got := w.mailOwnerFollowup(ctx, "m1")
	if !strings.Contains(got, "16時で参加します") || strings.Contains(got, "earlier") || strings.Contains(got, "someone else") {
		t.Fatalf("followup = %q", got)
	}
}

func TestCapFollowupKeepsLatest(t *testing.T) {
	var lines []string
	for i := 20; i >= 1; i-- { // newest first, like conversations.history
		lines = append(lines, fmt.Sprintf("2026-12-04T00:%02d:00Z 発言: m%d", i, i))
	}
	got := capFollowup(lines)
	if !strings.Contains(got, "ほかに 12 件") || !strings.HasSuffix(got, "m20") || strings.Contains(got, "m12\n") {
		t.Fatalf("got %q", got)
	}
}
