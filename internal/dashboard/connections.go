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
	"strings"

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
	pc.Connection = &v
	pc.Flash = r.URL.Query().Get("msg")
	h.render(w, "connections", pc)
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
	state, err := oauth.NewState()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// The state is bound to the user: a callback finishing for another
	// signed-in user (shared browser) is refused.
	// The cookie carries "<state>:<user>[:<return query>]". The return
	// query is the ?token= the page was opened with (token-only sign-in
	// has no session cookie), so the redirect after the callback lands
	// signed-in instead of on /login. HttpOnly, path-scoped, 10 minutes.
	ret := ""
	if t := r.URL.Query().Get("token"); t != "" {
		ret = url.Values{"token": {t}}.Encode()
	}
	http.SetCookie(w, &http.Cookie{Name: connStateCookie, Value: state + ":" + uid + ":" + ret, Path: "/my/connections",
		MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || h.SecureCookies})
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
	// The return from Google carries no ?token= and, with token-only
	// sign-in (no session cookie), no other credential either. The user
	// is therefore taken from the state cookie set by connectGoogle —
	// HttpOnly, path-scoped, 10-minute, and bound to the random state
	// Google echoes back — and cross-checked against the signed-in user
	// when there is one.
	ck, err := r.Cookie(connStateCookie)
	http.SetCookie(w, &http.Cookie{Name: connStateCookie, Value: "", Path: "/my/connections", MaxAge: -1})
	q := r.URL.Query()
	state, uid, ret := "", "", ""
	if err == nil {
		parts := strings.SplitN(ck.Value, ":", 3)
		if len(parts) >= 2 {
			state, uid = parts[0], parts[1]
		}
		if len(parts) == 3 {
			ret = parts[2]
		}
	}
	back := func(msg string) {
		dest := "/my/connections?msg=" + msg
		if ret != "" {
			dest += "&" + ret
		}
		http.Redirect(w, r, dest, http.StatusFound)
	}
	if state == "" || uid == "" || q.Get("state") != state {
		http.Redirect(w, r, "/my/connections?msg=state", http.StatusFound)
		return
	}
	if tok := auth.FromContext(r.Context()); tok != nil && tok.UserID != "" && tok.UserID != uid {
		back("state")
		return
	}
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
