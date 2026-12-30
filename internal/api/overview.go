package api

import (
	"net/http"
	"time"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/overview"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// overviewGet is the front page's overview as data, for the caller's own
// user. Reading it is not a visit: the page's "since you last looked" stays.
func (h *Handler) overviewGet(w http.ResponseWriter, r *http.Request) {
	ctx, since := httpCtx(r), time.Now().Add(-24*time.Hour)
	if q := r.URL.Query().Get("since"); q != "" {
		d, err := time.ParseInLocation("2006-01-02", q, overview.Zone)
		if err != nil {
			writeError(w, http.StatusBadRequest, CodeBadRequest, "since must be YYYY-MM-DD", nil)
			return
		}
		since = d
	}
	var me *store.User
	if tok := auth.FromContext(ctx); tok != nil && tok.UserID != "" {
		u, err := h.Store.GetUser(ctx, tok.UserID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		me = u
	}
	o, err := overview.Build(ctx, h.Store, me, since)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	for _, l := range o.Lines {
		l.P.Tasks = nil // each is at /v1/work/projects/<id>
	}
	writeJSON(w, http.StatusOK, o)
}
