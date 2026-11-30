package dashboard

// /activity — the organisation's repository activity, written by the
// chronicler (shown as セバスチャン on Slack): one overall summary per
// day (org_daily), one per active repository per day (repo_daily), and
// a monthly report (org_monthly). They are librarian_meta, so the human
// default views hide them; this is their reading lane, the same way
// /journal is for the daily journal.

import (
	"net/http"
	"strings"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// activityTabs are the /activity views: query value → metadata.kind.
var activityTabs = []struct{ Key, Kind, Label string }{
	{"daily", "org_daily", "日ごとの全体"},
	{"repo", "repo_daily", "リポジトリ別"},
	{"monthly", "org_monthly", "月次"},
}

func (h *Handler) activityPage(w http.ResponseWriter, r *http.Request) {
	tab := r.URL.Query().Get("view")
	kind := activityTabs[0].Kind
	for _, t := range activityTabs {
		if t.Key == tab {
			kind = t.Kind
		}
	}
	if tab == "" {
		tab = activityTabs[0].Key
	}
	const pageSize = 30
	page := pageParam(r)
	f := store.EntryFilter{
		Type: "librarian_meta", MetaKind: kind,
		Limit: pageSize, Offset: (page - 1) * pageSize,
	}
	// ?q= narrows the per-repository list to repositories whose name
	// contains the text (repo dailies are titled "org/repo — date").
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q != "" {
		f.Query = q
	}
	entries, total, err := h.Store.ListEntries(r.Context(), f)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	pc := h.renderCtx(r)
	pc.Title = "omoikane — リポジトリの動き"
	pc.Entries = entries
	pc.ActivityTab = tab
	pc.ActivityQuery = q
	pc.Pagination = buildPagination(r, total, page, pageSize)
	h.render(w, "activity", pc)
}

// activityTabList exposes activityTabs to the template.
func activityTabList() []struct{ Key, Kind, Label string } { return activityTabs }

// activityTeaser is the first lines of the chronicler's narrative
// ("## 動向 / What happened" for dailies; the first prose paragraph for
// the monthly), not the leading metrics table. Falls back to teaser.
func activityTeaser(body string, n int) string {
	if i := strings.Index(body, "## 動向"); i >= 0 {
		rest := body[i:]
		if nl := strings.Index(rest, "\n"); nl >= 0 {
			rest = rest[nl+1:]
		}
		if j := strings.Index(rest, "\n## "); j >= 0 {
			rest = rest[:j]
		}
		return teaser(rest, n)
	}
	for _, para := range strings.Split(body, "\n\n") {
		p := strings.TrimSpace(para)
		if p == "" || strings.HasPrefix(p, "#") || strings.HasPrefix(p, "|") || strings.HasPrefix(p, "!") {
			continue
		}
		return teaser(p, n)
	}
	return teaser(body, n)
}
