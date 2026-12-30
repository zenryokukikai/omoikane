package dashboard

// The overview (home) and what it shares with the /work pages: whose
// decision is pending, what is stuck, how every project is doing
// (repositories with no registered work included), and what changed since
// the reader's last visit. Everything is derived from records the viewer
// can see; only the time of the visit is stored.

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// repoDays is the window of the repository figures on the overview.
const repoDays = 14

// repoAct sums one repository's dailies (chronicler) over a period.
type repoAct struct {
	Repo                              string
	Project                           string // existing omoikane project it belongs to, "" = none
	Commits, Opened, Merged, CIFailed int
	LastDate                          string
	Dailies                           []*store.Entry // newest first
	Status                            *repoStatus    // nil until the chronicler has written one
}

// repoStatus is the chronicler's AI summary of where a repository stands
// (metadata.status of its repo_status entry). Not a report by whoever
// works on it: every place showing it says so.
type repoStatus struct {
	About    string `json:"about"`
	Progress string `json:"progress"`
	Now      string `json:"now"`
	Concerns []struct {
		Text string `json:"text"`
		Refs []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
			URL    string `json:"url"`
		} `json:"refs"`
	} `json:"concerns"`
	At time.Time `json:"-"`
}

// addRepoStatus attaches the summaries the viewer can see.
func (h *Handler) addRepoStatus(ctx context.Context, acts []*repoAct) error {
	es, _, err := h.Store.ListEntries(ctx, store.EntryFilter{Type: "librarian_meta", MetaKind: "repo_status", Limit: 500})
	if err != nil {
		return err
	}
	byRepo := map[string]*repoStatus{}
	for _, e := range es {
		var m struct {
			Repo   string
			Status *repoStatus
		}
		if json.Unmarshal(e.Metadata, &m) == nil && m.Status != nil && byRepo[m.Repo] == nil {
			m.Status.At = e.UpdatedAt
			byRepo[m.Repo] = m.Status
		}
	}
	for _, a := range acts {
		a.Status = byRepo[a.Repo]
	}
	return nil
}

func (a *repoAct) concerns() int {
	if a.Status == nil {
		return 0
	}
	return len(a.Status.Concerns)
}

// repoActivity reads the dailies of the last days days, busiest first.
func (h *Handler) repoActivity(ctx context.Context, days int) ([]*repoAct, error) {
	f := store.EntryFilter{Type: "librarian_meta", MetaKind: "repo_daily", Limit: 500,
		DateFrom: workDay(time.Now()).AddDate(0, 0, -days).Format("2006-01-02")}
	byRepo, seen, out := map[string]*repoAct{}, map[string]bool{}, []*repoAct{}
	for {
		es, total, err := h.Store.ListEntries(ctx, f)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			var m struct {
				Repo, Date string
				Stats      struct {
					Commits  int `json:"commits"`
					Opened   int `json:"pr_opened"`
					Merged   int `json:"pr_merged"`
					CIFailed int `json:"ci_failure"`
				}
			}
			if json.Unmarshal(e.Metadata, &m) != nil || m.Repo == "" || seen[m.Repo+" "+m.Date] {
				continue
			}
			seen[m.Repo+" "+m.Date] = true
			a := byRepo[m.Repo]
			if a == nil {
				a = &repoAct{Repo: m.Repo}
				byRepo[m.Repo] = a
				out = append(out, a)
			}
			a.Commits += m.Stats.Commits
			a.Opened += m.Stats.Opened
			a.Merged += m.Stats.Merged
			a.CIFailed += m.Stats.CIFailed
			a.LastDate = max(a.LastDate, m.Date)
			a.Dailies = append(a.Dailies, e)
		}
		if f.Offset += len(es); len(es) == 0 || f.Offset >= total {
			break
		}
	}
	for _, a := range out {
		sort.SliceStable(a.Dailies, func(i, j int) bool { return a.Dailies[i].Title > a.Dailies[j].Title })
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Commits > out[j].Commits })
	return out, h.addRepoStatus(ctx, out)
}

// ownsRepo: named like the project, or listed on it.
func ownsRepo(p *store.WorkProject, repo string) bool {
	if repoShort(repo) == p.ProjectID {
		return true
	}
	for _, r := range p.Repos {
		if r == repo {
			return true
		}
	}
	return false
}

func repoShort(repo string) string { return repo[strings.LastIndex(repo, "/")+1:] }

// projectLine is one project on the overview.
type projectLine struct {
	P       *store.WorkProject
	Bar     workBar
	Repos   []*repoAct
	Commits int
	Merged  int
}

// stuckTask is work that will not move by itself, and why.
type stuckTask struct {
	T     *store.WorkTask
	Why   string
	Since time.Time
}

type change struct {
	At                         time.Time
	Kind, Project, Title, Link string
	Text, By                   string
}

// overview is what home shows above the knowledge.
type overview struct {
	Mine, Others []*store.WorkTask // pending decisions
	Stuck        []stuckTask
	Lines        []projectLine
	Unregistered []*repoAct
	RepoDays     int
	Since        time.Time
	Changes      []change // the newest; More holds the rest
	More         []change
}

// decider is who has to choose: named in the decision, else the assignee
// (questions from before the format).
func decider(t *store.WorkTask) string {
	if t.Decision != nil {
		return t.Decision.Who
	}
	return t.Assignee
}

func isMe(me *store.User, who string) bool {
	return me != nil && who != "" && (who == me.ID || strings.EqualFold(who, me.Name) || (me.Email != "" && strings.EqualFold(who, me.Email)))
}

func reportedAt(t *store.WorkTask) time.Time {
	if t.LastReport != nil {
		return t.LastReport.CreatedAt
	}
	return t.CreatedAt
}

// dueKey sorts pending decisions: dated ones first, soonest first.
func dueKey(t *store.WorkTask) string {
	if t.Decision != nil && t.Decision.NeededBy != "none" {
		return t.Decision.NeededBy
	}
	return "9999"
}

func workToday() string { return workDay(time.Now()).Format("2006-01-02") }

// workPast reports whether a YYYY-MM-DD date is over.
func workPast(d string) bool { return d != "" && d != "none" && d < workToday() }

// stuckWork: blocked, overdue, or ongoing without a report; longest first.
func stuckWork(tasks []*store.WorkTask) []stuckTask {
	var out []stuckTask
	for _, t := range tasks {
		s := stuckTask{T: t, Since: reportedAt(t)}
		switch {
		case t.Status == store.WorkBlocked:
			s.Why = "停止中"
		case t.Status != store.WorkDoing && t.Status != store.WorkTodo:
			continue // over, or listed as a pending decision
		case workPast(t.DueOn):
			s.Why = "期限切れ"
		case t.Status == store.WorkDoing && time.Since(s.Since) >= quietDays*24*time.Hour:
			s.Why = "報告なし"
		default:
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}

func (h *Handler) newOverview(ctx context.Context, me *store.User) (*workView, error) {
	v, err := h.newWorkView(ctx)
	if err != nil {
		return nil, err
	}
	board, err := h.Store.ListWorkProjects(ctx)
	if err != nil {
		return nil, err
	}
	o := &overview{RepoDays: repoDays}
	v.Over = o
	acts, err := h.repoActivity(ctx, repoDays)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	var tasks []*store.WorkTask
	for _, p := range board {
		v.projectNames[p.ProjectID] = p.Name
		if p.State != "active" {
			continue
		}
		tasks = append(tasks, p.Tasks...)
		l := projectLine{P: p}
		if bars := workBars(p.Tasks, func(*store.WorkTask) (string, string) { return "", "" }); len(bars) > 0 {
			l.Bar = bars[0]
		}
		for _, a := range acts {
			if ownsRepo(p, a.Repo) {
				taken[a.Repo] = true
				l.Repos = append(l.Repos, a)
				l.Commits += a.Commits
				l.Merged += a.Merged
			}
		}
		o.Lines = append(o.Lines, l)
	}
	// Projects where someone waits come first.
	waiting := func(p *store.WorkProject) int {
		return p.Counts[store.WorkNeedsDecision]*100 + p.Counts[store.WorkBlocked]
	}
	sort.SliceStable(o.Lines, func(i, j int) bool { return waiting(o.Lines[i].P) > waiting(o.Lines[j].P) })
	for _, t := range tasks {
		if t.Status != store.WorkNeedsDecision {
			continue
		}
		if isMe(me, decider(t)) || isMe(me, v.Who(decider(t))) {
			o.Mine = append(o.Mine, t)
		} else {
			o.Others = append(o.Others, t)
		}
	}
	for _, l := range [][]*store.WorkTask{o.Mine, o.Others} {
		sort.SliceStable(l, func(i, j int) bool { return dueKey(l[i]) < dueKey(l[j]) })
	}
	o.Stuck = stuckWork(tasks)
	v.Stats = newWorkStats(v, tasks, nil, workStatsFilter{})

	all, err := h.Store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	exists := map[string]bool{}
	for _, p := range all {
		exists[p.ID] = true
		if v.projectNames[p.ID] == "" {
			v.projectNames[p.ID] = p.Name
		}
	}
	for _, a := range acts {
		if !taken[a.Repo] {
			if exists[repoShort(a.Repo)] {
				a.Project = repoShort(a.Repo)
			}
			o.Unregistered = append(o.Unregistered, a)
		}
	}
	// What may be stuck comes first; the rest stays busiest first.
	sort.SliceStable(o.Unregistered, func(i, j int) bool {
		return o.Unregistered[i].concerns() > 0 && o.Unregistered[j].concerns() == 0
	})
	if me == nil {
		o.Since = time.Now().Add(-24 * time.Hour)
	} else if o.Since, err = h.Store.VisitOverview(ctx, me.ID, time.Now()); err != nil {
		return nil, err
	}
	return v, h.fillChanges(ctx, v)
}

const changesShown = 8

// fillChanges lists what was recorded since the last visit, newest first.
func (h *Handler) fillChanges(ctx context.Context, v *workView) error {
	o, cs := v.Over, []change{}
	add := func(c change) {
		if c.At.After(o.Since) {
			cs = append(cs, c)
		}
	}
	taskLink := func(taskID, projectID string) string {
		if taskID != "" {
			return "/work/tasks/" + taskID
		}
		return "/work/" + projectID
	}
	reports, err := h.Store.ListWorkReports(ctx, store.WorkFilter{})
	if err != nil {
		return err
	}
	for _, r := range reports {
		if r.Now == "" {
			continue // the status change of an answer, listed as the answer
		}
		c := change{At: r.CreatedAt, Kind: "報告", Project: r.ProjectID, Title: r.TaskTitle, Link: taskLink(r.TaskID, r.ProjectID), Text: r.Now, By: r.CreatedBy}
		if r.ToStatus != "" {
			c.Kind = workStatusLabel(r.ToStatus)
		}
		if c.Title == "" {
			c.Title = v.ProjectName(r.ProjectID)
		}
		add(c)
	}
	answers, err := h.Store.ListWorkAnswers(ctx, store.WorkAnswerFilter{})
	if err != nil {
		return err
	}
	for _, a := range answers {
		add(change{At: a.AnsweredAt, Kind: "回答", Project: a.ProjectID, Title: a.TaskTitle, Link: taskLink(a.TaskID, ""), Text: a.Answer, By: a.AnsweredBy})
	}
	arts, err := h.Store.ListWorkArtifacts(ctx, store.WorkFilter{})
	if err != nil {
		return err
	}
	for _, a := range arts {
		add(change{At: a.CreatedAt, Kind: "成果物", Project: a.ProjectID, Title: a.Title, Link: taskLink(a.TaskID, a.ProjectID), By: a.CreatedBy})
	}
	es, _, err := h.Store.ListEntries(ctx, store.EntryFilter{ExcludeTypes: append([]string{"external_finding"}, librarianTypes...), Limit: 50})
	if err != nil {
		return err
	}
	for _, e := range es {
		add(change{At: e.UpdatedAt, Kind: "知見", Project: e.ProjectID, Title: e.Title, Link: "/entries/" + e.ID})
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].At.After(cs[j].At) })
	o.Changes = cs[:min(len(cs), changesShown)]
	o.More = cs[len(o.Changes):]
	return nil
}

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
