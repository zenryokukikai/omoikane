package dashboard

// Human-facing view helpers: which entries a person browsing or
// searching sees by default, and how an entry's type is labelled.
//
// Most of the corpus (about 85% on the 2026-11 production DB) is
// librarian work records — relation proposals, curator resolutions,
// cataloger summaries, repo dailies — typed librarian_meta. They are
// machine-to-machine bookkeeping: shown to a person they bury the
// traps and lessons the person came for. The human screens therefore
// exclude them by default and offer an explicit "include librarian
// records" switch. Agents (API, MCP, skill.md) are untouched.
//
// The daily journal is librarian_meta too, but it is written FOR
// humans; it has its own lane (/journal, the home teaser) instead of
// being mixed into search results.

import (
	"net/http"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// librarianTypes are the entry types hidden from human default views.
var librarianTypes = []string{"librarian_meta"}

// humanExcludeTypes returns the types to exclude for a human view:
// librarianTypes unless the request opts in with ?all=1.
func humanExcludeTypes(r *http.Request) []string {
	if includeLibrarian(r) {
		return nil
	}
	return librarianTypes
}

// includeLibrarian reports the ?all=1 opt-in.
func includeLibrarian(r *http.Request) bool {
	return r.URL.Query().Get("all") == "1"
}

// searchTypes are the type tabs on the search page, in reading order.
// librarian_meta is deliberately absent (reach it with ?all=1).
func searchTypes() []string {
	return []string{"trap", "lesson", "decision", "design", "incident", "external_finding", "note"}
}

// typeLabel is the human label of an entry type ("⚠️ 罠"). Unknown
// types fall back to the raw type name so nothing is ever hidden.
func typeLabel(t, lang string) string {
	type pair struct{ ja, en string }
	labels := map[string]pair{
		"trap":             {"⚠️ 罠", "⚠️ Trap"},
		"lesson":           {"💡 教訓", "💡 Lesson"},
		"decision":         {"📋 決定", "📋 Decision"},
		"design":           {"🏗️ 設計", "🏗️ Design"},
		"incident":         {"🚨 障害", "🚨 Incident"},
		"note":             {"📝 メモ", "📝 Note"},
		"external_finding": {"🛰️ 外部の話題", "🛰️ External"},
		"librarian_meta":   {"🗂️ 司書の記録", "🗂️ Librarian record"},
	}
	if p, ok := labels[t]; ok {
		if lang == "en" {
			return p.en
		}
		return p.ja
	}
	return t
}

// entryTypeLabel is typeLabel for an entry, naming the kind of
// librarian record when there is one (the journal reads as a journal).
func entryTypeLabel(e *store.Entry, lang string) string {
	if e == nil {
		return ""
	}
	if e.Type == "librarian_meta" && metaKind(e) == "daily_journal" {
		if lang == "en" {
			return "📖 Journal"
		}
		return "📖 日誌"
	}
	return typeLabel(e.Type, lang)
}

// relLabel is the human label of a relation type.
func relLabel(rel, lang string) string {
	type pair struct{ ja, en string }
	labels := map[string]pair{
		"duplicate_of":   {"同じ内容", "Same as"},
		"conflicts_with": {"食い違い", "Conflicts with"},
		"depends_on":     {"前提", "Depends on"},
		"see_also":       {"参考", "See also"},
		"related":        {"関連", "Related"},
		"supersedes":     {"置き換え", "Supersedes"},
		"resolved_by":    {"解決策", "Resolved by"},
	}
	if p, ok := labels[rel]; ok {
		if lang == "en" {
			return p.en
		}
		return p.ja
	}
	return rel
}
