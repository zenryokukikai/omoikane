package connections

// Google Workspace connection (issue #166): authorization-code flow with
// offline access, so the owner's librarian can act on their Drive /
// Docs / Slides / Gmail with the OWNER's own grant.
//
// Scopes are the narrow initial set the issue decided:
//   drive.readonly  read/search the owner's Drive
//   drive.file      create files (Docs/Slides) — only files the app made
//   gmail.readonly  read/search mail; no send, no drafts
//   openid email    to show which account is connected
// Docs/Slides are written through files created under drive.file, so no
// broader documents/presentations scope is needed.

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

// GoogleScopes is the grant a connection requests.
var GoogleScopes = []string{
	"openid",
	"email",
	"https://www.googleapis.com/auth/drive.readonly",
	"https://www.googleapis.com/auth/drive.file",
	"https://www.googleapis.com/auth/gmail.readonly",
}

// Google is the OAuth client for workspace connections. Endpoint fields
// are overridable for tests.
type Google struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	HTTPClient   *http.Client

	AuthURL     string
	TokenURL    string
	RevokeURL   string
	UserInfoURL string
}

func (g *Google) hc() *http.Client {
	if g.HTTPClient != nil {
		return g.HTTPClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func or(v, d string) string {
	if v != "" {
		return v
	}
	return d
}

// AuthorizeURL is where the owner is sent to grant access. loginHint
// pre-selects the account the owner is signed in to omoikane with.
func (g *Google) AuthorizeURL(state, loginHint string) string {
	v := url.Values{}
	v.Set("client_id", g.ClientID)
	v.Set("redirect_uri", g.RedirectURI)
	v.Set("response_type", "code")
	v.Set("scope", strings.Join(GoogleScopes, " "))
	v.Set("state", state)
	v.Set("access_type", "offline")
	// consent: always return a refresh token (Google only issues one on
	// the first grant otherwise, and a reconnect would be left without).
	v.Set("prompt", "consent")
	v.Set("include_granted_scopes", "false")
	if loginHint != "" {
		v.Set("login_hint", loginHint)
	}
	return or(g.AuthURL, "https://accounts.google.com/o/oauth2/v2/auth") + "?" + v.Encode()
}

// Token is the result of a code exchange or refresh.
type Token struct {
	AccessToken  string
	RefreshToken string // empty on refresh
	ExpiresAt    time.Time
	Scope        string
	Email        string // filled by Exchange
}

type tokenJSON struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func (g *Google) postToken(ctx context.Context, form url.Values) (*tokenJSON, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		or(g.TokenURL, "https://oauth2.googleapis.com/token"), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.hc().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var t tokenJSON
	_ = json.Unmarshal(body, &t)
	if resp.StatusCode != http.StatusOK || t.AccessToken == "" {
		// Never echo the response body: it can carry token material.
		if t.Error != "" {
			return nil, fmt.Errorf("google token endpoint: %s", t.Error)
		}
		return nil, fmt.Errorf("google token endpoint: HTTP %d", resp.StatusCode)
	}
	return &t, nil
}

// ErrRevoked means the owner (or an admin) revoked the grant; the
// connection must be made again.
var ErrRevoked = errors.New("connections: google grant revoked or expired; reconnect")

// Exchange turns an authorization code into tokens and the account email.
func (g *Google) Exchange(ctx context.Context, code string) (*Token, error) {
	if code == "" {
		return nil, errors.New("connections: empty code")
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", g.ClientID)
	form.Set("client_secret", g.ClientSecret)
	form.Set("redirect_uri", g.RedirectURI)
	form.Set("grant_type", "authorization_code")
	t, err := g.postToken(ctx, form)
	if err != nil {
		return nil, err
	}
	if t.RefreshToken == "" {
		return nil, errors.New("connections: google returned no refresh token")
	}
	email, err := g.email(ctx, t.AccessToken)
	if err != nil {
		return nil, err
	}
	return &Token{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken,
		ExpiresAt: time.Now().Add(time.Duration(t.ExpiresIn) * time.Second), Scope: t.Scope, Email: email}, nil
}

// Refresh gets a new access token from a refresh token.
func (g *Google) Refresh(ctx context.Context, refreshToken string) (*Token, error) {
	form := url.Values{}
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", g.ClientID)
	form.Set("client_secret", g.ClientSecret)
	form.Set("grant_type", "refresh_token")
	t, err := g.postToken(ctx, form)
	if err != nil {
		if strings.Contains(err.Error(), "invalid_grant") {
			return nil, ErrRevoked
		}
		return nil, err
	}
	return &Token{AccessToken: t.AccessToken,
		ExpiresAt: time.Now().Add(time.Duration(t.ExpiresIn) * time.Second), Scope: t.Scope}, nil
}

// Revoke invalidates the grant at Google (best effort: a token that is
// already invalid is fine).
func (g *Google) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		or(g.RevokeURL, "https://oauth2.googleapis.com/revoke"),
		strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.hc().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
		return fmt.Errorf("google revoke: HTTP %d", resp.StatusCode)
	}
	return nil
}

func (g *Google) email(ctx context.Context, access string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		or(g.UserInfoURL, "https://openidconnect.googleapis.com/v1/userinfo"), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := g.hc().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("google userinfo: HTTP %d", resp.StatusCode)
	}
	var u struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&u); err != nil {
		return "", err
	}
	if u.Email == "" || !u.EmailVerified {
		return "", errors.New("connections: google account email not verified")
	}
	return u.Email, nil
}
