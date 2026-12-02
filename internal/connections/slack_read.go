package connections

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// SlackMessage is one search hit / thread message, shaped for an LLM.
type SlackMessage struct {
	Channel   string `json:"channel"`
	ChannelID string `json:"channel_id"`
	User      string `json:"user"`
	TS        string `json:"ts"`
	ThreadTS  string `json:"thread_ts,omitempty"`
	Text      string `json:"text"`
	Permalink string `json:"permalink,omitempty"`
}

var (
	slackChanRe = regexp.MustCompile(`^[CGD][A-Z0-9]{6,}$`)
	slackTSRe   = regexp.MustCompile(`^\d{9,11}\.\d{1,6}$`)
)

// SlackSearch searches messages the owner can see (Slack search syntax:
// in:#channel from:@user after:2026-11-01 …).
func (w *Workspace) SlackSearch(ctx context.Context, query string, limit int) ([]SlackMessage, error) {
	if w.M.Slack == nil {
		return nil, ErrNotConnected
	}
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query required")
	}
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	tok, err := w.M.SlackUserToken(ctx, w.UserID)
	if err != nil {
		return nil, err
	}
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
	p := url.Values{"query": {query}, "count": {fmt.Sprint(limit)}, "sort": {"timestamp"}}
	if err := w.M.Slack.API(ctx, tok, "search.messages", p, &r); err != nil {
		return nil, err
	}
	out := make([]SlackMessage, 0, len(r.Messages.Matches))
	for _, m := range r.Messages.Matches {
		u := m.Username
		if u == "" {
			u = m.User
		}
		out = append(out, SlackMessage{Channel: m.Channel.Name, ChannelID: m.Channel.ID, User: u,
			TS: m.TS, Text: m.Text, Permalink: m.Permalink})
	}
	return out, nil
}

// SlackThread reads a thread (or the messages around ts when it is not
// a thread parent) in a channel the owner is in.
func (w *Workspace) SlackThread(ctx context.Context, channelID, ts string, limit int) ([]SlackMessage, error) {
	if w.M.Slack == nil {
		return nil, ErrNotConnected
	}
	if !slackChanRe.MatchString(channelID) || !slackTSRe.MatchString(ts) {
		return nil, errors.New("invalid channel id or ts")
	}
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	tok, err := w.M.SlackUserToken(ctx, w.UserID)
	if err != nil {
		return nil, err
	}
	var r struct {
		Messages []struct {
			User     string `json:"user"`
			TS       string `json:"ts"`
			ThreadTS string `json:"thread_ts"`
			Text     string `json:"text"`
		} `json:"messages"`
	}
	p := url.Values{"channel": {channelID}, "ts": {ts}, "limit": {fmt.Sprint(limit)}}
	if err := w.M.Slack.API(ctx, tok, "conversations.replies", p, &r); err != nil {
		return nil, err
	}
	names := map[string]string{}
	out := make([]SlackMessage, 0, len(r.Messages))
	for _, m := range r.Messages {
		u := m.User
		if u != "" {
			if n, ok := names[u]; ok {
				u = n
			} else {
				var ui struct {
					User struct {
						Name    string `json:"name"`
						Profile struct {
							DisplayName string `json:"display_name"`
							RealName    string `json:"real_name"`
						} `json:"profile"`
					} `json:"user"`
				}
				if w.M.Slack.API(ctx, tok, "users.info", url.Values{"user": {m.User}}, &ui) == nil {
					n := ui.User.Profile.DisplayName
					if n == "" {
						n = ui.User.Profile.RealName
					}
					if n == "" {
						n = ui.User.Name
					}
					names[m.User] = n
					u = n
				}
			}
		}
		out = append(out, SlackMessage{ChannelID: channelID, User: u, TS: m.TS, ThreadTS: m.ThreadTS, Text: m.Text})
	}
	return out, nil
}
