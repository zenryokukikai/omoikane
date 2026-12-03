package api

// Ask your personal librarian from Slack (issue #166): the owner DMs the
// workspace's omoikane app; the message becomes a human message in that
// owner's own /talk thread, so the librarian answers through the SAME
// machinery as the web /talk page (gateway or REST dispatch — one path,
// not a Slack-specific one). The librarian's reply in that thread is
// mirrored back to the owner's Slack DM.
//
// Identity: the Slack sender is mapped to an omoikane user ONLY through
// an existing Slack connection (user_connections.settings.slack_user_id
// for that team). An unconnected Slack user gets a short pointer to
// /my/connections and nothing else.
//
// Authenticity: every request is verified with the app's signing secret
// (v0 HMAC over "v0:<ts>:<body>", ±5 min) before anything is read.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// slackThreadMeta marks the /talk thread that carries a user's Slack
// conversation, so later DMs continue in it.
const slackThreadTitle = "Slack から"

func verifySlackSignature(secret string, r *http.Request, body []byte, now time.Time) bool {
	if secret == "" {
		return false
	}
	ts := r.Header.Get("X-Slack-Request-Timestamp")
	sig := r.Header.Get("X-Slack-Signature")
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		return false
	}
	if d := now.Unix() - t; d > 300 || d < -300 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(sig))
}

type slackEnvelope struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	TeamID    string `json:"team_id"`
	EventID   string `json:"event_id"`
	Event     struct {
		Type        string `json:"type"`
		ChannelType string `json:"channel_type"`
		Channel     string `json:"channel"`
		User        string `json:"user"`
		BotID       string `json:"bot_id"`
		Subtype     string `json:"subtype"`
		Text        string `json:"text"`
		TS          string `json:"ts"`
	} `json:"event"`
}

// slackEvents receives Slack Events API callbacks. Answers 200 fast
// (Slack retries after 3 s); the work runs in the background.
func (h *Handler) slackEvents(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil || h.Connections.Slack == nil || h.SlackSigningSecret == "" {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !verifySlackSignature(h.SlackSigningSecret, r, body, time.Now()) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	var env slackEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if env.Type == "url_verification" {
		writeJSON(w, http.StatusOK, map[string]string{"challenge": env.Challenge})
		return
	}
	w.WriteHeader(http.StatusOK)
	// Slack retries on slowness; a retry of an event we already took is
	// dropped by the event_id memo.
	if r.Header.Get("X-Slack-Retry-Num") != "" && h.slackSeen(env.EventID) {
		return
	}
	h.slackSeen(env.EventID)
	e := env.Event
	if env.Type != "event_callback" || e.Type != "message" || e.ChannelType != "im" ||
		e.BotID != "" || e.Subtype != "" || e.User == "" || strings.TrimSpace(e.Text) == "" {
		return
	}
	go h.slackAsk(env.TeamID, e.User, e.Text)
}

// slackSeen remembers recent Slack event ids (retry dedupe). Returns
// whether the id had been seen before.
func (h *Handler) slackSeen(id string) bool {
	if id == "" {
		return false
	}
	h.slackSeenMu.Lock()
	defer h.slackSeenMu.Unlock()
	if h.slackSeenIDs == nil {
		h.slackSeenIDs = map[string]time.Time{}
	}
	now := time.Now()
	for k, t := range h.slackSeenIDs {
		if now.Sub(t) > 10*time.Minute {
			delete(h.slackSeenIDs, k)
		}
	}
	_, ok := h.slackSeenIDs[id]
	h.slackSeenIDs[id] = now
	return ok
}

// slackAsk posts the DM into the owner's Slack /talk thread and mirrors
// the librarian's reply back.
func (h *Handler) slackAsk(teamID, slackUser, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	uid, err := h.Store.FindUserBySlackID(ctx, teamID, slackUser)
	if err != nil {
		h.Logger.Info("slack ask from an unconnected slack user", "team", teamID)
		_ = h.Connections.SlackBotDM(ctx, teamID, slackUser,
			"omoikane の個人司書に質問するには、先に omoikane で Slack を接続してください("+h.OAuthRedirectBase+"/my/connections)。")
		return
	}
	ul, err := h.Store.GetUserLibrarian(ctx, uid)
	if err != nil || ul.Status != "active" {
		_ = h.Connections.SlackDMOwner(ctx, uid, "個人司書がまだ設定されていません("+h.OAuthRedirectBase+"/my/librarian)。")
		return
	}
	th, err := h.slackTalkThread(ctx, uid)
	if err != nil {
		h.Logger.Error("slack ask: thread", "user_id", uid, "err", err)
		return
	}
	msgID, err := h.storeChatMessage(ctx, th, &store.ChatMessage{
		ThreadID: th.ThreadID, AuthorRole: "human", AuthorUserID: uid, Intent: "talk",
		Content: slackPlain(text),
	})
	if err != nil {
		h.Logger.Error("slack ask: post", "user_id", uid, "err", err)
		return
	}
	h.Logger.Info("slack ask posted", "user_id", uid, "thread_id", th.ThreadID)
	// Mirror the librarian's answer: the first assistant message after
	// ours in this thread.
	sub, unsub := h.Events.Subscribe(nil)
	defer unsub()
	deadline := time.After(9 * time.Minute)
	for {
		select {
		case ev := <-sub:
			if ev.Type != "chat.message" {
				continue
			}
			m, ok := ev.Data.(map[string]any)
			if !ok || m["thread_id"] != th.ThreadID || m["author_role"] == "human" || m["id"] == msgID {
				continue
			}
			content, _ := m["content"].(string)
			if strings.TrimSpace(content) == "" {
				continue
			}
			if err := h.Connections.SlackDMOwner(ctx, uid, content); err != nil {
				h.Logger.Warn("slack ask: reply DM failed", "user_id", uid, "err", err)
			}
			return
		case <-deadline:
			_ = h.Connections.SlackDMOwner(ctx, uid, "時間内に答えられませんでした。もう一度お尋ねいただくか、omoikane の画面でご確認ください。")
			return
		}
	}
}

// slackTalkThread returns the owner's Slack conversation thread, opening
// one (with the gateway routing hook, same as the web /talk) if needed.
func (h *Handler) slackTalkThread(ctx context.Context, uid string) (*store.ChatThread, error) {
	threads, err := h.Store.ListThreads(ctx, "OPEN", uid, 200)
	if err != nil {
		return nil, err
	}
	for _, t := range threads {
		if t.Intent == "talk" && t.Title == slackThreadTitle {
			return t, nil
		}
	}
	id, err := h.Store.OpenThread(ctx, &store.ChatThread{Title: slackThreadTitle, Intent: "talk", CreatedBy: uid})
	if err != nil {
		return nil, err
	}
	h.bindTalkThreadGate(ctx, uid, id)
	return h.Store.GetThread(ctx, id)
}

// slackPlain turns Slack markup into plain text for the librarian:
// <@U…> mentions and <url|label> links.
func slackPlain(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			b.WriteString(s)
			break
		}
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		inner := s[i+1 : i+j]
		if k := strings.IndexByte(inner, '|'); k >= 0 {
			inner = inner[k+1:]
		}
		b.WriteString(inner)
		s = s[i+j+1:]
	}
	return strings.TrimSpace(strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(b.String()))
}
