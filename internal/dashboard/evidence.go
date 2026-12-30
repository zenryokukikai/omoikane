package dashboard

// What a page links to besides its own records: the entries its texts
// name, and the decision history.

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// ---- evidence ----------------------------------------------------------

var entryIDRE = regexp.MustCompile(`\b[TDXLIMFE]-[A-Z0-9]{6}\b`)

// relatedEntries are the visible entries named anywhere in the texts.
func (h *Handler) relatedEntries(ctx context.Context, texts ...string) ([]*store.Entry, error) {
	seen, out := map[string]bool{}, []*store.Entry{}
	for _, id := range entryIDRE.FindAllString(strings.Join(texts, "\n"), -1) {
		if seen[id] || len(seen) >= 50 {
			continue
		}
		seen[id] = true
		if ok, err := h.Store.EntriesExist(ctx, []string{id}); err != nil {
			return nil, err
		} else if !ok[id] {
			continue
		}
		e, err := h.Store.GetEntry(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// workDecisionsPage: /work-decisions — who decided what, and where the
// work stands since.
func (h *Handler) workDecisionsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := h.newWorkView(ctx)
	if err != nil {
		workFail(w, r, err)
		return
	}
	board, err := h.Store.ListWorkProjects(ctx)
	if err != nil {
		workFail(w, r, err)
		return
	}
	v.Active = board
	for _, p := range board {
		v.projectNames[p.ProjectID] = p.Name
	}
	v.Filter = r.URL.Query().Get("project")
	if v.Decided, err = h.Store.ListWorkDecided(ctx, v.Filter); err != nil {
		workFail(w, r, err)
		return
	}
	v.Tab = "decisions"
	h.renderWork(w, r, "work_decisions", "決めたこと", v)
}
