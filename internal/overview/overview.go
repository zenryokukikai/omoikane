// Package overview gathers the state of everything one viewer can see:
// whose decision is pending, what is stuck, how every project and
// repository is doing, what reached the viewer personally and what changed.
// The home page and GET /v1/overview show the same result, so a person and
// the librarian they ask cannot disagree. Everything is derived from
// records the viewer can see.
package overview

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// RepoDays is the window of the repository figures.
const RepoDays = 14

// QuietDays: an ongoing task without a report for this long is flagged.
const QuietDays = 7

// Zone is the calendar the figures are counted in.
var Zone = time.FixedZone("JST", 9*60*60)

// Day is the calendar day of t.
func Day(t time.Time) time.Time {
	y, m, d := t.In(Zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, Zone)
}

// Repo sums one repository's dailies (chronicler) over a period.
type Repo struct {
	Repo     string         `json:"repo"`
	Project  string         `json:"project,omitempty"` // existing omoikane project it belongs to
	Commits  int            `json:"commits"`
	Opened   int            `json:"pr_opened"`
	Merged   int            `json:"pr_merged"`
	CIFailed int            `json:"ci_failed"`
	Week     Week           `json:"week"`
	LastDate string         `json:"last_date"`
	Dailies  []*store.Entry `json:"-"`                // newest first
	Status   *RepoStatus    `json:"status,omitempty"` // nil until the chronicler has written one
}

// RepoStatus is the chronicler's AI summary of where a repository stands
// (metadata.status of its repo_status entry). Not a report by whoever
// works on it: every place showing it says so.
type RepoStatus struct {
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
	At time.Time `json:"summarized_at"`
}

// ProjectStatus is the chronicler's AI summary of a whole project, made
// from its tasks, reports, decisions and repositories (metadata.status of
// its project_status entry).
type ProjectStatus struct {
	Headline string `json:"headline"` // one sentence, for the lists
	Progress string `json:"progress"`
	Stuck    string `json:"stuck"`
	Next     string `json:"next"`
	Refs     []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"refs"` // tasks it rests on
	At    time.Time `json:"as_of"`         // when the records were read
	Newer int       `json:"reports_since"` // reports it does not cover yet
}

// ProjectStatuses are the summaries the viewer can see, by project id.
// reports tell how many came after each.
func ProjectStatuses(ctx context.Context, st *store.Store, reports []*store.WorkReport) (map[string]*ProjectStatus, error) {
	out := map[string]*ProjectStatus{}
	err := statusEntries(ctx, st, "project_status", func(e *store.Entry) {
		var m struct {
			Project string
			Status  *ProjectStatus
		}
		if json.Unmarshal(e.Metadata, &m) == nil && m.Status != nil && out[m.Project] == nil {
			out[m.Project] = m.Status
		}
	})
	for _, r := range reports {
		if s := out[r.ProjectID]; s != nil && r.Now != "" && r.CreatedAt.After(s.At) {
			s.Newer++
		}
	}
	return out, err
}

func statusEntries(ctx context.Context, st *store.Store, kind string, read func(*store.Entry)) error {
	es, _, err := st.ListEntries(ctx, store.EntryFilter{Type: "librarian_meta", MetaKind: kind, Limit: 500})
	for _, e := range es {
		read(e)
	}
	return err
}

// addStatus attaches the summaries the viewer can see.
func addStatus(ctx context.Context, st *store.Store, acts []*Repo) error {
	byRepo := map[string]*RepoStatus{}
	err := statusEntries(ctx, st, "repo_status", func(e *store.Entry) {
		var m struct {
			Repo   string
			Status *RepoStatus
		}
		if json.Unmarshal(e.Metadata, &m) == nil && m.Status != nil && byRepo[m.Repo] == nil {
			m.Status.At = e.UpdatedAt
			byRepo[m.Repo] = m.Status
		}
	})
	if err != nil {
		return err
	}
	for _, a := range acts {
		a.Status = byRepo[a.Repo]
	}
	return nil
}

func (a *Repo) concerns() int {
	if a.Status == nil {
		return 0
	}
	return len(a.Status.Concerns)
}

// Repos reads the dailies of the last days days, busiest first.
func Repos(ctx context.Context, st *store.Store, days int) ([]*Repo, error) {
	f := store.EntryFilter{Type: "librarian_meta", MetaKind: "repo_daily", Limit: 500,
		DateFrom: Day(time.Now()).AddDate(0, 0, -days).Format("2006-01-02")}
	byRepo, seen, out := map[string]*Repo{}, map[string]bool{}, []*Repo{}
	for {
		es, total, err := st.ListEntries(ctx, f)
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
				a = &Repo{Repo: m.Repo}
				byRepo[m.Repo] = a
				out = append(out, a)
			}
			a.Commits += m.Stats.Commits
			a.Opened += m.Stats.Opened
			a.Merged += m.Stats.Merged
			a.CIFailed += m.Stats.CIFailed
			a.Week.addDay(m.Date, m.Stats.Commits, m.Stats.Merged, Day(time.Now()))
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
	return out, addStatus(ctx, st, out)
}

// OwnsRepo: named like the project, or listed on it.
func OwnsRepo(p *store.WorkProject, repo string) bool {
	if Short(repo) == p.ProjectID {
		return true
	}
	for _, r := range p.Repos {
		if r == repo {
			return true
		}
	}
	return false
}

func Short(repo string) string { return repo[strings.LastIndex(repo, "/")+1:] }

// Line is one project on the board.
type Line struct {
	P       *store.WorkProject `json:"project"`
	Repos   []*Repo            `json:"repositories"`
	Commits int                `json:"commits"`
	Merged  int                `json:"pr_merged"`
	Week    Week               `json:"week"`
	Status  *ProjectStatus     `json:"status,omitempty"` // nil until the chronicler has written one
}

// Change is one record made since the viewer last looked.
type Change struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Project string    `json:"project_id"`
	Title   string    `json:"title"`
	Link    string    `json:"link"` // path on this server
	Text    string    `json:"text,omitempty"`
	By      string    `json:"by,omitempty"`
}

// Overview is the whole picture for one viewer.
type Overview struct {
	Numbers      []Number          `json:"numbers"`
	CompareDays  int               `json:"compare_days"`
	Week         Week              `json:"repository_week"` // every repository together
	Mine         []*store.WorkTask `json:"decisions_waiting_for_you"`
	Others       []*store.WorkTask `json:"decisions_waiting_for_others"`
	Stuck        []Stuck           `json:"stuck"`
	Arrivals     *Arrivals         `json:"arrivals,omitempty"` // the viewer's own mail, Slack and Drive
	Lines        []Line            `json:"projects"`
	Unregistered []*Repo           `json:"repositories_without_tasks"`
	RepoDays     int               `json:"repository_days"`
	Since        time.Time         `json:"since"`
	Changes      []Change          `json:"changes"` // newest first

	Tasks   []*store.WorkTask   `json:"-"` // of the active projects
	Reports []*store.WorkReport `json:"-"` // all, newest first
	Names   map[string]string   `json:"-"` // project names
}

// Decider is who has to choose: named in the decision, else the assignee
// (questions from before the format).
func Decider(t *store.WorkTask) string {
	if t.Decision != nil {
		return t.Decision.Who
	}
	return t.Assignee
}

func IsMe(me *store.User, who string) bool {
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

func today() string { return Day(time.Now()).Format("2006-01-02") }

// Past reports whether a YYYY-MM-DD date is over.
func Past(d string) bool { return d != "" && d != "none" && d < today() }

// Build gathers the overview for me (nil = nobody in particular) under the
// space visibility in ctx. since is where the list of changes starts.
func Build(ctx context.Context, st *store.Store, me *store.User, since time.Time) (*Overview, error) {
	o := &Overview{RepoDays: RepoDays, CompareDays: CompareDays, Since: since, Names: map[string]string{}}
	users, err := st.ListUsers(ctx, "", 500)
	if err != nil {
		return nil, err
	}
	who := func(id string) string {
		for _, u := range users {
			if u.ID == id && u.Name != "" {
				return u.Name
			}
		}
		return id
	}
	board, err := st.ListWorkProjects(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := Repos(ctx, st, RepoDays)
	if err != nil {
		return nil, err
	}
	if o.Reports, err = st.ListWorkReports(ctx, store.WorkFilter{Limit: -1}); err != nil {
		return nil, err
	}
	status, err := ProjectStatuses(ctx, st, o.Reports)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, p := range board {
		o.Names[p.ProjectID] = p.Name
		if p.State != "active" {
			continue
		}
		o.Tasks = append(o.Tasks, p.Tasks...)
		l := Line{P: p, Status: status[p.ProjectID]}
		for _, a := range repos {
			if OwnsRepo(p, a.Repo) {
				taken[a.Repo] = true
				l.Repos = append(l.Repos, a)
				l.Commits += a.Commits
				l.Merged += a.Merged
			}
		}
		l.Week = WeekOf(l.Repos)
		o.Lines = append(o.Lines, l)
	}
	// Projects where someone waits come first.
	waiting := func(p *store.WorkProject) int {
		return p.Counts[store.WorkNeedsDecision]*100 + p.Counts[store.WorkBlocked]
	}
	sort.SliceStable(o.Lines, func(i, j int) bool { return waiting(o.Lines[i].P) > waiting(o.Lines[j].P) })
	for _, t := range o.Tasks {
		if t.Status != store.WorkNeedsDecision {
			continue
		}
		if IsMe(me, Decider(t)) || IsMe(me, who(Decider(t))) {
			o.Mine = append(o.Mine, t)
		} else {
			o.Others = append(o.Others, t)
		}
	}
	for _, l := range [][]*store.WorkTask{o.Mine, o.Others} {
		sort.SliceStable(l, func(i, j int) bool { return dueKey(l[i]) < dueKey(l[j]) })
	}
	o.Stuck = StuckWork(o.Tasks, who)
	o.Week = WeekOf(repos)
	o.Numbers = Numbers(o.Tasks, NewHistory(o.Tasks, o.Reports), 0, time.Now())

	all, err := st.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	exists := map[string]bool{}
	for _, p := range all {
		exists[p.ID] = true
		if o.Names[p.ID] == "" {
			o.Names[p.ID] = p.Name
		}
	}
	for _, a := range repos {
		if !taken[a.Repo] {
			if exists[Short(a.Repo)] {
				a.Project = Short(a.Repo)
			}
			o.Unregistered = append(o.Unregistered, a)
		}
	}
	// What may be stuck comes first; the rest stays busiest first.
	sort.SliceStable(o.Unregistered, func(i, j int) bool {
		return o.Unregistered[i].concerns() > 0 && o.Unregistered[j].concerns() == 0
	})
	if me != nil {
		if o.Arrivals, err = arrivals(ctx, st, me.ID); err != nil {
			return nil, err
		}
	}
	return o, o.fillChanges(ctx, st, who)
}

// fillChanges lists what was recorded since the last visit, newest first.
func (o *Overview) fillChanges(ctx context.Context, st *store.Store, who func(string) string) error {
	add := func(c Change) {
		if c.At.After(o.Since) {
			c.By = who(c.By)
			o.Changes = append(o.Changes, c)
		}
	}
	taskLink := func(taskID, projectID string) string {
		if taskID != "" {
			return "/work/tasks/" + taskID
		}
		return "/work/" + projectID
	}
	for _, r := range o.Reports {
		if r.Now == "" {
			continue // the status change of an answer, listed as the answer
		}
		c := Change{At: r.CreatedAt, Kind: "報告", Project: r.ProjectID, Title: r.TaskTitle, Link: taskLink(r.TaskID, r.ProjectID), Text: r.Now, By: r.CreatedBy}
		if r.ToStatus != "" {
			c.Kind = StatusLabel(r.ToStatus)
		}
		if c.Title == "" {
			c.Title = o.Names[r.ProjectID]
		}
		add(c)
	}
	answers, err := st.ListWorkAnswers(ctx, store.WorkAnswerFilter{})
	if err != nil {
		return err
	}
	for _, a := range answers {
		add(Change{At: a.AnsweredAt, Kind: "回答", Project: a.ProjectID, Title: a.TaskTitle, Link: taskLink(a.TaskID, ""), Text: a.Answer, By: a.AnsweredBy})
	}
	arts, err := st.ListWorkArtifacts(ctx, store.WorkFilter{})
	if err != nil {
		return err
	}
	for _, a := range arts {
		add(Change{At: a.CreatedAt, Kind: "成果物", Project: a.ProjectID, Title: a.Title, Link: taskLink(a.TaskID, a.ProjectID), By: a.CreatedBy})
	}
	es, _, err := st.ListEntries(ctx, store.EntryFilter{ExcludeTypes: []string{"external_finding", "librarian_meta"}, Limit: 50})
	if err != nil {
		return err
	}
	for _, e := range es {
		add(Change{At: e.UpdatedAt, Kind: "知見", Project: e.ProjectID, Title: e.Title, Link: "/entries/" + e.ID})
	}
	sort.SliceStable(o.Changes, func(i, j int) bool { return o.Changes[i].At.After(o.Changes[j].At) })
	return nil
}

// StatusLabel is how a status reads on the pages.
func StatusLabel(s string) string {
	switch s {
	case store.WorkTodo:
		return "これから"
	case store.WorkDoing:
		return "進行中"
	case store.WorkBlocked:
		return "停止中"
	case store.WorkNeedsDecision:
		return "判断待ち"
	case store.WorkDone:
		return "完了"
	case store.WorkCancelled:
		return "取りやめ"
	}
	return s
}
