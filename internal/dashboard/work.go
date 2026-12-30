package dashboard

// /work — what is in progress and how far along (migration 041).
//
//	/work             board: waiting for a decision, stopped, per project
//	/work/{id}        one project: tasks, report history, artifacts
//	/work/tasks/{id}  one task: report, edit, history, artifacts
//	/work-decisions   what was decided and what became of it
//	/work-stats       numbers and charts over time, with filters
//
// The pages only read. Every write is a fetch to /v1/work with the
// session cookie, so authorization, spaces and the secrets scan stay in
// the one API path (same as /entries/new).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/overview"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// workView is what the /work templates read.
type workView struct {
	Active   []*store.WorkProject
	Finished []*store.WorkProject
	Decision []*store.WorkTask                  // needs_decision, across active projects
	Stuck    []overview.StuckGroup              // by who or what it waits for
	Moving   []*store.WorkTask                  // project page: neither stuck nor waiting for a decision
	Status   map[string]*overview.ProjectStatus // AI summary by project id
	OffBoard []*store.Project                   // existing projects not on the board

	Project   *store.WorkProject
	Tasks     []*store.WorkTask // finished and cancelled ones (Open is in Project)
	Task      *store.WorkTask
	Reports   []*store.WorkReport
	Artifacts []*store.WorkArtifact
	Answers   []*store.WorkAnswer // of the task; on the board, those not received yet

	Over    *overview.Overview   // home
	Decided []*store.WorkDecided // /work-decisions, project page
	Repos   []*overview.Repo     // project page
	Entries []*store.Entry       // project page: its knowledge; task page: what the task refers to
	Tab     string               // "decisions" on /work-decisions
	Filter  string               // selected project there

	Stats *workStats // /work-stats; the project and task pages use its charts

	projectNames map[string]string
	userNames    map[string]string
	People       []string // assignee suggestions
}

// Who resolves a user id to its display name; anything else is shown as is.
func (v *workView) Who(id string) string {
	if n := v.userNames[id]; n != "" {
		return n
	}
	return id
}

// ProjectName labels a task on the cross-project lists.
func (v *workView) ProjectName(id string) string { return v.projectNames[id] }

// ago is the age of a record, so work nobody has reported on for weeks
// does not look current.
func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "たった今"
	case d < time.Hour:
		return fmt.Sprintf("%d分前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d時間前", int(d.Hours()))
	}
	return fmt.Sprintf("%d日前", int(d.Hours()/24))
}

func (h *Handler) newWorkView(ctx context.Context) (*workView, error) {
	v := &workView{projectNames: map[string]string{}, userNames: map[string]string{}}
	users, err := h.Store.ListUsers(ctx, "", 500)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		v.userNames[u.ID] = u.Name
		v.People = append(v.People, u.Name)
	}
	return v, nil
}

// workFail maps a store error to the page: hidden or missing = 404.
func workFail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func (h *Handler) renderWork(w http.ResponseWriter, r *http.Request, page, title string, v *workView) {
	pc := h.renderCtx(r)
	pc.Title = "omoikane — " + title
	pc.Work = v
	pc.SpaceOptions = h.spaceOptions(r.Context(), pc.Me)
	h.render(w, page, pc)
}

func (h *Handler) workPage(w http.ResponseWriter, r *http.Request) {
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
	onBoard, active := map[string]bool{}, []*store.WorkTask{}
	for _, p := range board {
		onBoard[p.ProjectID] = true
		v.projectNames[p.ProjectID] = p.Name
		if p.State == "done" {
			v.Finished = append(v.Finished, p)
			continue
		}
		v.Active = append(v.Active, p)
		active = append(active, p.Open...)
	}
	v.sortOpen(active)
	all, err := h.Store.ListProjects(ctx)
	if err != nil {
		workFail(w, r, err)
		return
	}
	for _, p := range all {
		if !onBoard[p.ID] {
			v.OffBoard = append(v.OffBoard, p)
		}
	}
	if v.Answers, err = h.Store.ListWorkAnswers(ctx, store.WorkAnswerFilter{Waiting: true}); err != nil {
		workFail(w, r, err)
		return
	}
	reports, err := h.Store.ListWorkReports(ctx, store.WorkFilter{Limit: -1})
	if err != nil {
		workFail(w, r, err)
		return
	}
	if v.Status, err = overview.ProjectStatuses(ctx, h.Store, reports); err != nil {
		workFail(w, r, err)
		return
	}
	v.Stats = newWorkStats(v, allTasks(board), reports, workStatsFilter{token: r.URL.Query().Get("token")})
	h.renderWork(w, r, "work", "仕事", v)
}

// sortOpen splits unfinished tasks by what has to happen: a decision,
// someone else's move, or nothing.
func (v *workView) sortOpen(open []*store.WorkTask) {
	stuck := overview.StuckWork(open, v.Who)
	v.Stuck = overview.GroupStuck(stuck)
	held := map[string]bool{}
	for _, s := range stuck {
		held[s.T.ID] = true
	}
	for _, t := range open {
		switch {
		case t.Status == store.WorkNeedsDecision:
			v.Decision = append(v.Decision, t)
		case !held[t.ID]:
			v.Moving = append(v.Moving, t)
		}
	}
}

// loadWork fills the reports and artifacts shared by both detail pages.
func (h *Handler) loadWork(ctx context.Context, f store.WorkFilter) (v *workView, err error) {
	if v, err = h.newWorkView(ctx); err != nil {
		return nil, err
	}
	if v.Reports, err = h.Store.ListWorkReports(ctx, f); err != nil {
		return nil, err
	}
	v.Artifacts, err = h.Store.ListWorkArtifacts(ctx, f)
	return v, err
}

func (h *Handler) workProjectPage(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), chi.URLParam(r, "id")
	p, err := h.Store.GetWorkProject(ctx, id)
	if err != nil {
		workFail(w, r, err)
		return
	}
	v, err := h.loadWork(ctx, store.WorkFilter{ProjectID: id, Limit: 100})
	if err != nil {
		workFail(w, r, err)
		return
	}
	v.Project = p
	tasks, err := h.Store.ListWorkTasks(ctx, store.WorkFilter{ProjectID: id, Limit: -1})
	if err != nil {
		workFail(w, r, err)
		return
	}
	for _, t := range tasks {
		if t.Status == store.WorkDone || t.Status == store.WorkCancelled {
			v.Tasks = append(v.Tasks, t)
		}
	}
	all, err := h.Store.ListWorkReports(ctx, store.WorkFilter{ProjectID: id, Limit: -1})
	if err != nil {
		workFail(w, r, err)
		return
	}
	v.sortOpen(p.Open)
	if v.Status, err = overview.ProjectStatuses(ctx, h.Store, all); err != nil {
		workFail(w, r, err)
		return
	}
	v.Stats = newWorkStats(v, tasks, all, workStatsFilter{Project: id, token: r.URL.Query().Get("token")})
	if m := v.Stats.Metrics; len(m) > 2 {
		v.Stats.Metrics, v.Stats.MoreMetrics = m[:2], m[2:]
	}
	if v.Decided, err = h.Store.ListWorkDecided(ctx, id); err != nil {
		workFail(w, r, err)
		return
	}
	v.projectNames[id] = p.Name
	acts, err := overview.Repos(ctx, h.Store, 30)
	if err != nil {
		workFail(w, r, err)
		return
	}
	for _, a := range acts {
		if overview.OwnsRepo(p, a.Repo) {
			v.Repos = append(v.Repos, a)
		}
	}
	v.Stats.addWeek(overview.WeekOf(v.Repos), "#repos")
	if v.Entries, _, err = h.Store.ListEntries(ctx, store.EntryFilter{ProjectID: id, ExcludeTypes: librarianTypes, Limit: 8}); err != nil {
		workFail(w, r, err)
		return
	}
	h.renderWork(w, r, "work_project", p.Name, v)
}

func (h *Handler) workTaskPage(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), chi.URLParam(r, "id")
	t, err := h.Store.GetWorkTask(ctx, id)
	if err != nil {
		workFail(w, r, err)
		return
	}
	v, err := h.loadWork(ctx, store.WorkFilter{TaskID: id})
	if err != nil {
		workFail(w, r, err)
		return
	}
	v.Task = t
	if v.Answers, err = h.Store.ListWorkAnswers(ctx, store.WorkAnswerFilter{TaskID: id}); err != nil {
		workFail(w, r, err)
		return
	}
	for _, r := range v.Reports {
		if r.Now != "" {
			t.LastReport = r
			break
		}
	}
	if v.Project, err = h.Store.GetWorkProject(ctx, t.ProjectID); err != nil {
		workFail(w, r, err)
		return
	}
	v.Stats = &workStats{Metrics: metricCharts(v.Reports)}
	texts := []string{t.Description, t.DoneWhen, t.StatusNote, t.Decision.Text()}
	for _, r := range v.Reports {
		texts = append(texts, r.Now, r.Done, r.Next, r.StatusNote, r.Decision.Text())
	}
	for _, a := range v.Answers {
		texts = append(texts, a.Answer, a.Decision.Text())
	}
	if v.Entries, err = h.relatedEntries(ctx, texts...); err != nil {
		workFail(w, r, err)
		return
	}
	h.renderWork(w, r, "work_task", t.Title, v)
}
