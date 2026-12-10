package connections

// Slack connection (issue #166): the owner installs the workspace's
// omoikane Slack app and grants a USER token with read-only scopes, so
// their librarian can search and read what the owner can see. The bot
// token that comes with the install is kept for the later notification
// step (DM the owner) — the librarian never posts as the owner.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ProviderSlack is the provider key in user_connections.
const ProviderSlack = "slack"

// SlackUserScopes: read-only. search:read covers message search across
// channels/DMs the owner is in; the *:history / *:read scopes allow
// reading a thread or channel around a hit; users:read resolves names;
// files:read downloads a file attached to a message (read as text).
var SlackUserScopes = []string{
	"search:read",
	"files:read",
	"channels:history", "channels:read",
	"groups:history", "groups:read",
	"im:history", "im:read",
	"mpim:history", "mpim:read",
	"users:read",
}

// SlackBotScopes: only what the notification step needs — DM the
// owner. No channel posting.
var SlackBotScopes = []string{"chat:write", "im:write"}

// Slack is the OAuth v2 client for the workspace app.
type Slack struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	HTTPClient   *http.Client

	AuthURL string // https://slack.com/oauth/v2/authorize
	APIBase string // https://slack.com/api
}

func (s *Slack) hc() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// AuthorizeURL sends the owner to install/grant the app.
func (s *Slack) AuthorizeURL(state string) string {
	v := url.Values{}
	v.Set("client_id", s.ClientID)
	v.Set("scope", strings.Join(SlackBotScopes, ","))
	v.Set("user_scope", strings.Join(SlackUserScopes, ","))
	v.Set("redirect_uri", s.RedirectURI)
	v.Set("state", state)
	return or(s.AuthURL, "https://slack.com/oauth/v2/authorize") + "?" + v.Encode()
}

// SlackGrant is the result of the OAuth exchange.
type SlackGrant struct {
	UserToken  string
	UserScopes string
	BotToken   string
	UserID     string // the owner's Slack user id
	TeamID     string
	TeamName   string
}

// Exchange turns the code into the owner's user token (+ bot token).
func (s *Slack) Exchange(ctx context.Context, code string) (*SlackGrant, error) {
	if code == "" {
		return nil, errors.New("connections: empty code")
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", s.ClientID)
	form.Set("client_secret", s.ClientSecret)
	form.Set("redirect_uri", s.RedirectURI)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, or(s.APIBase, "https://slack.com/api")+"/oauth.v2.access", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.hc().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool   `json:"ok"`
		Error       string `json:"error"`
		AccessToken string `json:"access_token"`
		Team        struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"team"`
		AuthedUser struct {
			ID          string `json:"id"`
			Scope       string `json:"scope"`
			AccessToken string `json:"access_token"`
		} `json:"authed_user"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return nil, fmt.Errorf("slack oauth: %w", err)
	}
	if !r.OK {
		return nil, fmt.Errorf("slack oauth: %s", r.Error)
	}
	if r.AuthedUser.AccessToken == "" {
		return nil, errors.New("slack oauth: no user token granted")
	}
	return &SlackGrant{UserToken: r.AuthedUser.AccessToken, UserScopes: r.AuthedUser.Scope, BotToken: r.AccessToken,
		UserID: r.AuthedUser.ID, TeamID: r.Team.ID, TeamName: r.Team.Name}, nil
}

// API calls a Slack Web API method with token; out receives the JSON.
// A Slack-level error (ok:false) becomes an error carrying only the
// error code (never message content).
func (s *Slack) API(ctx context.Context, token, method string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, or(s.APIBase, "https://slack.com/api")+"/"+method, strings.NewReader(params.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.hc().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var head struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(b, &head)
	if !head.OK {
		if head.Error == "invalid_auth" || head.Error == "token_revoked" || head.Error == "account_inactive" {
			return ErrRevoked
		}
		return fmt.Errorf("slack %s: %s", method, head.Error)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Download GETs a private Slack file URL with the user token, reading
// at most limit bytes (over the limit is an error). Slack answers an
// HTML sign-in page instead of the file when the token lacks
// files:read; that is reported as such.
func (s *Slack) Download(ctx context.Context, token, fileURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.hc().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 || strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return nil, ErrSlackFileScope
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("file too large (over %d bytes)", limit)
	}
	return b, nil
}

// ErrSlackFileScope: the grant cannot download files (reconnect Slack
// so the files:read scope is granted).
var ErrSlackFileScope = errors.New("slack: cannot download the file with this grant (reconnect Slack at /my/connections to grant files:read)")

// Revoke invalidates a token (best effort).
func (s *Slack) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	err := s.API(ctx, token, "auth.revoke", url.Values{}, nil)
	if errors.Is(err, ErrRevoked) {
		return nil
	}
	return err
}
