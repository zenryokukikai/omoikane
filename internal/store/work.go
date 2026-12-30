package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ----------------------------------------------------------------------
// Work tracking (migration 041): tasks, append-only reports and
// artifacts per project. Every read and write goes through the ctx's
// visible spaces; a hidden row is indistinguishable from a missing one.
// ----------------------------------------------------------------------

// Task statuses. "blocked" is stopped by something outside; for
// "needs_decision" a person has to choose. status_note says what.
const (
	WorkTodo          = "todo"
	WorkDoing         = "doing"
	WorkBlocked       = "blocked"
	WorkNeedsDecision = "needs_decision"
	WorkDone          = "done"
	WorkCancelled     = "cancelled"
)

// WorkStatuses is the vocabulary in the order a board shows it.
var WorkStatuses = []string{WorkNeedsDecision, WorkBlocked, WorkDoing, WorkTodo, WorkDone, WorkCancelled}

func validWorkStatus(s string) bool {
	for _, v := range WorkStatuses {
		if v == s {
			return true
		}
	}
	return false
}

// WorkTask is one unit of work in a project.
type WorkTask struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	SpaceID     string `json:"space_id"`
	Title       string `json:"title"`
	Description string `json:"description"` // what the task is for
	DoneWhen    string `json:"done_when"`   // how to tell it is finished
	Status      string `json:"status"`
	StatusNote  string `json:"status_note"`
	// Decision goes with needs_decision; nil on questions from before it.
	Decision    *WorkDecision `json:"decision,omitempty"`
	Assignee    string        `json:"assignee"`
	DueOn       string        `json:"due_on"`
	CreatedBy   string        `json:"created_by"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	CompletedAt *time.Time    `json:"completed_at,omitempty"`
	WaitingFor  string        `json:"waiting_for,omitempty"` // blocked: who or what has to move first
	AskedBy     string        `json:"-"`                     // who wrote the needs_decision question
	// LastReport is filled by ListWorkTasks.
	LastReport *WorkReport `json:"last_report,omitempty"`
}

// WorkProgress is the fixed shape of a progress report. Next may be left
// out only when the work is over.
type WorkProgress struct {
	Now     string        `json:"now"`            // where things stand, one or two lines
	Done    string        `json:"done,omitempty"` // what got finished since the last report
	Next    string        `json:"next,omitempty"`
	Metrics []*WorkMetric `json:"metrics,omitempty"`
}

// WorkMetric is a number measured at a report; the same name across
// reports of one task (or project) makes a line on a chart.
type WorkMetric struct {
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
	Unit  string   `json:"unit,omitempty"`
}

func (p *WorkProgress) empty() bool {
	return p.Now == "" && p.Done == "" && p.Next == "" && len(p.Metrics) == 0
}

// check trims the report and names everything missing at once, with an
// example, so an agent can fix the call without another round trip.
func (p *WorkProgress) check(over bool) error {
	p.Now, p.Done, p.Next = strings.TrimSpace(p.Now), strings.TrimSpace(p.Done), strings.TrimSpace(p.Next)
	var missing []string
	if p.Now == "" {
		missing = append(missing, "now (where things stand, in one or two lines)")
	}
	if p.Next == "" && !over {
		missing = append(missing, "next (what happens next)")
	}
	if len(missing) > 0 {
		return fmt.Errorf(`%w: a report needs %s. Example: {"now":"Comparing the two drafts","done":"Both drafts written","next":"Pick one and send it for review"}`,
			ErrInvalidInput, strings.Join(missing, " and "))
	}
	seen := map[string]bool{}
	for _, m := range p.Metrics {
		if m == nil {
			return fmt.Errorf("%w: a metric cannot be null", ErrInvalidInput)
		}
		m.Name, m.Unit = strings.TrimSpace(m.Name), strings.TrimSpace(m.Unit)
		if m.Name == "" || m.Value == nil || seen[m.Name] {
			return fmt.Errorf(`%w: each metric needs its own name and a number, e.g. {"name":"Reviewed pages","value":12,"unit":"pages"}`, ErrInvalidInput)
		}
		seen[m.Name] = true
	}
	return nil
}

func workOver(status string) bool { return status == WorkDone || status == WorkCancelled }

// checkWorkNote: people act on the note, so a task cannot stop without one.
func checkWorkNote(status, note string) error {
	if (status == WorkBlocked || status == WorkNeedsDecision) && note == "" {
		return fmt.Errorf("%w: status %s needs status_note (blocked: why it is stopped; needs_decision: the question and the choices)", ErrInvalidInput, status)
	}
	return nil
}

// checkWaitingFor: stopped work is listed by who can get it moving again.
func checkWaitingFor(status, who string) error {
	if status == WorkBlocked && who == "" {
		return fmt.Errorf(`%w: status blocked needs waiting_for: the short name of the person or thing it waits for, the same each time, e.g. "waiting_for":"Bob" (the reason goes in status_note)`, ErrInvalidInput)
	}
	if status != WorkBlocked && who != "" {
		return fmt.Errorf("%w: waiting_for goes with status blocked", ErrInvalidInput)
	}
	return nil
}

// checkDecision: a decision belongs to needs_decision and only there.
func checkDecision(status string, d *WorkDecision) error {
	if status == WorkNeedsDecision {
		return d.check()
	}
	if d != nil {
		return fmt.Errorf("%w: decision goes with status needs_decision", ErrInvalidInput)
	}
	return nil
}

// WorkTaskPatch changes only the non-nil fields. The progress report is
// recorded in the same transaction; it is required when the status or its
// note changes.
type WorkTaskPatch struct {
	Title       *string       `json:"title"`
	Description *string       `json:"description"`
	DoneWhen    *string       `json:"done_when"`
	Status      *string       `json:"status"`
	StatusNote  *string       `json:"status_note"`
	WaitingFor  *string       `json:"waiting_for"`
	Decision    *WorkDecision `json:"decision"`
	Assignee    *string       `json:"assignee"`
	DueOn       *string       `json:"due_on"`
	WorkProgress
}

// WorkReport is one append-only progress record.
type WorkReport struct {
	ID        int64  `json:"id"`
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id,omitempty"`
	TaskTitle string `json:"task_title,omitempty"`
	SpaceID   string `json:"space_id"`
	WorkProgress
	StatusNote string `json:"status_note,omitempty"` // the task's note as of this report
	// Question and Decision: what was being asked, on the report that asks
	// (Decision only) and on the one that moves the task on.
	Question   string        `json:"question,omitempty"`
	Decision   *WorkDecision `json:"decision,omitempty"`
	FromStatus string        `json:"from_status,omitempty"`
	ToStatus   string        `json:"to_status,omitempty"`
	CreatedBy  string        `json:"created_by"`
	CreatedAt  time.Time     `json:"created_at"`
}

// WorkArtifact is an output: exactly one of URL / AttachmentID is set.
type WorkArtifact struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	TaskID       string    `json:"task_id,omitempty"`
	SpaceID      string    `json:"space_id"`
	Title        string    `json:"title"`
	URL          string    `json:"url,omitempty"`
	AttachmentID string    `json:"attachment_id,omitempty"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// WorkProject is one project on the board, with real counts over the
// tasks the viewer can see (never a self-reported percentage).
type WorkProject struct {
	ProjectID string         `json:"project_id"`
	Name      string         `json:"name"`
	State     string         `json:"state"` // active | done
	Goal      string         `json:"goal"`
	Repos     []string       `json:"repos"` // "owner/name", besides one named like the project
	Counts    map[string]int `json:"counts"`
	Done      int            `json:"done"`
	Total     int            `json:"total"` // cancelled tasks excluded
	// Open holds the unfinished tasks, needs_decision and blocked first.
	Open           []*WorkTask `json:"open_tasks"`
	Tasks          []*WorkTask `json:"-"` // every visible task
	LastReport     *WorkReport `json:"last_report,omitempty"`
	LastActivityAt *time.Time  `json:"last_activity_at,omitempty"`
}

// WorkFilter narrows the list calls; zero fields do not filter.
type WorkFilter struct {
	ProjectID string
	TaskID    string
	Status    string
	Assignee  string
	Limit     int
}

// limit: a negative Limit means all rows (SQLite's LIMIT -1), for callers
// that count.
func (f WorkFilter) limit() int {
	if f.Limit < 0 {
		return -1
	}
	if f.Limit == 0 || f.Limit > 500 {
		return 500
	}
	return f.Limit
}

// workWhere builds the WHERE clause shared by the list queries; alias is
// a compile-time constant.
func workWhere(ctx context.Context, alias string, eq [][2]string) (string, []any) {
	conds, args := []string{"1=1"}, []any{}
	for _, c := range eq {
		if c[1] != "" {
			conds = append(conds, c[0]+" = ?")
			args = append(args, c[1])
		}
	}
	if cond, condArgs := spaceCond(ctx, alias); cond != "" {
		conds = append(conds, cond)
		args = append(args, condArgs...)
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func validDueOn(d string) error {
	if d == "" {
		return nil
	}
	if _, err := time.Parse("2006-01-02", d); err != nil {
		return fmt.Errorf("%w: due_on must be YYYY-MM-DD", ErrInvalidInput)
	}
	return nil
}

func ptrs[T any](vals []T) []*T {
	out := make([]*T, len(vals))
	for i := range vals {
		out[i] = &vals[i]
	}
	return out
}

func (s *Store) requireProject(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("%w: project_id required", ErrInvalidInput)
	}
	if _, err := s.GetProject(ctx, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: project %q does not exist", ErrInvalidInput, id)
		}
		return err
	}
	return nil
}

// ---- projects on the board -------------------------------------------

// SetWorkProject puts a project on the board or changes its state / goal.
// nil leaves a field as it is.
func (s *Store) SetWorkProject(ctx context.Context, projectID string, state, goal *string) error {
	if err := s.requireProject(ctx, projectID); err != nil {
		return err
	}
	if state != nil && *state != "active" && *state != "done" {
		return fmt.Errorf("%w: state must be active or done", ErrInvalidInput)
	}
	if goal != nil && strings.TrimSpace(*goal) == "" {
		goal = nil
	}
	if goal == nil {
		if err := s.requireWorkGoal(ctx, projectID); err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO work_projects(project_id, state, goal)
		VALUES (?1, COALESCE(?2, 'active'), COALESCE(?3, ''))
		ON CONFLICT(project_id) DO UPDATE
		   SET state = COALESCE(?2, state), goal = COALESCE(?3, goal)`,
		projectID, state, goal)
	return translateErr(err)
}

// requireWorkGoal refuses to go on until the project says what it is for.
func (s *Store) requireWorkGoal(ctx context.Context, projectID string) error {
	var goal string
	err := s.db.QueryRowContext(ctx, `SELECT goal FROM work_projects WHERE project_id = ?`, projectID).Scan(&goal)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return translateErr(err)
	}
	if goal == "" {
		return fmt.Errorf(`%w: project %q has no goal yet. Set it first: PUT /v1/work/projects/%s {"goal":"who will be able to do what when this is finished"}`,
			ErrInvalidInput, projectID, projectID)
	}
	return nil
}

// ListWorkProjects returns the board: active projects first, each with
// its counts, unfinished tasks and last report.
func (s *Store) ListWorkProjects(ctx context.Context) ([]*WorkProject, error) {
	return s.workProjects(ctx, "")
}

// GetWorkProject returns one project's board row. A project that exists
// but is not on the board yet comes back with an empty State.
func (s *Store) GetWorkProject(ctx context.Context, projectID string) (*WorkProject, error) {
	ps, err := s.workProjects(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, ErrNotFound
	}
	return ps[0], nil
}

func (s *Store) workProjects(ctx context.Context, only string) ([]*WorkProject, error) {
	q := `SELECT p.id, p.name, COALESCE(w.state,''), COALESCE(w.goal,''), COALESCE(w.repos,'[]')
	        FROM projects p LEFT JOIN work_projects w ON w.project_id = p.id`
	var args []any
	if only != "" {
		q += ` WHERE p.id = ?`
		args = append(args, only)
	} else {
		q += ` WHERE w.project_id IS NOT NULL`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY w.state, p.name`, args...)
	if err != nil {
		return nil, translateErr(err)
	}
	vals, err := mapRows[WorkProject](rows, func(r rowScanner, p *WorkProject) error {
		var repos string
		if err := r.Scan(&p.ProjectID, &p.Name, &p.State, &p.Goal, &repos); err != nil {
			return err
		}
		return json.Unmarshal([]byte(repos), &p.Repos)
	})
	if err != nil {
		return nil, err
	}
	out := ptrs(vals)
	for _, p := range out {
		if err := s.fillWorkProject(ctx, p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) fillWorkProject(ctx context.Context, p *WorkProject) error {
	p.Counts = map[string]int{}
	p.Open = []*WorkTask{}
	where, args := workWhere(ctx, "t", [][2]string{{"t.project_id", p.ProjectID}})
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.status, COUNT(*) FROM work_tasks t`+where+` GROUP BY t.status`, args...)
	if err != nil {
		return translateErr(err)
	}
	type count struct {
		status string
		n      int
	}
	counts, err := mapRows[count](rows, func(r rowScanner, c *count) error { return r.Scan(&c.status, &c.n) })
	if err != nil {
		return err
	}
	for _, c := range counts {
		p.Counts[c.status] = c.n
		if c.status != WorkCancelled {
			p.Total += c.n
		}
	}
	p.Done = p.Counts[WorkDone]

	tasks, err := s.ListWorkTasks(ctx, WorkFilter{ProjectID: p.ProjectID, Limit: -1})
	if err != nil {
		return err
	}
	p.Tasks = tasks
	touch := func(t time.Time) {
		if p.LastActivityAt == nil || t.After(*p.LastActivityAt) {
			p.LastActivityAt = &t
		}
	}
	for _, t := range tasks {
		touch(t.UpdatedAt)
		if !workOver(t.Status) {
			p.Open = append(p.Open, t)
		}
	}
	reports, err := s.ListWorkReports(ctx, WorkFilter{ProjectID: p.ProjectID, Limit: 1})
	if err != nil {
		return err
	}
	if len(reports) > 0 {
		p.LastReport = reports[0]
		touch(reports[0].CreatedAt)
	}
	return nil
}

// ---- tasks -----------------------------------------------------------

const workTaskCols = `t.id, t.project_id, t.space_id, t.title, t.description, t.done_when, t.status, t.status_note,
	t.assignee, t.due_on, t.created_by, t.created_at, t.updated_at, t.completed_at, t.asked_by, t.decision, t.waiting_for`

// workTaskDst lists the scan targets matching workTaskCols.
func workTaskDst(t *WorkTask) []any {
	return []any{&t.ID, &t.ProjectID, &t.SpaceID, &t.Title, &t.Description, &t.DoneWhen, &t.Status, &t.StatusNote,
		&t.Assignee, &t.DueOn, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt, &t.CompletedAt, &t.AskedBy, decisionDst{&t.Decision}, &t.WaitingFor}
}

// CreateWorkTask adds a task and puts its project on the board (active).
func (s *Store) CreateWorkTask(ctx context.Context, t *WorkTask) (*WorkTask, error) {
	t.Title, t.Description = strings.TrimSpace(t.Title), strings.TrimSpace(t.Description)
	t.DoneWhen, t.StatusNote, t.WaitingFor = strings.TrimSpace(t.DoneWhen), strings.TrimSpace(t.StatusNote), strings.TrimSpace(t.WaitingFor)
	var missing []string
	for _, f := range [][2]string{
		{t.Title, "title"}, {t.Description, "description (what it is for)"}, {t.DoneWhen, "done_when (how to tell it is finished)"},
	} {
		if f[0] == "" {
			missing = append(missing, f[1])
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf(`%w: a task needs %s. Example: {"title":"Compare suppliers","description":"To choose who prints the brochure","done_when":"Three quotes are side by side in one table"}`,
			ErrInvalidInput, strings.Join(missing, ", "))
	}
	if t.Status == "" {
		t.Status = WorkTodo
	}
	if !validWorkStatus(t.Status) {
		return nil, fmt.Errorf("%w: status must be one of: %s", ErrInvalidInput, strings.Join(WorkStatuses, ", "))
	}
	if err := validDueOn(t.DueOn); err != nil {
		return nil, err
	}
	if err := checkWorkNote(t.Status, t.StatusNote); err != nil {
		return nil, err
	}
	if err := checkWaitingFor(t.Status, t.WaitingFor); err != nil {
		return nil, err
	}
	if err := checkDecision(t.Status, t.Decision); err != nil {
		return nil, err
	}
	if t.Decision != nil {
		t.Decision.By = t.CreatedBy
	}
	if err := s.requireProject(ctx, t.ProjectID); err != nil {
		return nil, err
	}
	if err := s.requireWorkGoal(ctx, t.ProjectID); err != nil {
		return nil, err
	}
	if t.SpaceID == "" {
		t.SpaceID = SpaceInternal
	}
	if err := requireVisibleSpace(ctx, s.db, t.SpaceID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var completed *time.Time
	if t.Status == WorkDone {
		completed = &now
	}
	id := newLibrarianID("wt")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO work_tasks(id, project_id, space_id, title, description, done_when, status, status_note,
		                       assignee, due_on, created_by, created_at, updated_at, completed_at, asked_by, decision, waiting_for)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, t.ProjectID, t.SpaceID, t.Title, t.Description, t.DoneWhen, t.Status, t.StatusNote,
		t.Assignee, t.DueOn, t.CreatedBy, now, now, completed, t.CreatedBy, t.Decision.column(), t.WaitingFor); err != nil {
		return nil, translateErr(err)
	}
	if workOver(t.Status) {
		// Recording past work must not reopen a finished project.
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO work_projects(project_id) VALUES (?)`, t.ProjectID)
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO work_projects(project_id) VALUES (?)
			ON CONFLICT(project_id) DO UPDATE SET state = 'active'`, t.ProjectID)
	}
	if err != nil {
		return nil, translateErr(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetWorkTask(ctx, id)
}

// GetWorkTask returns one visible task.
func (s *Store) GetWorkTask(ctx context.Context, id string) (*WorkTask, error) {
	return getWorkTask(ctx, s.db, id)
}

func getWorkTask(ctx context.Context, q queryRower, id string) (*WorkTask, error) {
	if id == "" {
		return nil, ErrNotFound
	}
	where, args := workWhere(ctx, "t", [][2]string{{"t.id", id}})
	var t WorkTask
	if err := q.QueryRowContext(ctx, `SELECT `+workTaskCols+` FROM work_tasks t`+where, args...).Scan(workTaskDst(&t)...); err != nil {
		return nil, translateErr(err)
	}
	return &t, nil
}

// ListWorkTasks lists visible tasks: needs_decision, blocked, doing,
// todo, done, cancelled; most recently touched first within a status.
// Each comes with its last report.
func (s *Store) ListWorkTasks(ctx context.Context, f WorkFilter) ([]*WorkTask, error) {
	where, args := workWhere(ctx, "t", [][2]string{
		{"t.project_id", f.ProjectID}, {"t.status", f.Status}, {"t.assignee", f.Assignee}})
	order := " ORDER BY CASE t.status"
	for i, st := range WorkStatuses {
		order += fmt.Sprintf(" WHEN '%s' THEN %d", st, i)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+workTaskCols+` FROM work_tasks t`+where+
		order+` END, t.updated_at DESC, t.id LIMIT ?`, append(args, f.limit())...)
	if err != nil {
		return nil, translateErr(err)
	}
	vals, err := mapRows[WorkTask](rows, func(r rowScanner, t *WorkTask) error { return r.Scan(workTaskDst(t)...) })
	if err != nil {
		return nil, err
	}
	tasks := ptrs(vals)
	byID := make(map[string]*WorkTask, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	where, args = workWhere(ctx, "r", [][2]string{{"r.project_id", f.ProjectID}})
	last, err := s.workReports(ctx, where+` AND r.id IN (SELECT MAX(id) FROM work_reports WHERE body != '' GROUP BY task_id)`, args, -1)
	if err != nil {
		return nil, err
	}
	for _, r := range last {
		if t := byID[r.TaskID]; t != nil {
			t.LastReport = r
		}
	}
	return tasks, nil
}

// UpdateWorkTask applies a patch and appends its report to the log in the
// same transaction.
func (s *Store) UpdateWorkTask(ctx context.Context, id, by string, p WorkTaskPatch) (*WorkTask, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	t, err := getWorkTask(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	from, oldNote, oldDecision := t.Status, t.StatusNote, t.Decision
	for _, f := range []struct{ dst, src *string }{
		{&t.Title, p.Title}, {&t.Description, p.Description}, {&t.DoneWhen, p.DoneWhen}, {&t.Status, p.Status},
		{&t.StatusNote, p.StatusNote}, {&t.WaitingFor, p.WaitingFor}, {&t.Assignee, p.Assignee}, {&t.DueOn, p.DueOn},
	} {
		if f.src != nil {
			*f.dst = strings.TrimSpace(*f.src)
		}
	}
	// A task from before the fixed format may lack the last two; it only
	// has to keep what it has.
	if t.Title == "" || (p.Description != nil && t.Description == "") || (p.DoneWhen != nil && t.DoneWhen == "") {
		return nil, fmt.Errorf("%w: title, description and done_when cannot be emptied", ErrInvalidInput)
	}
	if !validWorkStatus(t.Status) {
		return nil, fmt.Errorf("%w: status must be one of: %s", ErrInvalidInput, strings.Join(WorkStatuses, ", "))
	}
	if err := validDueOn(t.DueOn); err != nil {
		return nil, err
	}
	changed := t.Status != from
	if changed && p.StatusNote == nil {
		t.StatusNote = "" // the note explained the previous status
	}
	if changed && p.WaitingFor == nil {
		t.WaitingFor = ""
	}
	if changed {
		t.Decision = nil
	}
	if p.Decision != nil {
		t.Decision = p.Decision
		t.Decision.By = by
	}
	if err := checkWorkNote(t.Status, t.StatusNote); err != nil {
		return nil, err
	}
	asking := changed || t.StatusNote != oldNote || t.Decision.column() != oldDecision.column()
	reporting := asking || !p.WorkProgress.empty()
	// Filling it in on work stopped earlier is an edit, not a report.
	if reporting || p.WaitingFor != nil {
		if err := checkWaitingFor(t.Status, t.WaitingFor); err != nil {
			return nil, err
		}
	}
	if reporting {
		// Also on a question from before the format: the next report on it
		// has to complete it.
		if err := checkDecision(t.Status, t.Decision); err != nil {
			return nil, err
		}
		if err := p.WorkProgress.check(workOver(t.Status)); err != nil {
			return nil, err
		}
	}
	// Adding material to someone's question does not take it over: the
	// answer still goes to the one who asked.
	if t.Status == WorkNeedsDecision && (changed || t.StatusNote != oldNote) {
		t.AskedBy = by
	}
	now := time.Now().UTC()
	if t.Status != WorkDone {
		t.CompletedAt = nil
	} else if changed {
		t.CompletedAt = &now
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE work_tasks SET title = ?, description = ?, done_when = ?, status = ?, status_note = ?, assignee = ?,
		       due_on = ?, updated_at = ?, completed_at = ?, asked_by = ?, decision = ?, waiting_for = ? WHERE id = ?`,
		t.Title, t.Description, t.DoneWhen, t.Status, t.StatusNote, t.Assignee, t.DueOn, now, t.CompletedAt, t.AskedBy, t.Decision.column(), t.WaitingFor, id); err != nil {
		return nil, translateErr(err)
	}
	if reporting {
		r := &WorkReport{ProjectID: t.ProjectID, TaskID: id, SpaceID: t.SpaceID, WorkProgress: p.WorkProgress, StatusNote: t.StatusNote, CreatedBy: by, CreatedAt: now}
		if changed {
			r.FromStatus, r.ToStatus = from, t.Status
		}
		if asking {
			r.Decision = t.Decision
		}
		if changed && from == WorkNeedsDecision {
			r.Question, r.Decision = oldNote, oldDecision
		}
		if err := insertWorkReport(ctx, tx, r); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetWorkTask(ctx, id)
}

// ---- reports ---------------------------------------------------------

func insertWorkReport(ctx context.Context, tx *sql.Tx, r *WorkReport) error {
	res, err := tx.ExecContext(ctx, `
		INSERT INTO work_reports(project_id, task_id, space_id, body, done_items, next_step, status_note, question, decision, from_status, to_status, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ProjectID, nullable(r.TaskID), r.SpaceID, r.Now, r.Done, r.Next, r.StatusNote, r.Question, r.Decision.column(), r.FromStatus, r.ToStatus, r.CreatedBy, r.CreatedAt)
	if err != nil {
		return translateErr(err)
	}
	if r.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	for _, m := range r.Metrics {
		if _, err := tx.ExecContext(ctx, `INSERT INTO work_metrics(report_id, name, value, unit) VALUES (?, ?, ?, ?)`,
			r.ID, m.Name, *m.Value, m.Unit); err != nil {
			return translateErr(err)
		}
	}
	return nil
}

// resolveWorkTarget pins a report / artifact to its project and space:
// the task's own when task_id is given, else the caller's choice.
func (s *Store) resolveWorkTarget(ctx context.Context, taskID string, projectID, spaceID *string) error {
	if taskID != "" {
		t, err := s.GetWorkTask(ctx, taskID)
		if err != nil {
			return err
		}
		if *projectID != "" && *projectID != t.ProjectID {
			return fmt.Errorf("%w: task belongs to another project", ErrInvalidInput)
		}
		if *spaceID != "" && *spaceID != t.SpaceID {
			return fmt.Errorf("%w: a report or artifact uses its task's space", ErrInvalidInput)
		}
		*projectID, *spaceID = t.ProjectID, t.SpaceID
		return nil
	}
	if err := s.requireProject(ctx, *projectID); err != nil {
		return err
	}
	if *spaceID == "" {
		*spaceID = SpaceInternal
	}
	return requireVisibleSpace(ctx, s.db, *spaceID)
}

// AddWorkReport appends a report about a task or a whole project. To
// change a task's status along with the text, use UpdateWorkTask.
func (s *Store) AddWorkReport(ctx context.Context, r *WorkReport) error {
	if err := s.resolveWorkTarget(ctx, r.TaskID, &r.ProjectID, &r.SpaceID); err != nil {
		return err
	}
	over := false
	if r.TaskID != "" {
		t, err := s.GetWorkTask(ctx, r.TaskID)
		if err != nil {
			return err
		}
		over = workOver(t.Status)
	} else {
		p, err := s.GetWorkProject(ctx, r.ProjectID)
		if err != nil {
			return err
		}
		over = p.State == "done"
	}
	if err := r.WorkProgress.check(over); err != nil {
		return err
	}
	r.CreatedAt = time.Now().UTC()
	return s.workWrite(ctx, r.ProjectID, r.TaskID, r.CreatedAt, func(tx *sql.Tx) error {
		return insertWorkReport(ctx, tx, r)
	})
}

// workWrite runs fn in a transaction that also puts the project on the
// board (without reopening a finished one) and marks the task touched.
func (s *Store) workWrite(ctx context.Context, projectID, taskID string, now time.Time, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO work_projects(project_id) VALUES (?)`, projectID); err != nil {
		return translateErr(err)
	}
	if taskID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE work_tasks SET updated_at = ? WHERE id = ?`, now, taskID); err != nil {
			return translateErr(err)
		}
	}
	return tx.Commit()
}

// ListWorkReports lists visible reports, newest first.
func (s *Store) ListWorkReports(ctx context.Context, f WorkFilter) ([]*WorkReport, error) {
	where, args := workWhere(ctx, "r", [][2]string{{"r.project_id", f.ProjectID}, {"r.task_id", f.TaskID}})
	return s.workReports(ctx, where, args, f.limit())
}

func (s *Store) workReports(ctx context.Context, where string, args []any, limit int) ([]*WorkReport, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.project_id, COALESCE(r.task_id,''), COALESCE(t.title,''), r.space_id, r.body, r.done_items, r.next_step, r.status_note, r.question, r.decision,
		       r.from_status, r.to_status, r.created_by, r.created_at
		  FROM work_reports r LEFT JOIN work_tasks t ON t.id = r.task_id`+where+`
		 ORDER BY r.id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, translateErr(err)
	}
	vals, err := mapRows[WorkReport](rows, func(c rowScanner, r *WorkReport) error {
		return c.Scan(&r.ID, &r.ProjectID, &r.TaskID, &r.TaskTitle, &r.SpaceID, &r.Now, &r.Done, &r.Next, &r.StatusNote, &r.Question, decisionDst{&r.Decision},
			&r.FromStatus, &r.ToStatus, &r.CreatedBy, &r.CreatedAt)
	})
	if err != nil || len(vals) == 0 {
		return ptrs(vals), err
	}
	out := ptrs(vals)
	byID := make(map[int64]*WorkReport, len(out))
	for _, r := range out {
		byID[r.ID] = r
	}
	// Newest first, so the range spans exactly the reports just read;
	// numbers of rows outside the result are dropped by the lookup.
	mrows, err := s.db.QueryContext(ctx, `SELECT report_id, name, value, unit FROM work_metrics
		WHERE report_id BETWEEN ? AND ? ORDER BY report_id, rowid`, out[len(out)-1].ID, out[0].ID)
	if err != nil {
		return nil, translateErr(err)
	}
	type row struct {
		id int64
		m  WorkMetric
	}
	ms, err := mapRows[row](mrows, func(c rowScanner, x *row) error { return c.Scan(&x.id, &x.m.Name, &x.m.Value, &x.m.Unit) })
	if err != nil {
		return nil, err
	}
	for i := range ms {
		if r := byID[ms[i].id]; r != nil {
			r.Metrics = append(r.Metrics, &ms[i].m)
		}
	}
	return out, nil
}

// ---- artifacts -------------------------------------------------------

// AddWorkArtifact registers a link or an already uploaded attachment.
// The attachment must be visible and live in the artifact's space.
func (s *Store) AddWorkArtifact(ctx context.Context, a *WorkArtifact) error {
	a.Title, a.URL = strings.TrimSpace(a.Title), strings.TrimSpace(a.URL)
	if a.Title == "" {
		return fmt.Errorf("%w: title required", ErrInvalidInput)
	}
	if (a.URL == "") == (a.AttachmentID == "") {
		return fmt.Errorf("%w: give exactly one of url or attachment_id", ErrInvalidInput)
	}
	if a.URL != "" {
		u, err := url.Parse(a.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%w: url must be an http(s) address", ErrInvalidInput)
		}
	}
	if err := s.resolveWorkTarget(ctx, a.TaskID, &a.ProjectID, &a.SpaceID); err != nil {
		return err
	}
	if a.AttachmentID != "" {
		att, err := s.GetAttachment(ctx, a.AttachmentID)
		if err != nil {
			return err
		}
		if att.SpaceID != a.SpaceID {
			return fmt.Errorf("%w: the attachment must be uploaded to the artifact's own space", ErrInvalidInput)
		}
	}
	a.ID, a.CreatedAt = newLibrarianID("wa"), time.Now().UTC()
	return s.workWrite(ctx, a.ProjectID, a.TaskID, a.CreatedAt, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO work_artifacts(id, project_id, task_id, space_id, title, url, attachment_id, created_by, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			a.ID, a.ProjectID, nullable(a.TaskID), a.SpaceID, a.Title, a.URL, nullable(a.AttachmentID), a.CreatedBy, a.CreatedAt)
		return translateErr(err)
	})
}

const workArtifactSelect = `SELECT a.id, a.project_id, COALESCE(a.task_id,''), a.space_id, a.title, a.url,
	COALESCE(a.attachment_id,''), a.created_by, a.created_at FROM work_artifacts a`

func workArtifactDst(a *WorkArtifact) []any {
	return []any{&a.ID, &a.ProjectID, &a.TaskID, &a.SpaceID, &a.Title, &a.URL, &a.AttachmentID, &a.CreatedBy, &a.CreatedAt}
}

// GetWorkArtifact returns one visible artifact.
func (s *Store) GetWorkArtifact(ctx context.Context, id string) (*WorkArtifact, error) {
	if id == "" {
		return nil, ErrNotFound
	}
	where, args := workWhere(ctx, "a", [][2]string{{"a.id", id}})
	var a WorkArtifact
	if err := s.db.QueryRowContext(ctx, workArtifactSelect+where, args...).Scan(workArtifactDst(&a)...); err != nil {
		return nil, translateErr(err)
	}
	return &a, nil
}

// ListWorkArtifacts lists visible artifacts, newest first.
func (s *Store) ListWorkArtifacts(ctx context.Context, f WorkFilter) ([]*WorkArtifact, error) {
	where, args := workWhere(ctx, "a", [][2]string{{"a.project_id", f.ProjectID}, {"a.task_id", f.TaskID}})
	rows, err := s.db.QueryContext(ctx, workArtifactSelect+where+` ORDER BY a.created_at DESC, a.id LIMIT ?`, append(args, f.limit())...)
	if err != nil {
		return nil, translateErr(err)
	}
	vals, err := mapRows[WorkArtifact](rows, func(r rowScanner, a *WorkArtifact) error { return r.Scan(workArtifactDst(a)...) })
	return ptrs(vals), err
}

// DeleteWorkArtifact removes a mistaken registration. The linked document
// or uploaded attachment itself is untouched.
func (s *Store) DeleteWorkArtifact(ctx context.Context, id string) error {
	if err := requireVisibleAggregate(ctx, s.db, "work_artifacts", id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM work_artifacts WHERE id = ?`, id)
	return translateErr(err)
}
