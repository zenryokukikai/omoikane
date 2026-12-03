package connections

// New-arrival collection (issue #166 step 5). Purely mechanical: no
// LLM. Each source keeps a cursor so a run returns only what arrived
// since the previous run. The judge (the owner's librarian) is called
// once per run on the batch, and not at all when the batch is empty.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WatchItem is one new arrival, shaped for the judge.
type WatchItem struct {
	Source string `json:"source"`          // gmail | slack | drive
	Ref    string `json:"ref"`             // stable id within the source
	When   string `json:"when"`            // RFC3339
	From   string `json:"from"`            // sender / author / last modifier
	Where  string `json:"where,omitempty"` // channel / folder
	Title  string `json:"title,omitempty"` // subject / file name
	Text   string `json:"text"`            // snippet / message text (bounded)
	Link   string `json:"link,omitempty"`
}

// WatchBatch is one run's collected arrivals plus the cursors to
// commit once the run has been recorded.
type WatchBatch struct {
	Items   []WatchItem       `json:"items"`
	Cursors map[string]string `json:"-"`
	Errors  map[string]string `json:"errors,omitempty"` // per-source failures (others still collected)
}

const watchItemText = 600
const watchMaxPerSource = 30

func clip(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r", ""))
	if len(s) <= n {
		return s
	}
	return cutUTF8(s, n) + "…"
}

// CollectNew gathers arrivals since the given cursors. A source whose
// cursor is "" is initialised to "now" (first run notifies nothing old)
// and contributes no items. Sources the owner has not connected are
// skipped silently.
func (w *Workspace) CollectNew(ctx context.Context, cursors map[string]string) *WatchBatch {
	b := &WatchBatch{Items: []WatchItem{}, Cursors: map[string]string{}, Errors: map[string]string{}}
	now := time.Now().UTC()
	if w.M.Google != nil {
		if items, next, err := w.newMail(ctx, cursors["gmail"], now); err == nil {
			b.Items = append(b.Items, items...)
			b.Cursors["gmail"] = next
		} else if !errors.Is(err, ErrNotConnected) {
			b.Errors["gmail"] = err.Error()
		}
		if items, next, err := w.newDrive(ctx, cursors["drive"], now); err == nil {
			b.Items = append(b.Items, items...)
			b.Cursors["drive"] = next
		} else if !errors.Is(err, ErrNotConnected) {
			b.Errors["drive"] = err.Error()
		}
	}
	if w.M.Slack != nil {
		if items, next, err := w.newSlack(ctx, cursors["slack"], now); err == nil {
			b.Items = append(b.Items, items...)
			b.Cursors["slack"] = next
		} else if !errors.Is(err, ErrNotConnected) {
			b.Errors["slack"] = err.Error()
		}
	}
	if len(b.Errors) == 0 {
		b.Errors = nil
	}
	return b
}

// newMail: messages received after the cursor (epoch seconds), in the
// inbox, not sent by the owner.
func (w *Workspace) newMail(ctx context.Context, cursor string, now time.Time) ([]WatchItem, string, error) {
	if _, err := w.M.GoogleAccessToken(ctx, w.UserID); err != nil {
		return nil, "", err
	}
	next := strconv.FormatInt(now.Unix(), 10)
	if cursor == "" {
		return nil, next, nil
	}
	msgs, err := w.GmailSearch(ctx, "in:inbox -from:me after:"+cursor, watchMaxPerSource)
	if err != nil {
		return nil, "", err
	}
	out := make([]WatchItem, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, WatchItem{Source: "gmail", Ref: m.ID, When: m.Date, From: m.From, Title: m.Subject,
			Text: clip(m.Snippet, watchItemText), Link: "https://mail.google.com/mail/u/0/#all/" + m.ID})
	}
	return out, next, nil
}

// newDrive: files the owner can see that someone ELSE modified after the
// cursor (RFC3339), excluding trashed.
func (w *Workspace) newDrive(ctx context.Context, cursor string, now time.Time) ([]WatchItem, string, error) {
	if _, err := w.M.GoogleAccessToken(ctx, w.UserID); err != nil {
		return nil, "", err
	}
	next := now.Format(time.RFC3339)
	if cursor == "" {
		return nil, next, nil
	}
	v := url.Values{}
	v.Set("q", fmt.Sprintf("modifiedTime > '%s' and trashed = false", driveQueryEscape(cursor)))
	v.Set("pageSize", strconv.Itoa(watchMaxPerSource))
	v.Set("orderBy", "modifiedTime desc")
	v.Set("fields", "files(id,name,mimeType,modifiedTime,webViewLink,lastModifyingUser(displayName,me))")
	v.Set("includeItemsFromAllDrives", "true")
	v.Set("supportsAllDrives", "true")
	v.Set("corpora", "allDrives")
	var r struct {
		Files []struct {
			ID, Name, MimeType, ModifiedTime, WebViewLink string
			LastModifyingUser                             struct {
				DisplayName string `json:"displayName"`
				Me          bool   `json:"me"`
			} `json:"lastModifyingUser"`
		}
	}
	if err := w.call(ctx, http.MethodGet, or(w.DriveBase, "https://www.googleapis.com")+"/drive/v3/files?"+v.Encode(), nil, "", &r); err != nil {
		return nil, "", err
	}
	var out []WatchItem
	for _, f := range r.Files {
		if f.LastModifyingUser.Me {
			continue // the owner's own edits are not news to them
		}
		out = append(out, WatchItem{Source: "drive", Ref: f.ID + "@" + f.ModifiedTime, When: f.ModifiedTime,
			From: f.LastModifyingUser.DisplayName, Title: f.Name, Text: "(" + f.MimeType + " が更新された)", Link: f.WebViewLink})
	}
	return out, next, nil
}

// newSlack: messages mentioning the owner or in their DMs, after the
// cursor (epoch seconds), excluding the owner's own messages.
func (w *Workspace) newSlack(ctx context.Context, cursor string, now time.Time) ([]WatchItem, string, error) {
	tok, err := w.M.SlackUserToken(ctx, w.UserID)
	if err != nil {
		return nil, "", err
	}
	next := strconv.FormatInt(now.Unix(), 10)
	if cursor == "" {
		return nil, next, nil
	}
	c, err := w.M.Store.GetUserConnection(ctx, w.UserID, ProviderSlack)
	if err != nil {
		return nil, "", err
	}
	var st slackSettings
	_ = json.Unmarshal([]byte(c.Settings), &st)
	since, _ := strconv.ParseInt(cursor, 10, 64)
	// Slack search's after: is day-granular; filter precisely by ts below.
	day := time.Unix(since, 0).UTC().AddDate(0, 0, -1).Format("2006-01-02")
	queries := []string{"to:me after:" + day, "<@" + st.SlackUserID + "> after:" + day}
	seen := map[string]bool{}
	var out []WatchItem
	for _, q := range queries {
		var r struct {
			Messages struct {
				Matches []struct {
					Channel struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"channel"`
					User      string `json:"user"`
					Username  string `json:"username"`
					TS        string `json:"ts"`
					Text      string `json:"text"`
					Permalink string `json:"permalink"`
				} `json:"matches"`
			} `json:"messages"`
		}
		p := url.Values{"query": {q}, "count": {strconv.Itoa(watchMaxPerSource)}, "sort": {"timestamp"}}
		if err := w.M.Slack.API(ctx, tok, "search.messages", p, &r); err != nil {
			return nil, "", err
		}
		for _, m := range r.Messages.Matches {
			ts, _ := strconv.ParseFloat(m.TS, 64)
			if int64(ts) <= since || m.User == st.SlackUserID || seen[m.Channel.ID+m.TS] {
				continue
			}
			seen[m.Channel.ID+m.TS] = true
			from := m.Username
			if from == "" {
				from = m.User
			}
			out = append(out, WatchItem{Source: "slack", Ref: m.Channel.ID + "/" + m.TS,
				When: time.Unix(int64(ts), 0).UTC().Format(time.RFC3339), From: from, Where: m.Channel.Name,
				Text: clip(m.Text, watchItemText), Link: m.Permalink})
		}
	}
	return out, next, nil
}

// SlackDMOwner sends text to the owner as a DM from the app's bot. The
// only write the watch performs.
func (m *Manager) SlackDMOwner(ctx context.Context, userID, text string) error {
	if m.Slack == nil {
		return ErrNotConnected
	}
	c, err := m.Store.GetUserConnection(ctx, userID, ProviderSlack)
	if err != nil {
		return ErrNotConnected
	}
	bot, err := m.Sealer.Open(c.AccessToken, aad(userID, ProviderSlack, "access"))
	if err != nil || bot == "" {
		return ErrRevoked
	}
	var st slackSettings
	_ = json.Unmarshal([]byte(c.Settings), &st)
	if st.SlackUserID == "" {
		return errors.New("slack: owner's slack user id unknown; reconnect")
	}
	var open struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	if err := m.Slack.API(ctx, bot, "conversations.open", url.Values{"users": {st.SlackUserID}}, &open); err != nil {
		return err
	}
	return m.Slack.API(ctx, bot, "chat.postMessage", url.Values{"channel": {open.Channel.ID}, "text": {text}}, nil)
}

// SlackBotDM sends text from the app's bot to an arbitrary Slack user in
// the team (used only to point an unconnected sender at the connect
// page). Uses the bot token of any connection in that team.
func (m *Manager) SlackBotDM(ctx context.Context, teamID, slackUserID, text string) error {
	if m.Slack == nil {
		return ErrNotConnected
	}
	owner, sealed, err := m.Store.AnySlackBotToken(ctx, teamID)
	if err != nil {
		return ErrNotConnected
	}
	bot, err := m.Sealer.Open(sealed, aad(owner, ProviderSlack, "access"))
	if err != nil || bot == "" {
		return ErrRevoked
	}
	var open struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	if err := m.Slack.API(ctx, bot, "conversations.open", url.Values{"users": {slackUserID}}, &open); err != nil {
		return err
	}
	return m.Slack.API(ctx, bot, "chat.postMessage", url.Values{"channel": {open.Channel.ID}, "text": {text}}, nil)
}
