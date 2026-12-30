package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/secrets"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// ----------------------------------------------------------------------
// /v1/work — tasks, progress reports and artifacts per project.
// The author of every row is the token's user; the space rules live in
// the store (hidden = 404).
// ----------------------------------------------------------------------

func workUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	tok := auth.FromContext(r.Context())
	if tok == nil || tok.UserID == "" {
		writeError(w, http.StatusForbidden, CodeForbidden, "a token bound to a user is required", nil)
		return "", false
	}
	return tok.UserID, true
}

func workFilter(r *http.Request) store.WorkFilter {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	limit = max(limit, 0) // negative means "everything" inside the store
	return store.WorkFilter{ProjectID: q.Get("project_id"), TaskID: q.Get("task_id"),
		Status: q.Get("status"), Assignee: q.Get("assignee"), Limit: limit}
}

// progressText joins the free text of a report for the secrets scan.
func progressText(p store.WorkProgress) string {
	parts := []string{p.Now, p.Done, p.Next}
	for _, m := range p.Metrics {
		if m != nil {
			parts = append(parts, m.Name, m.Unit)
		}
	}
	return strings.Join(parts, "\n")
}

// workReply writes v, or the store error.
func workReply(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, status, v)
}

func (h *Handler) workOverview(w http.ResponseWriter, r *http.Request) {
	ps, err := h.Store.ListWorkProjects(httpCtx(r))
	workReply(w, http.StatusOK, map[string]any{"projects": ps}, err)
}

func (h *Handler) workProjectGet(w http.ResponseWriter, r *http.Request) {
	p, err := h.Store.GetWorkProject(httpCtx(r), chi.URLParam(r, "id"))
	workReply(w, http.StatusOK, p, err)
}

func (h *Handler) workProjectPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		State *string  `json:"state"`
		Goal  *string  `json:"goal"`
		Repos []string `json:"repos"` // nil = leave as is
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Goal != nil && h.rejectIfSecrets(w, secrets.Doc{Body: *req.Goal}) {
		return
	}
	id := chi.URLParam(r, "id")
	if err := h.Store.SetWorkProject(httpCtx(r), id, req.State, req.Goal); err != nil {
		writeStoreError(w, err)
		return
	}
	if req.Repos != nil {
		if err := h.Store.SetWorkRepos(httpCtx(r), id, req.Repos); err != nil {
			writeStoreError(w, err)
			return
		}
	}
	p, err := h.Store.GetWorkProject(httpCtx(r), id)
	workReply(w, http.StatusOK, p, err)
}

func (h *Handler) workTaskList(w http.ResponseWriter, r *http.Request) {
	ts, err := h.Store.ListWorkTasks(httpCtx(r), workFilter(r))
	workReply(w, http.StatusOK, map[string]any{"tasks": ts}, err)
}

func (h *Handler) workTaskCreate(w http.ResponseWriter, r *http.Request) {
	uid, ok := workUser(w, r)
	if !ok {
		return
	}
	var t store.WorkTask
	if !decodeJSON(w, r, &t) || h.rejectIfSecrets(w, secrets.Doc{Title: t.Title, Body: t.Description + "\n" + t.DoneWhen, Symptom: t.StatusNote + "\n" + t.WaitingFor + "\n" + t.Decision.Text()}) {
		return
	}
	t.CreatedBy = uid
	out, err := h.Store.CreateWorkTask(httpCtx(r), &t)
	workReply(w, http.StatusCreated, out, err)
}

// workTaskGet returns the task with its reports and artifacts.
func (h *Handler) workTaskGet(w http.ResponseWriter, r *http.Request) {
	ctx, id := httpCtx(r), chi.URLParam(r, "id")
	t, err := h.Store.GetWorkTask(ctx, id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	reports, err := h.Store.ListWorkReports(ctx, store.WorkFilter{TaskID: id})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	arts, err := h.Store.ListWorkArtifacts(ctx, store.WorkFilter{TaskID: id})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	answers, err := h.Store.ListWorkAnswers(ctx, store.WorkAnswerFilter{TaskID: id})
	workReply(w, http.StatusOK, map[string]any{"task": t, "reports": reports, "artifacts": arts, "answers": answers}, err)
}

func (h *Handler) workTaskPatch(w http.ResponseWriter, r *http.Request) {
	uid, ok := workUser(w, r)
	if !ok {
		return
	}
	var req struct {
		store.WorkTaskPatch
		Report any `json:"report"` // free text, before the fixed format
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Report != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest,
			`report is no longer one free text: send now (where things stand), done (what got finished) and next (what happens next) as separate fields`, nil)
		return
	}
	p := req.WorkTaskPatch
	val := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	if h.rejectIfSecrets(w, secrets.Doc{Title: val(p.Title), Body: val(p.Description) + "\n" + val(p.DoneWhen), Symptom: val(p.StatusNote) + "\n" + val(p.WaitingFor) + "\n" + p.Decision.Text(), Resolution: progressText(p.WorkProgress)}) {
		return
	}
	t, err := h.Store.UpdateWorkTask(httpCtx(r), chi.URLParam(r, "id"), uid, p)
	workReply(w, http.StatusOK, t, err)
}

// workDecisionList is what people decided, and where each stands now.
func (h *Handler) workDecisionList(w http.ResponseWriter, r *http.Request) {
	ds, err := h.Store.ListWorkDecided(httpCtx(r), r.URL.Query().Get("project_id"))
	workReply(w, http.StatusOK, map[string]any{"decisions": ds}, err)
}

func (h *Handler) workReportList(w http.ResponseWriter, r *http.Request) {
	rs, err := h.Store.ListWorkReports(httpCtx(r), workFilter(r))
	workReply(w, http.StatusOK, map[string]any{"reports": rs}, err)
}

func (h *Handler) workReportCreate(w http.ResponseWriter, r *http.Request) {
	uid, ok := workUser(w, r)
	if !ok {
		return
	}
	var req struct {
		ProjectID string `json:"project_id"`
		TaskID    string `json:"task_id"`
		SpaceID   string `json:"space_id"`
		store.WorkProgress
	}
	if !decodeJSON(w, r, &req) || h.rejectIfSecrets(w, secrets.Doc{Body: progressText(req.WorkProgress)}) {
		return
	}
	rep := &store.WorkReport{ProjectID: req.ProjectID, TaskID: req.TaskID, SpaceID: req.SpaceID, WorkProgress: req.WorkProgress, CreatedBy: uid}
	err := h.Store.AddWorkReport(httpCtx(r), rep)
	workReply(w, http.StatusCreated, rep, err)
}

func (h *Handler) workArtifactList(w http.ResponseWriter, r *http.Request) {
	as, err := h.Store.ListWorkArtifacts(httpCtx(r), workFilter(r))
	workReply(w, http.StatusOK, map[string]any{"artifacts": as}, err)
}

func (h *Handler) workArtifactCreate(w http.ResponseWriter, r *http.Request) {
	uid, ok := workUser(w, r)
	if !ok {
		return
	}
	var a store.WorkArtifact
	if !decodeJSON(w, r, &a) || h.rejectIfSecrets(w, secrets.Doc{Title: a.Title, Body: a.URL}) {
		return
	}
	a.CreatedBy = uid
	err := h.Store.AddWorkArtifact(httpCtx(r), &a)
	workReply(w, http.StatusCreated, &a, err)
}

func (h *Handler) workArtifactGet(w http.ResponseWriter, r *http.Request) {
	a, err := h.Store.GetWorkArtifact(httpCtx(r), chi.URLParam(r, "id"))
	workReply(w, http.StatusOK, a, err)
}

func (h *Handler) workArtifactDelete(w http.ResponseWriter, r *http.Request) {
	if err := h.Store.DeleteWorkArtifact(httpCtx(r), chi.URLParam(r, "id")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
