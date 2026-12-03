package dashboard

// /my/connections — the owner connects their own Google Workspace so
// their personal librarian can read Drive/Gmail and write into a folder
// they choose, with the OWNER's grant (issue #166).
//
// Every write route (connect, disconnect, settings) is a POST that must
// come from this origin (sameOrigin) — they move grants, so the
// SameSite=Lax cookie alone is not the only guard.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/auth/oauth"
	"github.com/zenryokukikai/omoikane/internal/connections"
	"github.com/zenryokukikai/omoikane/internal/store"
)

const connStateCookie = "kb_conn_state"

// GoogleSettings is user_connections.settings for provider google.
type GoogleSettings struct {
	// OutputFolderID is the Drive folder the librarian creates Docs /
	// Slides in. Empty = the owner's My Drive root.
	OutputFolderID string `json:"output_folder_id,omitempty"`
}

// ConnectionView is what the page shows for one provider.
type ConnectionView struct {
	Provider  string
	Connected bool
	Account   string
	Scopes    []string
	Google    GoogleSettings
	// Slack: whether the Slack app is configured on this server, and
	// the owner's Slack connection (workspace name).
	SlackEnabled   bool
	SlackConnected bool
	SlackTeam      string
}

func (h *Handler) connectionsUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	tok := auth.FromContext(r.Context())
	if tok == nil || tok.UserID == "" {
		http.Redirect(w, r, "/login?next=/my/connections", http.StatusFound)
		return "", false
	}
	return tok.UserID, true
}

// sameOrigin rejects a cross-site POST: Origin (or Referer) must name
// this host.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		o = r.Header.Get("Referer")
	}
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func (h *Handler) connectionsPage(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil {
		http.NotFound(w, r)
		return
	}
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	pc := h.renderCtx(r)
	pc.Title = "omoikane — 外部サービスとの接続"
	v := ConnectionView{Provider: connections.ProviderGoogle}
	if c, err := h.Store.GetUserConnection(r.Context(), uid, connections.ProviderGoogle); err == nil {
		v.Connected = true
		v.Account = c.Account
		v.Scopes = strings.Fields(c.Scopes)
		_ = json.Unmarshal([]byte(c.Settings), &v.Google)
	}
	v.SlackEnabled = h.Connections.Slack != nil
	if c, err := h.Store.GetUserConnection(r.Context(), uid, connections.ProviderSlack); err == nil {
		v.SlackConnected = true
		v.SlackTeam = c.Account
	}
	pc.Connection = &v
	pc.Flash = r.URL.Query().Get("msg")
	h.render(w, "connections", pc)
}

// setConnState issues the per-flow state cookie
// "<state>:<user>:<return query>". The return query is the ?token= the
// page was opened with (token-only sign-in has no session cookie), so
// the redirect after the callback lands signed in. HttpOnly, path-
// scoped, 10 minutes, bound to the user.
func (h *Handler) setConnState(w http.ResponseWriter, r *http.Request, uid string) (string, error) {
	state, err := oauth.NewState()
	if err != nil {
		return "", err
	}
	ret := ""
	if t := r.URL.Query().Get("token"); t != "" {
		ret = url.Values{"token": {t}}.Encode()
	}
	http.SetCookie(w, &http.Cookie{Name: connStateCookie, Value: state + ":" + uid + ":" + ret, Path: "/my/connections",
		MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || h.SecureCookies})
	return state, nil
}

// readConnState checks a callback's state against the cookie and the
// signed-in user (if any); ok=false means it already redirected.
func (h *Handler) readConnState(w http.ResponseWriter, r *http.Request) (uid string, back func(string), ok bool) {
	ck, err := r.Cookie(connStateCookie)
	http.SetCookie(w, &http.Cookie{Name: connStateCookie, Value: "", Path: "/my/connections", MaxAge: -1})
	state, ret := "", ""
	if err == nil {
		parts := strings.SplitN(ck.Value, ":", 3)
		if len(parts) >= 2 {
			state, uid = parts[0], parts[1]
		}
		if len(parts) == 3 {
			ret = parts[2]
		}
	}
	back = func(msg string) {
		dest := "/my/connections?msg=" + msg
		if ret != "" {
			dest += "&" + ret
		}
		http.Redirect(w, r, dest, http.StatusFound)
	}
	if state == "" || uid == "" || r.URL.Query().Get("state") != state {
		http.Redirect(w, r, "/my/connections?msg=state", http.StatusFound)
		return "", nil, false
	}
	if tok := auth.FromContext(r.Context()); tok != nil && tok.UserID != "" && tok.UserID != uid {
		back("state")
		return "", nil, false
	}
	return uid, back, true
}

// connectSlack starts the Slack app install / user grant.
func (h *Handler) connectSlack(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil || h.Connections.Slack == nil {
		http.NotFound(w, r)
		return
	}
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	state, err := h.setConnState(w, r, uid)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, h.Connections.Slack.AuthorizeURL(state), http.StatusSeeOther)
}

func (h *Handler) slackCallback(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil || h.Connections.Slack == nil {
		http.NotFound(w, r)
		return
	}
	uid, back, ok := h.readConnState(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("error") != "" {
		back("denied")
		return
	}
	g, err := h.Connections.Slack.Exchange(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		h.Logger().Warn("slack connect: exchange failed", "user_id", uid, "err", err)
		back("failed")
		return
	}
	if err := h.Connections.SaveSlack(r.Context(), uid, g); err != nil {
		h.Logger().Error("slack connect: save failed", "user_id", uid, "err", err)
		back("failed")
		return
	}
	h.Logger().Info("slack connected", "user_id", uid, "team", g.TeamName)
	back("slack_connected")
}

func (h *Handler) disconnectSlack(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil {
		http.NotFound(w, r)
		return
	}
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := h.Connections.DisconnectSlack(r.Context(), uid); err != nil {
		h.Logger().Warn("slack disconnect: revoke failed", "user_id", uid, "err", err)
	}
	http.Redirect(w, r, backTo(r, "slack_disconnected"), http.StatusSeeOther)
}

// connectGoogle starts the OAuth flow (POST so a link can't trigger it).
func (h *Handler) connectGoogle(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil {
		http.NotFound(w, r)
		return
	}
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	state, err := h.setConnState(w, r, uid)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	hint := ""
	if me, err := h.Store.GetUser(r.Context(), uid); err == nil {
		hint = me.Email
	}
	http.Redirect(w, r, h.Connections.Google.AuthorizeURL(state, hint), http.StatusSeeOther)
}

func (h *Handler) googleCallback(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil {
		http.NotFound(w, r)
		return
	}
	// The return from Google carries no ?token= (token-only sign-in has
	// no session cookie): the user comes from the state cookie set by
	// connectGoogle, cross-checked against a signed-in user if any.
	uid, back, ok := h.readConnState(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("error") != "" {
		back("denied")
		return
	}
	tok, err := h.Connections.Google.Exchange(r.Context(), q.Get("code"))
	if err != nil {
		h.Logger().Warn("google connect: exchange failed", "user_id", uid, "err", err)
		back("failed")
		return
	}
	if err := h.Connections.SaveGoogle(r.Context(), uid, tok); err != nil {
		h.Logger().Error("google connect: save failed", "user_id", uid, "err", err)
		back("failed")
		return
	}
	h.Logger().Info("google connected", "user_id", uid, "account", tok.Email)
	back("connected")
}

func (h *Handler) disconnectGoogle(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil {
		http.NotFound(w, r)
		return
	}
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := h.Connections.DisconnectGoogle(r.Context(), uid); err != nil {
		// The row is gone either way; a failed revoke is logged.
		h.Logger().Warn("google disconnect: revoke failed", "user_id", uid, "err", err)
	}
	http.Redirect(w, r, backTo(r, "disconnected"), http.StatusSeeOther)
}

// backTo is /my/connections?msg=… keeping the caller's ?token= (token-
// only sign-in has no session cookie; dropping it lands on /login).
func backTo(r *http.Request, msg string) string {
	dest := "/my/connections?msg=" + url.QueryEscape(msg)
	if t := r.URL.Query().Get("token"); t != "" {
		dest += "&" + url.Values{"token": {t}}.Encode()
	}
	return dest
}

// driveIDRe accepts a bare Drive id; driveURLRe pulls it out of a
// folder URL (…/folders/<id>).
var (
	driveIDRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{10,}$`)
	driveURLRe = regexp.MustCompile(`/folders/([A-Za-z0-9_-]{10,})`)
)

func parseDriveFolder(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	if m := driveURLRe.FindStringSubmatch(s); m != nil {
		return m[1], true
	}
	if driveIDRe.MatchString(s) {
		return s, true
	}
	return "", false
}

func (h *Handler) saveGoogleSettings(w http.ResponseWriter, r *http.Request) {
	if h.Connections == nil {
		http.NotFound(w, r)
		return
	}
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	folder, valid := parseDriveFolder(r.FormValue("output_folder"))
	if !valid {
		http.Redirect(w, r, backTo(r, "badfolder"), http.StatusSeeOther)
		return
	}
	b, _ := json.Marshal(GoogleSettings{OutputFolderID: folder})
	if err := h.Store.SetUserConnectionSettings(r.Context(), uid, connections.ProviderGoogle, string(b)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Redirect(w, r, backTo(r, "notconnected"), http.StatusSeeOther)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, backTo(r, "saved"), http.StatusSeeOther)
}

// watchFeedback records the owner's reaction to a new-arrival
// notification (issue #166): the 👍/👎 links in the Slack DM land here.
// A GET from the owner's own browser session; it only ever touches the
// signed-in user's own row, and the value is one of two words.
func (h *Handler) watchFeedback(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.connectionsUser(w, r)
	if !ok {
		return
	}
	v := r.URL.Query().Get("v")
	if v != "useful" && v != "not_needed" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := h.Store.SetWatchFeedback(r.Context(), uid, id, v); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	pc := h.renderCtx(r)
	pc.Title = "omoikane — ありがとうございます"
	pc.Flash = v
	h.render(w, "watch_feedback", pc)
}
