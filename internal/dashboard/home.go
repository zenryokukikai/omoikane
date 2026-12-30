package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/zenryokukikai/omoikane/internal/overview"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// ----------------------------------------------------------------------
// Front page (/) and the daily-journal reading index (/journal), plus
// the metaKind helper both use to spot summarizer journals.
// ----------------------------------------------------------------------

func (h *Handler) home(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ps, err := h.Store.ListProjects(ctx)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	const pageSize = 8 // front page shows a short "what's new" list; the full browser is /entries
	page := pageParam(r)
	// Fresh knowledge for people: librarian work records excluded (they
	// are most of the write volume — see human_view.go).
	// Two lanes: knowledge people wrote (traps, lessons, …) and external
	// findings — scout posts far more of the latter, which would
	// otherwise fill the whole list.
	entries, total, err := h.Store.ListEntries(ctx, store.EntryFilter{
		ExcludeTypes: append(append([]string{}, librarianTypes...), "external_finding"),
		Limit:        pageSize, Offset: (page - 1) * pageSize,
	})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// Top-level categories (UseCase tree roots) for the home overview.
	// One row per META + standalone leaf. Drill into /use_cases/{slug}.
	// Errors are non-fatal — home shouldn't 500 because UseCases failed.
	cats, _, cErr := h.Store.ListUseCases(ctx, store.UseCaseFilter{Level: "top"}, 50, 0)
	pc := h.renderCtx(r)
	pc.Title = "omoikane — home"
	// Today's journal teaser — the single most valuable thing on the
	// front page for a human (issue #21). Non-fatal on error.
	if js, _, jErr := h.Store.ListEntries(ctx, store.EntryFilter{
		Type: "librarian_meta", MetaKind: "daily_journal", Status: "ACTIVE", Limit: 1,
	}); jErr == nil && len(js) > 0 {
		pc.LatestJournal = js[0]
		pc.JournalTeaser = teaser(js[0].Body, 180)
	}
	// Latest org-wide repository summary (chronicler) — the "what did
	// the team do yesterday" read, next to the journal.
	if as, _, aErr := h.Store.ListEntries(ctx, store.EntryFilter{
		Type: "librarian_meta", MetaKind: "org_daily", Limit: 1,
	}); aErr == nil && len(as) > 0 {
		pc.HomeActivity = as[0]
	}
	if fs, _, fErr := h.Store.ListEntries(ctx, store.EntryFilter{Type: "external_finding", Limit: 5}); fErr == nil {
		pc.HomeFindings = fs
	}
	pc.Projects = ps
	pc.Entries = entries
	if cErr == nil {
		pc.UseCaseList = cats
	}
	pc.Pagination = buildPagination(r, total, page, pageSize)
	if pc.Work, err = h.overviewView(ctx, pc.Me, pc.Token); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.render(w, "home", pc)
}

// overviewView is the overview as the front page shows it. Loading the
// page is a visit: the next one lists what changed after it.
func (h *Handler) overviewView(ctx context.Context, me *store.User, token string) (*workView, error) {
	activity := "/activity"
	if token != "" {
		activity += "?token=" + url.QueryEscape(token)
	}
	v, err := h.newWorkView(ctx)
	if err != nil {
		return nil, err
	}
	since := time.Now().Add(-24 * time.Hour)
	if me != nil {
		if since, err = h.Store.VisitOverview(ctx, me.ID, time.Now()); err != nil {
			return nil, err
		}
	}
	if v.Over, err = overview.Build(ctx, h.Store, me, since); err != nil {
		return nil, err
	}
	v.projectNames = v.Over.Names
	v.Stuck = overview.GroupStuck(v.Over.Stuck)
	v.Stats = newWorkStats(v, v.Over.Tasks, v.Over.Reports, workStatsFilter{token: token})
	v.Stats.addWeek(v.Over.Week, activity)
	return v, nil
}

// projectBar is the progress bar of one project.
func projectBar(p *store.WorkProject) workBar {
	if bars := workBars(p.Tasks, func(*store.WorkTask) (string, string) { return "", "" }); len(bars) > 0 {
		return bars[0]
	}
	return workBar{}
}

// journalList shows the daily journals (summarizer's morning digests),
// newest first — the human-facing reading index. Journals are
// librarian_meta entries with metadata.kind=daily_journal, posted ACTIVE.
func (h *Handler) journalList(w http.ResponseWriter, r *http.Request) {
	// Narrowed in SQL (metadata.kind) — the old path read the newest 200
	// librarian_meta rows and filtered in memory, which on a busy corpus
	// held only the last day or two of journals.
	const pageSize = 30
	page := pageParam(r)
	journals, total, err := h.Store.ListEntries(r.Context(), store.EntryFilter{
		Type: "librarian_meta", MetaKind: "daily_journal", Status: "ACTIVE",
		Limit: pageSize, Offset: (page - 1) * pageSize,
	})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	pc := h.renderCtx(r)
	pc.Title = "omoikane — journal"
	pc.Entries = journals
	pc.Pagination = buildPagination(r, total, page, pageSize)
	h.render(w, "journal", pc)
}

// metaKind extracts metadata.kind from an entry's raw JSON metadata,
// returning "" when absent or unparseable.
func metaKind(e *store.Entry) string {
	if len(e.Metadata) == 0 {
		return ""
	}
	var m struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(e.Metadata, &m); err != nil {
		return ""
	}
	return m.Kind
}
