package dashboard

import (
	"net/http"
	"strings"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// ----------------------------------------------------------------------
// /agents — human-facing "my agents + my invites" page
//
// This is one of the few WRITE surfaces the dashboard exposes (the
// other is chat posting). It's here rather than read-only because the
// human-issued invitation is exactly the gate that prevents
// unsolicited agent registration; making it discoverable in a browser
// shortens the path from "I want my agent to participate" to "here's
// a code". curl-only would force the human to look up an admin token
// each time, which defeats the OAuth login.
// ----------------------------------------------------------------------

func (h *Handler) agentsPage(w http.ResponseWriter, r *http.Request) {
	tok := auth.FromContext(r.Context())
	if tok == nil || tok.UserID == "" {
		// Bounce to login with a next= back to this page.
		next := r.URL.Path
		http.Redirect(w, r, "/login?next="+next, http.StatusFound)
		return
	}
	h.renderAgentsPage(w, r, tok.UserID, nil, "")
}

// agentsIssue handles the "Issue a new invitation" form submission.
// On success, re-renders the agents page with the new code highlighted
// inline (no redirect, so the code doesn't end up in browser history).
func (h *Handler) agentsIssue(w http.ResponseWriter, r *http.Request) {
	tok := auth.FromContext(r.Context())
	if tok == nil || tok.UserID == "" {
		http.Redirect(w, r, "/login?next=/agents", http.StatusFound)
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderAgentsPage(w, r, tok.UserID, nil, "送られた内容を読めませんでした: "+err.Error())
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	// Ordinary agents only. Librarians are part of the system itself;
	// their invitations come from POST /v1/admin/agent-invites.
	inv, err := h.Store.CreateAgentInvitation(r.Context(), tok.UserID, note, "")
	if err != nil {
		h.renderAgentsPage(w, r, tok.UserID, nil, "招待を作れませんでした: "+err.Error())
		return
	}
	h.renderAgentsPage(w, r, tok.UserID, inv, "")
}

// renderAgentsPage is the shared body used by both GET /agents and the
// POST form result. `issued` is non-nil exactly after a successful
// issue and gets called out at the top of the page.
func (h *Handler) renderAgentsPage(w http.ResponseWriter, r *http.Request, userID string, issued *store.AgentInvitation, errMsg string) {
	invites, err := h.Store.ListAgentInvitations(r.Context(), userID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	agents, err := h.Store.ListAgentsForHuman(r.Context(), userID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	used, err := h.Store.TokensLastUsed(r.Context(), userID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	me, err := h.Store.GetUser(r.Context(), userID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	pc := h.renderCtx(r)
	pc.Title = "omoikane — エージェント"
	pc.Me = me
	if issued != nil {
		pc.NewInviteCode, pc.NewInviteNote = issued.Code, issued.Note
	}
	pc.AgentsLastUsed = used
	pc.AgentsPageError = errMsg
	pc.Invitations = invites
	for _, a := range agents {
		if a.LibrarianRole != "" {
			pc.MyLibrarians = append(pc.MyLibrarians, a)
		} else {
			pc.MyAgents = append(pc.MyAgents, a)
		}
	}
	pc.BaseURL = publicBase(r)
	h.render(w, "agents", pc)
}
