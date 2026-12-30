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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/textcut"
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
	// OwnerFollowup is what the owner themself wrote in the same
	// conversation AFTER this item (mail thread / Slack thread or DM),
	// "" when nothing. A fact for the judge — it decides whether the
	// item still needs the owner (no rule drops it here).
	OwnerFollowup string `json:"owner_followup,omitempty"`
}

// maxFollowupChecks bounds the per-run follow-up lookups (API calls).
const maxFollowupChecks = 20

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
	return textcut.Bytes(s, n) + "…"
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
	for i, m := range msgs {
		it := WatchItem{Source: "gmail", Ref: m.ID, When: m.Date, From: m.From, Title: m.Subject,
			Text: clip(m.Snippet, watchItemText), Link: "https://mail.google.com/mail/u/0/#all/" + m.ID}
		if i < maxFollowupChecks {
			it.OwnerFollowup = w.mailOwnerFollowup(ctx, m.ID)
		}
		out = append(out, it)
	}
	return out, next, nil
}

// mailOwnerFollowup: the owner's own (SENT) messages in the same thread
// after msgID, as "date: snippet" lines. Best effort ("" on error).
func (w *Workspace) mailOwnerFollowup(ctx context.Context, msgID string) string {
	base := or(w.GmailBase, "https://gmail.googleapis.com") + "/gmail/v1/users/me"
	var m struct {
		ThreadID     string `json:"threadId"`
		InternalDate string `json:"internalDate"`
	}
	if w.call(ctx, http.MethodGet, base+"/messages/"+url.PathEscape(msgID)+"?format=minimal", nil, "", &m) != nil || m.ThreadID == "" {
		return ""
	}
	var t struct {
		Messages []struct {
			LabelIDs     []string `json:"labelIds"`
			InternalDate string   `json:"internalDate"`
			Snippet      string   `json:"snippet"`
		} `json:"messages"`
	}
	if w.call(ctx, http.MethodGet, base+"/threads/"+url.PathEscape(m.ThreadID)+"?format=minimal", nil, "", &t) != nil {
		return ""
	}
	after, _ := strconv.ParseInt(m.InternalDate, 10, 64)
	var lines []string
	for _, x := range t.Messages {
		d, _ := strconv.ParseInt(x.InternalDate, 10, 64)
		if d <= after || !hasLabel(x.LabelIDs, "SENT") {
			continue
		}
		lines = append(lines, time.UnixMilli(d).UTC().Format(time.RFC3339)+" 返信: "+clip(x.Snippet, 200))
	}
	return capFollowup(lines)
}

func hasLabel(ls []string, l string) bool {
	for _, x := range ls {
		if x == l {
			return true
		}
	}
	return false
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
			it := WatchItem{Source: "slack", Ref: m.Channel.ID + "/" + m.TS,
				When: time.Unix(int64(ts), 0).UTC().Format(time.RFC3339), From: from, Where: m.Channel.Name,
				Text: clip(m.Text, watchItemText), Link: m.Permalink}
			if len(out) < maxFollowupChecks {
				it.OwnerFollowup = w.slackOwnerFollowup(ctx, tok, st.SlackUserID, m.Channel.ID, m.TS, m.Permalink)
			}
			out = append(out, it)
		}
	}
	return out, next, nil
}

// slackOwnerFollowup: what the owner posted after ts in the same
// conversation — the thread the item is in (or the thread started on
// it), and for DMs / small channels the channel itself. Best effort.
func (w *Workspace) slackOwnerFollowup(ctx context.Context, tok, owner, channel, ts, permalink string) string {
	if owner == "" || !slackChanRe.MatchString(channel) || !slackTSRe.MatchString(ts) {
		return ""
	}
	type msg struct {
		User string `json:"user"`
		TS   string `json:"ts"`
		Text string `json:"text"`
	}
	var lines []string
	seen := map[string]bool{}
	collect := func(ms []msg) {
		for _, x := range ms {
			if x.User != owner || seen[x.TS] || !tsAfter(x.TS, ts) {
				continue
			}
			seen[x.TS] = true
			f, _ := strconv.ParseFloat(x.TS, 64)
			lines = append(lines, time.Unix(int64(f), 0).UTC().Format(time.RFC3339)+" 発言: "+clip(x.Text, 200))
		}
	}
	// The thread: the item's parent (from the permalink) or the item itself.
	thread := ts
	if u, err := url.Parse(permalink); err == nil {
		if tt := u.Query().Get("thread_ts"); slackTSRe.MatchString(tt) {
			thread = tt
		}
	}
	var rep struct {
		Messages []msg `json:"messages"`
	}
	if w.M.Slack.API(ctx, tok, "conversations.replies", url.Values{"channel": {channel}, "ts": {thread}, "oldest": {ts}, "limit": {"50"}}, &rep) == nil {
		collect(rep.Messages)
	}
	// The conversation after the item (a DM answer is usually not threaded).
	var hist struct {
		Messages []msg `json:"messages"`
	}
	if w.M.Slack.API(ctx, tok, "conversations.history", url.Values{"channel": {channel}, "oldest": {ts}, "limit": {"30"}}, &hist) == nil {
		collect(hist.Messages)
	}
	return capFollowup(lines)
}

// maxFollowupLines bounds owner_followup: the judge needs "has the
// owner answered, and what was the latest", not the whole conversation.
const maxFollowupLines = 8

// capFollowup keeps the latest maxFollowupLines lines (each line starts
// with an RFC3339 timestamp, so a string sort is chronological).
func capFollowup(lines []string) string {
	sort.Strings(lines)
	if len(lines) > maxFollowupLines {
		lines = append([]string{fmt.Sprintf("(ほかに %d 件の発言あり)", len(lines)-maxFollowupLines)}, lines[len(lines)-maxFollowupLines:]...)
	}
	return strings.Join(lines, "\n")
}

func tsAfter(a, b string) bool {
	fa, _ := strconv.ParseFloat(a, 64)
	fb, _ := strconv.ParseFloat(b, 64)
	return fa > fb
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
