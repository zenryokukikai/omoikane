package connections

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/zenryokukikai/omoikane/internal/textcut"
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
	// Files attached to the message (name / type / size / file_id);
	// slack/file reads one of them as text.
	Files []SlackFile `json:"files,omitempty"`
}

// SlackFile is a file attached to a Slack message. The download URL
// never leaves the server; slack/file takes the file_id.
type SlackFile struct {
	ID       string `json:"file_id"`
	Name     string `json:"name"`
	MimeType string `json:"mime_type"`
	Size     int    `json:"size"`
}

type slackRawFile struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Title              string `json:"title"`
	Mimetype           string `json:"mimetype"`
	Size               int    `json:"size"`
	URLPrivateDownload string `json:"url_private_download"`
}

func slackFiles(fs []slackRawFile) []SlackFile {
	var out []SlackFile
	for _, f := range fs {
		name := f.Name
		if u, err := url.PathUnescape(name); err == nil {
			name = u
		}
		if name == "" {
			name = f.Title
		}
		out = append(out, SlackFile{ID: f.ID, Name: name, MimeType: f.Mimetype, Size: f.Size})
	}
	return out
}

var slackFileIDRe = regexp.MustCompile(`^F[A-Z0-9]{6,}$`)

// SlackFileText downloads one file the owner can see (by file_id) and
// returns its text (ExtractText). Needs the files:read user scope.
func (w *Workspace) SlackFileText(ctx context.Context, fileID string, maxBytes int) (SlackFile, string, bool, error) {
	if w.M.Slack == nil {
		return SlackFile{}, "", false, ErrNotConnected
	}
	if !slackFileIDRe.MatchString(fileID) {
		return SlackFile{}, "", false, errors.New("invalid file id")
	}
	if maxBytes <= 0 || maxBytes > 200_000 {
		maxBytes = 40_000
	}
	tok, err := w.M.SlackUserToken(ctx, w.UserID)
	if err != nil {
		return SlackFile{}, "", false, err
	}
	var info struct {
		File slackRawFile `json:"file"`
	}
	if err := w.M.Slack.API(ctx, tok, "files.info", url.Values{"file": {fileID}}, &info); err != nil {
		return SlackFile{}, "", false, err
	}
	f := slackFiles([]slackRawFile{info.File})[0]
	if info.File.Size > MaxExtractBytes {
		return f, "", false, fmt.Errorf("file too large (%d bytes)", info.File.Size)
	}
	// The user token is sent only to Slack's own file host (a test
	// fake replaces it via slackFileHostOverride).
	u, err := url.Parse(info.File.URLPrivateDownload)
	if err != nil || !slackFileHostOK(u) {
		return f, "", false, errors.New("unexpected download location")
	}
	data, err := w.M.Slack.Download(ctx, tok, info.File.URLPrivateDownload, MaxExtractBytes)
	if err != nil {
		return f, "", false, err
	}
	text, err := ExtractText(ctx, f.Name, f.MimeType, data)
	if err != nil {
		return f, "", false, err
	}
	truncated := false
	if len(text) > maxBytes {
		text, truncated = textcut.Bytes(text, maxBytes), true
	}
	return f, text, truncated, nil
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
				User      string         `json:"user"`
				Username  string         `json:"username"`
				TS        string         `json:"ts"`
				Text      string         `json:"text"`
				Permalink string         `json:"permalink"`
				Files     []slackRawFile `json:"files"`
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
			TS: m.TS, Text: m.Text, Permalink: m.Permalink, Files: slackFiles(m.Files)})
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
			User     string         `json:"user"`
			TS       string         `json:"ts"`
			ThreadTS string         `json:"thread_ts"`
			Text     string         `json:"text"`
			Files    []slackRawFile `json:"files"`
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
		out = append(out, SlackMessage{ChannelID: channelID, User: u, TS: m.TS, ThreadTS: m.ThreadTS, Text: m.Text, Files: slackFiles(m.Files)})
	}
	return out, nil
}

// slackFileHostOverride lets tests serve files from a fake (scheme://host).
var slackFileHostOverride string

func slackFileHostOK(u *url.URL) bool {
	if slackFileHostOverride != "" {
		return u.Scheme+"://"+u.Host == slackFileHostOverride
	}
	return u.Scheme == "https" && u.Host == "files.slack.com"
}
