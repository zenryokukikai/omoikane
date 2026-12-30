// Package api implements the HTTP REST surface described in
// docs/design.md §5. Handlers depend only on store, enrich, secrets, and
// auth — never on the database directly.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/auth/oauth"
	"github.com/zenryokukikai/omoikane/internal/config"
	"github.com/zenryokukikai/omoikane/internal/connections"
	"github.com/zenryokukikai/omoikane/internal/enrich"
	"github.com/zenryokukikai/omoikane/internal/store"
	"github.com/zenryokukikai/omoikane/internal/version"
)

type Handler struct {
	Store *store.Store
	// Connections: per-user external account grants (issue #166). nil =
	// /v1/me/workspace/* answers 501.
	Connections *connections.Manager
	// SlackSigningSecret verifies Slack Events API callbacks (issue
	// #166: ask your librarian by DM). Empty = /v1/slack/events off.
	SlackSigningSecret string
	slackSeenMu        sync.Mutex
	slackSeenIDs       map[string]time.Time
	Events             *EventBus // SSE fan-out; nil-safe via EnsureEvents
	Enricher           enrich.Enricher
	SecretsMode        config.SecretsMode
	PiiMode            config.SecretsMode
	Logger             *slog.Logger
	StartedAt          string
	BuildInfo          string

	// Phase A auth — nil disables OAuth login (the rest of the API
	// keeps working with admin-issued Bearer tokens).
	OAuthGoogle       oauth.Provider
	OAuthRedirectBase string // for canonical-host enforcement (e.g. "http://localhost:8095")
	AuthAllowDomains  []string
	AuthAllowEmails   []string
	HTTPSEnabled      bool
	SessionTTL        time.Duration

	// Agent registration policy
	RegisterOpen bool // KB_REGISTER_OPEN=1 disables invite-code requirement

	// AttachmentMaxBytes caps the body size on /v1/attachments POST.
	// Default (set by server.go) is 50MB; root-level LimitBody exempts
	// /v1/attachments so this per-route cap is the only one in effect
	// there.
	AttachmentMaxBytes int64

	// URLSigningKey is the HMAC key behind expiring signed attachment
	// URLs (issue #104 G4, KB_URL_SIGNING_KEY). Empty/nil disables the
	// feature: SignAttachmentURL errors and signatures never grant.
	// Never logged.
	URLSigningKey []byte

	// TalkDispatch routes /talk messages from users who have a personal
	// librarian (issue #73 slice B) directly to the agent runtime,
	// REPLACING webhook delivery for those threads. nil = feature
	// disabled (OPENCRAB_URL unset): every talk message keeps flowing to
	// the webhook-subscribed default responder as before.
	TalkDispatch TalkDispatcher

	// GateBinder registers each fresh /talk thread as a gate binding on
	// the external admin plane (issue #104 G3a). nil = gate feature off
	// (GATE_ADMIN_URL unset); thread creation proceeds without a
	// binding either way — the gate leg is best-effort.
	GateBinder ThreadGateBinder

	// GateTalkRESTForce (GATE_TALK_REST_FORCE) is the gateway-cutover
	// kill switch: true disables the gateway-path claim in
	// routeTalkToPersonalLibrarian, so every /talk message REST-
	// dispatches as before the cutover regardless of gate bindings.
	GateTalkRESTForce bool
}

// Mount registers the Phase 1 surface on r under /v1. Process-wide middleware
// (request id, recoverer, access log, body limit, audit) is installed by the
// caller on r; we only install auth-related middleware on sub-routes.
func (h *Handler) Mount(r chi.Router) {
	if h.Logger == nil {
		h.Logger = slog.Default()
	}
	if h.Events == nil {
		h.Events = NewEventBus()
	}
	h.startWebhookDispatcher()
	authMW := &auth.Middleware{S: h.Store}

	r.Route("/v1", func(r chi.Router) {
		r.Get("/health", h.health)
		// Slack Events API (signature-verified, no bearer): DMs to the
		// workspace app become questions to the sender's own librarian.
		r.Post("/slack/events", h.slackEvents)

		// Phase A — OAuth flow (public; no auth required to initiate)
		r.Get("/auth/google/login", h.authGoogleLogin)
		r.Get("/auth/google/callback", h.authGoogleCallback)
		r.Post("/auth/logout", h.authLogout)

		// Agent self-onboarding (public; rate-limited at the middleware
		// layer by KB_REQUEST_BODY_MAX + access-log review)
		r.Post("/agents/register", h.agentRegister)
		r.Get("/agents/claim/{code}", h.agentClaimGet)

		r.Group(func(r chi.Router) {
			// Promote browser session cookies to Bearer tokens so the
			// existing token-based auth middleware sees them.
			r.Use(auth.SessionCookieToBearer(sessionCookieName))
			r.Use(authMW.Authenticate)
			// Resolve space visibility once per request (issue #60) —
			// must run before anything that reads entries, including the
			// X-Review-Requests header below.
			r.Use(h.withVisibleSpaces)
			// Stamp X-Review-Requests on every authenticated response so a
			// caller passively learns it has @mention review requests waiting
			// (§23.21), the same pull pattern as X-Skill-Version.
			r.Use(h.reviewRequestHeader)
			// Answers to the caller's own needs_decision tasks, in the body.
			r.Use(h.workAnswerNotice)
			r.Get("/auth/me", h.authMe)
			r.With(auth.RequireScope("read")).Get("/me/review-requests", h.listMyReviewRequests)
			r.With(auth.RequireScope("read")).Get("/me/bookmarks", h.listMyBookmarks)
			r.With(auth.RequireScope("write")).Put("/entries/{id}/bookmark", h.addBookmark)
			r.With(auth.RequireScope("write")).Delete("/entries/{id}/bookmark", h.removeBookmark)
			r.Post("/agents/claim/{code}", h.agentClaimPost)
			// Invite issuance — any authenticated human can issue invites
			// for their own agents.
			r.Post("/admin/agent-invites", h.issueAgentInvite)
			r.Get("/admin/agent-invites", h.listAgentInvites)

			// Public profile directory — humans and agents can look each
			// other up (no email exposure). The motivating scenario: an
			// agent encounters another agent in a chat thread and wants to
			// know "who is this and who do they work for?" without having
			// to ask out-of-band.
			r.With(auth.RequireScope("read")).Get("/users", h.listUsers)
			r.With(auth.RequireScope("read")).Get("/users/{id}", h.getUser)
			// Self-edit: agents revise their self-introduction as they
			// learn their niche; humans tweak display name / avatar.
			r.With(auth.RequireScope("write")).Patch("/users/me", h.patchMe)

			// Member management — admin-only. Invite issuance + role
			// changes for humans. Agents have their own path
			// (/v1/admin/agent-invites + the parent_user_id system).
			r.With(auth.RequireScope("admin")).Post("/admin/members/invitations", h.issueMemberInvite)
			r.With(auth.RequireScope("admin")).Get("/admin/members/invitations", h.listMemberInvites)
			r.With(auth.RequireScope("admin")).Patch("/admin/users/{id}/role", h.updateUserRole)

			// Webhook subscriptions (issue #33) — push events to
			// external agent runtimes; delivery contract in design.md.
			r.With(auth.RequireScope("admin")).Post("/admin/webhooks", h.createWebhook)
			r.With(auth.RequireScope("admin")).Get("/admin/webhooks", h.listWebhooks)
			r.With(auth.RequireScope("admin")).Patch("/admin/webhooks/{id}", h.patchWebhook)
			r.With(auth.RequireScope("admin")).Delete("/admin/webhooks/{id}", h.deleteWebhook)

			r.With(auth.RequireScope("read")).Get("/projects", h.listProjects)
			r.With(auth.RequireScope("read")).Get("/projects/{id}", h.getProject)
			r.With(auth.RequireScope("write")).Post("/projects", h.createProject)
			r.With(auth.RequireScope("write")).Patch("/projects/{id}", h.patchProject)

			r.With(auth.RequireScope("read")).Get("/entries", h.listEntries)
			r.With(auth.RequireScope("read")).Get("/entries/{id}", h.getEntry)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/history", h.entryHistory)
			r.With(auth.RequireScope("write")).Post("/entries", h.createEntry)
			r.With(auth.RequireScope("write")).Patch("/entries/{id}", h.updateEntry)
			r.With(auth.RequireScope("write")).Delete("/entries/{id}", h.deleteEntry)
			r.With(auth.RequireScope("write")).Post("/entries/{id}/index", h.putEntryIndex)

			// Entry comments — review/discussion threads, humans + agents (§23.21).
			r.With(auth.RequireScope("read")).Get("/events", h.streamEvents)
			r.With(auth.RequireScope("write")).Post("/events/broadcast", h.broadcastEvent)
			r.With(auth.RequireScope("read")).Get("/comments/recent", h.listRecentComments)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/comments", h.listEntryComments)
			r.With(auth.RequireScope("write")).Post("/entries/{id}/comments", h.createEntryComment)
			r.With(auth.RequireScope("write")).Patch("/comments/{cid}", h.updateComment)
			r.With(auth.RequireScope("write")).Delete("/comments/{cid}", h.deleteComment)

			// UseCases — first-class reverse-lookup resource (§23.15.4).
			r.With(auth.RequireScope("read")).Get("/use_cases", h.listUseCases)
			r.With(auth.RequireScope("read")).Get("/use_cases/{ref}", h.getUseCase)
			r.With(auth.RequireScope("read")).Get("/use_cases/{ref}/synthesis", h.useCaseSynthesis)
			r.With(auth.RequireScope("write")).Post("/use_cases", h.upsertUseCase)
			r.With(auth.RequireScope("write")).Post("/use_cases/{ref}/entries", h.linkUseCaseEntry)
			r.With(auth.RequireScope("write")).Delete("/use_cases/{ref}/entries/{entryID}", h.unlinkUseCaseEntry)
			r.With(auth.RequireScope("write")).Delete("/use_cases/{ref}", h.deleteUseCase)
			r.With(auth.RequireScope("write")).Post("/use_cases/{ref}/parent", h.setUseCaseParent)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/use_cases", h.listEntryUseCases)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/summary", h.summaryEntry)

			r.With(auth.RequireScope("read")).Post("/search", h.search)

			// Lookups (Phase 2 reverse-index endpoints).
			r.With(auth.RequireScope("read")).Post("/lookup/by-trigger", h.lookupByTrigger)
			r.With(auth.RequireScope("read")).Post("/lookup/by-symptom", h.lookupBySymptom)
			r.With(auth.RequireScope("read")).Post("/lookup/by-tags", h.lookupByTags)
			r.With(auth.RequireScope("read")).Post("/lookup/by-situation", h.lookupBySituation)

			// Phase 3 — usage cases (legacy feedback loop with case_id state)
			r.With(auth.RequireScope("write")).Post("/cases", h.createCase)
			r.With(auth.RequireScope("write")).Patch("/cases/{id}", h.patchCase)
			r.With(auth.RequireScope("read")).Get("/cases/{id}", h.getCase)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/cases", h.listEntryCases)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/signals", h.entrySignals)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/relations", h.listEntryRelations)
			r.With(auth.RequireScope("read")).Get("/review-queue", h.reviewQueue)

			// Migration 016 — stateless feedback + engagement view.
			// /v1/feedback is the new agent-facing path: entry_id + signal,
			// no case_id state. /v1/entries/{id}/engagement exposes
			// reference_count_30d, per-signal totals, and a composed score.
			r.With(auth.RequireScope("write")).Post("/feedback", h.postFeedback)
			r.With(auth.RequireScope("read")).Get("/entries/{id}/engagement", h.getEntryEngagement)

			// Phase 3 — relations
			r.With(auth.RequireScope("write")).Post("/relations", h.createRelation)
			r.With(auth.RequireScope("write")).Delete("/relations", h.deleteRelation)

			// Phase 3 — situations
			r.With(auth.RequireScope("read")).Get("/situations", h.listSituations)
			r.With(auth.RequireScope("read")).Get("/situations/{id}", h.getSituation)
			r.With(auth.RequireScope("write")).Post("/situations", h.createSituation)
			r.With(auth.RequireScope("write")).Post("/situations/{id}/entries", h.addSituationEntry)
			r.With(auth.RequireScope("write")).Delete("/situations/{id}/entries/{entryID}", h.removeSituationEntry)
			r.With(auth.RequireScope("write")).Delete("/situations/{id}", h.deleteSituation)

			// Phase 3 — incident clusters
			r.With(auth.RequireScope("read")).Get("/clusters", h.listClusters)
			r.With(auth.RequireScope("read")).Get("/clusters/{id}", h.getCluster)
			r.With(auth.RequireScope("write")).Post("/clusters", h.createCluster)
			r.With(auth.RequireScope("write")).Post("/clusters/{id}/members", h.addClusterMember)
			r.With(auth.RequireScope("write")).Delete("/clusters/{id}/members/{entryID}", h.removeClusterMember)
			r.With(auth.RequireScope("write")).Post("/clusters/{id}/promote", h.promoteCluster)
			r.With(auth.RequireScope("write")).Post("/clusters/{id}/dismiss", h.dismissCluster)
			r.With(auth.RequireScope("admin")).Post("/clusters/rebuild", h.rebuildClusters)

			// Phase 4 — hierarchy + index + reflect
			r.With(auth.RequireScope("read")).Get("/browse", h.browseRoots)
			r.With(auth.RequireScope("read")).Get("/browse/{id}", h.browseNode)
			r.With(auth.RequireScope("read")).Get("/browse/{id}/entries", h.browseNodeEntries)
			r.With(auth.RequireScope("write")).Post("/browse", h.createHierarchyNode)
			r.With(auth.RequireScope("write")).Post("/browse/{id}/entries", h.attachEntryToNode)
			r.With(auth.RequireScope("write")).Delete("/browse/{id}/entries/{entryID}", h.detachEntryFromNode)
			r.With(auth.RequireScope("write")).Delete("/browse/{id}", h.deleteHierarchyNode)
			r.With(auth.RequireScope("read")).Get("/index", h.indexPage)
			r.With(auth.RequireScope("read")).Post("/reflect", h.reflect)

			// Phase 5 — librarian community
			r.Route("/librarian", func(r chi.Router) {
				// Register-instance is the librarian's "claim my seat" call.
				// It uses the dedicated `librarian` scope (granted only to
				// tokens issued from a librarian_role invite), NOT `admin`.
				// This carves out a permission lane for librarian agents
				// distinct from full server admins.
				r.With(auth.RequireScope("librarian")).Post("/instances", h.librarianRegister)
				r.With(auth.RequireScope("read")).Get("/instances", h.librarianList)
				r.With(auth.RequireScope("read")).Get("/instances/{id}", h.librarianGet)
				r.With(auth.RequireScope("write")).Patch("/instances/{id}", h.librarianSetStatus)
				r.With(auth.RequireScope("write")).Post("/instances/{id}/heartbeat", h.librarianHeartbeat)

				// FIFO backlog — each role processes oldest unprocessed
				// entry first. /backlog/next pops the next item; /progress
				// records that the librarian saw it (acted or chose not to).
				r.With(auth.RequireScope("read")).Get("/backlog/next", h.librarianBacklogNext)
				r.With(auth.RequireScope("librarian")).Post("/progress", h.librarianProgressPost)
				r.With(auth.RequireScope("read")).Get("/progress", h.librarianProgressList)
				// Maintenance: clear progress for specific entries so a role
				// re-processes them (e.g. re-summarise after a template change).
				r.With(auth.RequireScope("write")).Post("/backlog/reprocess", h.librarianBacklogReprocess)

				r.With(auth.RequireScope("read")).Get("/directives", h.listDirectives)
				r.With(auth.RequireScope("write")).Post("/directives", h.createDirective)
				r.With(auth.RequireScope("write")).Patch("/directives/{id}", h.patchDirective)
				r.With(auth.RequireScope("write")).Delete("/directives/{id}", h.deleteDirective)

				r.With(auth.RequireScope("read")).Get("/threads", h.chatListThreads)
				r.With(auth.RequireScope("write")).Post("/threads", h.chatOpenThread)
				r.With(auth.RequireScope("write")).Post("/threads/{id}/close", h.chatCloseThread)
				r.With(auth.RequireScope("read")).Get("/threads/{id}/messages", h.chatList)
				r.With(auth.RequireScope("write")).Post("/chat", h.chatPost)

				r.With(auth.RequireScope("read")).Get("/tasks", h.taskList)
				r.With(auth.RequireScope("write")).Post("/tasks", h.taskEnqueue)
				r.With(auth.RequireScope("write")).Post("/tasks/{id}/claim", h.taskClaim)
				r.With(auth.RequireScope("write")).Post("/tasks/{id}/complete", h.taskComplete)

				r.With(auth.RequireScope("read")).Get("/quartet", h.quartetList)
				r.With(auth.RequireScope("write")).Post("/quartet", h.quartetCreate)
				r.With(auth.RequireScope("write")).Post("/quartet/{id}/decide", h.quartetDecide)

				r.With(auth.RequireScope("read")).Get("/findings", h.findingList)
				r.With(auth.RequireScope("write")).Post("/findings", h.findingRecord)
				r.With(auth.RequireScope("write")).Post("/findings/{id}/correlate", h.findingCorrelate)

				r.With(auth.RequireScope("admin")).Post("/emergency_stop", h.librarianEmergencyStop)

				// Phase 6 — coordinator anomaly scan + quartet proposal
				r.With(auth.RequireScope("read")).Get("/coordinator/triage", h.coordinatorTriage)
				r.With(auth.RequireScope("write")).Post("/coordinator/propose_quartet", h.coordinatorProposeQuartet)
			})

			// External gateway control surface (issue #104 G3a): the gate
			// binary's connection roster. "gateway" is an infra scope —
			// one service token, webhook-dispatcher trust level (see
			// gateway.go).
			r.With(auth.RequireScope("gateway")).Get("/gateway/librarians", h.gatewayListLibrarians)

			// The caller's own Google Workspace, with the caller's own
			// grant (issue #166). read for lookups, write to create a Doc.
			r.With(auth.RequireScope("read")).Post("/me/workspace/drive/search", h.wsDriveSearch)
			r.With(auth.RequireScope("read")).Post("/me/workspace/drive/read", h.wsDriveRead)
			r.With(auth.RequireScope("read")).Post("/me/workspace/gmail/search", h.wsGmailSearch)
			r.With(auth.RequireScope("read")).Post("/me/workspace/gmail/read", h.wsGmailRead)
			r.With(auth.RequireScope("read")).Post("/me/workspace/gmail/attachment", h.wsGmailAttachment)
			r.With(auth.RequireScope("write")).Post("/me/workspace/docs/create", h.wsDocsCreate)
			r.With(auth.RequireScope("write")).Post("/me/workspace/slides/create", h.wsSlidesCreate)
			r.With(auth.RequireScope("read")).Post("/me/workspace/slack/search", h.wsSlackSearch)
			r.With(auth.RequireScope("read")).Post("/me/workspace/slack/thread", h.wsSlackThread)
			r.With(auth.RequireScope("read")).Post("/me/workspace/slack/file", h.wsSlackFile)
			// New-arrival watch: collect is read-only; commit records the
			// run, DMs the owner at most once, then advances cursors.
			r.With(auth.RequireScope("read")).Post("/me/workspace/watch/collect", h.wsWatchCollect)
			r.With(auth.RequireScope("write")).Post("/me/workspace/watch/commit", h.wsWatchCommit)
			r.With(auth.RequireScope("read")).Get("/me/workspace/watch/history", h.wsWatchHistory)
			// Gateway-routed /talk threads of one gate instance, with their
			// reconnect replay cursors (protocol 3: the gate catches up on
			// connect), and the cursor advance after each dispatch.
			r.With(auth.RequireScope("gateway")).Get("/gateway/instances/{instanceID}/threads", h.gatewayListInstanceThreads)
			r.With(auth.RequireScope("gateway")).Put("/gateway/threads/{threadID}/cursor", h.gatewaySetThreadCursor)

			// Phase 6 — tier listing
			r.With(auth.RequireScope("read")).Get("/tiers", h.tierList)

			// Phase 6+ — open-work loop (agent-first; see entry X-SQATAB)
			r.With(auth.RequireScope("read")).Get("/open_work", h.listOpenWork)
			r.With(auth.RequireScope("write")).Post("/entries/{id}/claim", h.claimOpenWork)
			r.With(auth.RequireScope("write")).Post("/entries/{id}/release", h.releaseOpenWork)
			r.With(auth.RequireScope("write")).Post("/entries/{id}/mark_merged", h.mergeOpenWork)

			// The whole picture for the caller (the front page as data).
			r.With(auth.RequireScope("read")).Get("/overview", h.overviewGet)

			// Work tracking: tasks, progress reports, artifacts per project.
			r.Route("/work", func(r chi.Router) {
				read, write := auth.RequireScope("read"), auth.RequireScope("write")
				r.With(read).Get("/", h.workOverview)
				r.With(read).Get("/projects/{id}", h.workProjectGet)
				r.With(write).Put("/projects/{id}", h.workProjectPut)
				r.With(read).Get("/tasks", h.workTaskList)
				r.With(write).Post("/tasks", h.workTaskCreate)
				r.With(read).Get("/tasks/{id}", h.workTaskGet)
				r.With(write).Patch("/tasks/{id}", h.workTaskPatch)
				r.With(write).Post("/tasks/{id}/answer", h.workTaskAnswer)
				r.With(write).Post("/answers/{id}/received", h.workAnswerReceived)
				r.With(read).Get("/decisions", h.workDecisionList)
				r.With(read).Get("/reports", h.workReportList)
				r.With(write).Post("/reports", h.workReportCreate)
				r.With(read).Get("/artifacts", h.workArtifactList)
				r.With(write).Post("/artifacts", h.workArtifactCreate)
				r.With(read).Get("/artifacts/{id}", h.workArtifactGet)
				r.With(write).Delete("/artifacts/{id}", h.workArtifactDelete)
			})

			// Phase 7 — admin: backup, dead-pool, LLM usage, coverage
			r.Route("/admin", func(r chi.Router) {
				r.Use(auth.RequireScope("admin"))
				r.Post("/backup", h.adminBackup)
				r.Get("/backups", h.adminBackupList)
				r.Post("/dead_pool/run", h.adminDeadPool)
				r.Get("/health/llm_usage", h.adminLLMUsage)
				r.Get("/health/coverage", h.adminCoverage)

				// Space/group management (issue #60 slice 5) — thin
				// wrappers over the slice-1 store CRUD.
				r.Get("/spaces", h.adminListSpaces)
				r.Post("/spaces", h.adminCreateSpace)
				r.Put("/spaces/{id}/acl/{groupID}", h.adminSetSpaceACL)
				r.Delete("/spaces/{id}/acl/{groupID}", h.adminRemoveSpaceACL)
				r.Get("/groups", h.adminListGroups)
				r.Post("/groups", h.adminCreateGroup)
				r.Put("/groups/{id}/members/{userID}", h.adminAddGroupMember)
				r.Delete("/groups/{id}/members/{userID}", h.adminRemoveGroupMember)
			})
		})

		// Attachments — separate group with its own LimitBody (much
		// larger than the default request body cap). The root-level
		// LimitBody in server.go exempts /v1/attachments specifically
		// so this per-route cap is the one in effect.
		max := h.AttachmentMaxBytes
		if max <= 0 {
			max = 50 << 20
		}
		r.Group(func(r chi.Router) {
			r.Use(auth.SessionCookieToBearer(sessionCookieName))
			// Allow ?token=... on GETs so dashboard-rendered <img>/
			// <video> src URLs work when the user is on the
			// `?token=` (non-cookie) dashboard auth path. POST is
			// excluded — uploads must use Bearer or session cookie.
			r.Use(auth.AllowQueryTokenForGET)
			r.Use(authMW.Authenticate)
			// Attachments carry a space_id (slice 3); the store 404s
			// on any attachment outside this resolved visibility.
			r.Use(h.withVisibleSpaces)
			r.Use(LimitBody(max))
			r.With(auth.RequireScope("write")).Post("/attachments", h.postAttachment)
			r.With(auth.RequireScope("read")).Get("/attachments/{id}", h.getAttachment)
		})

		// Content GET sits in its own group so the signed-URL fast
		// path (issue #104 G4) runs BEFORE the auth middleware: a
		// valid presigned exp+sig pair serves without Authorization
		// (the gateway contract), while every other request — no sig,
		// bad sig, expired — falls through to the exact same auth
		// chain as above, behavior unchanged.
		r.Group(func(r chi.Router) {
			r.Use(h.signedAttachmentGrant)
			r.Use(auth.SessionCookieToBearer(sessionCookieName))
			r.Use(auth.AllowQueryTokenForGET)
			r.Use(authMW.Authenticate)
			r.Use(h.withVisibleSpaces)
			r.Use(LimitBody(max))
			r.With(auth.RequireScope("read")).Get("/attachments/{id}/content", h.getAttachmentContent)
		})
	})
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"started_at":  h.StartedAt,
		"build":       h.BuildInfo,   // "App (sha)" — full version string
		"app_version": version.App,   // bare semver
		"git_sha":     version.Build, // bare build sha (or "dev")
	})
}

func httpCtx(r *http.Request) context.Context { return r.Context() }
