package dashboard

import (
	"context"
	"net/http"
	"time"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// ----------------------------------------------------------------------
// pageCtx — the single template data struct shared by every page — plus
// its per-request construction (renderCtx) and the display-language
// plumbing (resolveLang / langSwitch / persistLangCookie).
//
// pageCtx stays ONE struct on purpose: templates rely on flat field
// access ({{.Entries}}, {{.Me}}, …) across every page, so splitting it
// into per-page structs would break the shared layout/partial templates.
// ----------------------------------------------------------------------

type pageCtx struct {
	Title string
	Query string
	AsOf  string
	Token string
	Open  bool
	Lang  string // "ja" | "en" — display language for bilingual content

	// Ctx is the request context, carrying the viewer's space
	// visibility. Templates thread it into store-touching funcs
	// (renderContent) so render-time lookups stay inside the view.
	Ctx context.Context

	Projects []*store.Project
	Project  *store.Project
	Entries  []*store.Entry
	Entry    *store.Entry
	History  []*store.EntryHistory
	Results  []*store.SearchResult
	// EntryBriefs: titles/types of entries the entry page links to
	// (relations, backlinks), keyed by id.
	EntryBriefs map[string]store.EntryBrief
	// TalkPrefill is the /talk?q= question prefilled into the compose box.
	TalkPrefill string
	// /my/connections: the Google connection view and a one-shot
	// status message key (?msg=).
	Connection *ConnectionView
	Flash      string
	// /activity: the active tab and the repository-name filter.
	ActivityTab   string
	ActivityQuery string
	// HomeFindings: newest external findings (scout), listed apart from
	// the knowledge lane so their volume does not bury it.
	HomeFindings []*store.Entry
	// HomeActivity: the latest org-wide repository summary (org_daily).
	HomeActivity *store.Entry
	// Search page state (human view): total hits, whether the AND query
	// was widened to OR, the active type filter, whether librarian
	// records are included (?all=1), and how many librarian records the
	// default view hid (so the switch says what it would add).
	SearchTotal     int
	SearchWidened   bool
	SearchType      string
	SearchAll       bool
	SearchHiddenLib int

	// Phase 3
	Signals          *store.EntrySignals
	Cases            []*store.UsageCase
	Relations        []*store.Relation
	ReviewQueue      []*store.ReviewQueueRow
	Clusters         []*store.IncidentCluster
	Cluster          *store.IncidentCluster
	ClusterMembers   []*store.IncidentClusterMember
	Situations       []*store.Situation
	Situation        *store.Situation
	SituationEntries []*store.SituationEntry

	// Phase 4
	Backlinks      []*store.Relation
	BrowseRoots    []*store.HierarchyNode
	BrowseNode     *store.HierarchyNode
	BrowseChildren []*store.HierarchyNode
	BrowseEntries  []*store.Entry
	IndexBuckets   []*store.IndexBucket
	GroupBy        string

	// Reverse-lookup page (/lookup) — symptom/trigger → entries
	LookupMode   string // "symptom" | "trigger"
	LookupDomain string
	LookupRows   []lookupRow
	UseCaseList  []*store.UseCaseSummary // new browse list — UseCase-first

	// Entry page — author user (resolved from created_by)
	EntryAuthor *store.User

	// Entry page — this entry's reverse-lookup index (symptom/trigger → here)
	EntrySymptoms    []string
	EntryTriggers    []store.IndexedTrigger
	EntryUseCases    []*store.EntryUseCase   // UseCases this entry belongs to
	Comments         []*store.EntryComment   // review/discussion thread on the entry
	UseCase          *store.UseCase          // for /use_cases/{ref} detail page
	UseCaseParent    *store.UseCase          // for breadcrumb on detail page
	UseCaseChildren  []*store.UseCaseSummary // for tree drilldown on detail page
	EntrySummaries   map[string]*store.Entry // entry_id → cataloger summary (if any)
	UseCaseSynthesis *store.Entry            // cross-entry common insight (if any)

	// Phase 5 — chat
	ChatThreads      []*store.ChatThread
	ChatThread       *store.ChatThread
	ChatMessages     []*store.ChatMessage
	ChatHasEarlier   bool                 // /talk: older messages exist above the rendered window (#45)
	TalkThreads      []*store.ChatThread  // /talk: the signed-in user's responder-chat threads
	TalkAgent        *store.User          // /talk: the default answering agent (avatar + display name)
	TalkLibrarian    *store.UserLibrarian // /talk: thread owner's personal librarian; nil → default responder (#73)
	NavLibrarian     *store.UserLibrarian // header nav: viewer's own librarian (name+icon); nil → default responder
	Bookmarked       bool                 // entry page: current user starred this entry
	LatestJournal    *store.Entry         // home: newest daily journal (teaser)
	JournalTeaser    string               // home: its first lines, markdown stripped
	Bookmarks        []*store.Bookmark    // /bookmarks: the current user's shortlist
	Directives       []*store.Directive   // /directives: operator watch-topics for scout
	ChatStatusFilter string               // "OPEN" default, "CLOSED", or "" (= all). Used by chat_threads.html to render the filter UI.

	// Phase A — login page
	GoogleEnabled bool
	Next          string
	LoginError    string

	// Claim page
	ClaimCode      string
	ClaimAgent     *store.User
	ClaimExpiresAt *time.Time
	ClaimedAt      *time.Time
	ClaimedByMe    bool
	ClaimError     string

	// Agents page
	Me              *store.User
	NewInviteCode   string
	NewInviteNote   string
	AgentsPageError string
	AgentsLastUsed  map[string]*time.Time // agent id -> last API call
	Invitations     []*store.AgentInvitation
	MyAgents        []*store.User
	MyLibrarians    []*store.User // agents that are part of the system
	BaseURL         string

	// Profile page (/u/{id}) — public view of any user or agent
	Profile         *store.User
	ProfileParent   *store.User   // human owner if Profile is an agent
	ProfileChildren []*store.User // agents parented to this profile (if it's a human)
	ProfileError    string
	IsSelfProfile   bool // viewer is the same as profile target → show edit form

	// Members page (/members) — admin-only directory + invite management
	MembersList       []*store.User
	MemberInvitations []*store.MemberInvitation
	MembersPageError  string
	NewMemberCode     string                  // populated when ?new=<code> is set after issue
	ClaimInvitation   *store.MemberInvitation // for /members/claim/{code}
	ClaimInviter      *store.User

	// Admin spaces page (/admin/spaces) — nil on every other page.
	Admin *adminSpacesData

	// Personal librarian page (/my/librarian, issue #73).
	// LibrarianEnabled drives the header link on every page; the rest
	// only feed the settings page itself.
	LibrarianEnabled   bool                 // OPENCRAB_URL configured → feature on
	ConnectionsEnabled bool                 // per-user external connections configured (issue #166)
	MyLibrarian        *store.UserLibrarian // current row, nil if not set up yet
	LibrarianName      string               // form echo (current or submitted)
	LibrarianPersona   string               // form echo
	LibrarianIcon      string               // form echo (text icon)
	LibrarianSaved     bool                 // success banner after PRG
	LibrarianError     string               // error banner

	// Entries list page (/entries) — filterable index over all entries.
	// EntriesTotal lets the template show "showing N of M total" without
	// rendering the whole corpus. EntriesFilter echoes the active filter
	// back so the form preserves user input across navigation.
	EntriesTotal  int
	EntriesFilter store.EntryFilter
	Pagination    *pagination
	// QuickViews are the "Quick views:" links, built Go-side so the
	// {space, token} carry-over and active-view detection live in one place
	// (buildQuickViews) rather than being hand-repeated in the template.
	QuickViews []quickView
	// EntriesEmpty holds the empty-state guidance (filters-in-effect summary
	// + clear actions). Zero value = no filters named; only populated when
	// the list is empty.
	EntriesEmpty entriesEmpty

	// SpaceOptions feeds the /entries space select: the viewer's visible
	// spaces with display labels, nil when a select would be noise
	// (fewer than two visible spaces — nothing to switch between).
	SpaceOptions []spaceOption
	// EntrySpaceName labels the entry page's space badge ("" for
	// internal-space entries: internal is the unmarked default).
	EntrySpaceName string

	// Work is the /work pages' view (board, project, task).
	Work *workView
}

// spaceOption is one choice in the /entries space select.
type spaceOption struct {
	ID    string
	Label string
}

func (h *Handler) renderCtx(r *http.Request) pageCtx {
	pc := pageCtx{
		Open:               h.Open,
		Token:              r.URL.Query().Get("token"),
		Lang:               resolveLang(r),
		Ctx:                r.Context(),
		LibrarianEnabled:   h.Librarian != nil,
		ConnectionsEnabled: h.Connections != nil,
	}
	// Populate Me from the request auth context so every page can show
	// the signed-in user in the header. Falls through silently when
	// the request isn't authenticated.
	if tok := auth.FromContext(r.Context()); tok != nil && tok.UserID != "" {
		if u, err := h.Store.GetUser(r.Context(), tok.UserID); err == nil {
			pc.Me = u
		}
	}
	// Nav label: the viewer's own librarian names the header entry point
	// to /talk (#73 UX: "where do I chat with my librarian?" — same place,
	// now labelled so). This is DISPLAY, not dispatch: the name, persona
	// and icon already live in user_librarians, so showing them is a single
	// local PK read. It must not be gated on h.Librarian — that field is
	// the ability to PROVISION a librarian on the opencrab runtime, a
	// different capability. Gating display on it meant an unconfigured (or
	// temporarily removed) OPENCRAB_URL silently dropped the header back to
	// the default responder name even though the DB row was intact (#126).
	// Default responder name still shows when the user has no active row.
	if pc.Me != nil {
		if ul, err := h.Store.GetUserLibrarian(r.Context(), pc.Me.ID); err == nil && ul.Status == "active" && ul.Name != "" {
			pc.NavLibrarian = ul
		}
	}
	return pc
}

// resolveLang picks the display language from ?lang= (which also persists
// into a cookie so subsequent navigation keeps the choice), then the cookie,
// then defaults to Japanese.
func resolveLang(r *http.Request) string {
	if q := r.URL.Query().Get("lang"); q == "ja" || q == "en" {
		return q
	}
	if c, err := r.Cookie("lang"); err == nil && (c.Value == "ja" || c.Value == "en") {
		return c.Value
	}
	return "ja"
}

// langSwitch returns the language to switch TO from the current one.
func langSwitch(cur string) string {
	if cur == "ja" {
		return "en"
	}
	return "ja"
}

// persistLangCookie middleware: when a request arrives with ?lang=ja|en,
// write a cookie so subsequent navigation keeps the choice without having
// to re-thread ?lang= through every link. Idempotent — only writes when
// the query overrides.
func persistLangCookie(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("lang"); q == "ja" || q == "en" {
			http.SetCookie(w, &http.Cookie{
				Name:     "lang",
				Value:    q,
				Path:     "/",
				MaxAge:   60 * 60 * 24 * 365, // a year
				HttpOnly: false,              // readable by client JS if useful
				SameSite: http.SameSiteLaxMode,
			})
		}
		next.ServeHTTP(w, r)
	})
}
