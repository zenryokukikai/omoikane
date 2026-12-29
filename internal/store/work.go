package store

import (
	"context"
	"database/sql"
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
	ID          string     `json:"id"`
	ProjectID   string     `json:"project_id"`
	SpaceID     string     `json:"space_id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      string     `json:"status"`
	StatusNote  string     `json:"status_note"`
	Assignee    string     `json:"assignee"`
	DueOn       string     `json:"due_on"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// WorkTaskPatch changes only the non-nil fields. Report is optional text
// recorded in the same transaction.
type WorkTaskPatch struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Status      *string `json:"status"`
	StatusNote  *string `json:"status_note"`
	Assignee    *string `json:"assignee"`
	DueOn       *string `json:"due_on"`
	Report      string  `json:"report"`
}

// WorkReport is one append-only progress record.
type WorkReport struct {
	ID         int64     `json:"id"`
	ProjectID  string    `json:"project_id"`
	TaskID     string    `json:"task_id,omitempty"`
	TaskTitle  string    `json:"task_title,omitempty"`
	SpaceID    string    `json:"space_id"`
	Body       string    `json:"body"`
	FromStatus string    `json:"from_status,omitempty"`
	ToStatus   string    `json:"to_status,omitempty"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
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
	Counts    map[string]int `json:"counts"`
	Done      int            `json:"done"`
	Total     int            `json:"total"` // cancelled tasks excluded
	// Open holds the unfinished tasks, needs_decision and blocked first.
	Open           []*WorkTask `json:"open_tasks"`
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

func (f WorkFilter) limit() int {
	if f.Limit <= 0 || f.Limit > 500 {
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
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO work_projects(project_id, state, goal)
		VALUES (?1, COALESCE(?2, 'active'), COALESCE(?3, ''))
		ON CONFLICT(project_id) DO UPDATE
		   SET state = COALESCE(?2, state), goal = COALESCE(?3, goal)`,
		projectID, state, goal)
	return translateErr(err)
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
	q := `SELECT p.id, p.name, COALESCE(w.state,''), COALESCE(w.goal,'')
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
		return r.Scan(&p.ProjectID, &p.Name, &p.State, &p.Goal)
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

	tasks, err := s.ListWorkTasks(ctx, WorkFilter{ProjectID: p.ProjectID})
	if err != nil {
		return err
	}
	touch := func(t time.Time) {
		if p.LastActivityAt == nil || t.After(*p.LastActivityAt) {
			p.LastActivityAt = &t
		}
	}
	for _, t := range tasks {
		touch(t.UpdatedAt)
		if t.Status != WorkDone && t.Status != WorkCancelled {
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

const workTaskCols = `t.id, t.project_id, t.space_id, t.title, t.description, t.status, t.status_note,
	t.assignee, t.due_on, t.created_by, t.created_at, t.updated_at, t.completed_at`

// workTaskDst lists the scan targets matching workTaskCols.
func workTaskDst(t *WorkTask) []any {
	return []any{&t.ID, &t.ProjectID, &t.SpaceID, &t.Title, &t.Description, &t.Status, &t.StatusNote,
		&t.Assignee, &t.DueOn, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt, &t.CompletedAt}
}

// CreateWorkTask adds a task and puts its project on the board (active).
func (s *Store) CreateWorkTask(ctx context.Context, t *WorkTask) (*WorkTask, error) {
	t.Title = strings.TrimSpace(t.Title)
	if t.Title == "" {
		return nil, fmt.Errorf("%w: title required", ErrInvalidInput)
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
	if err := s.requireProject(ctx, t.ProjectID); err != nil {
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
		INSERT INTO work_tasks(id, project_id, space_id, title, description, status, status_note,
		                       assignee, due_on, created_by, created_at, updated_at, completed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, t.ProjectID, t.SpaceID, t.Title, t.Description, t.Status, t.StatusNote,
		t.Assignee, t.DueOn, t.CreatedBy, now, now, completed); err != nil {
		return nil, translateErr(err)
	}
	if t.Status == WorkDone || t.Status == WorkCancelled {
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
	return ptrs(vals), err
}

// UpdateWorkTask applies a patch. A status change, a changed status note
// or Report text is appended to the report log in the same transaction.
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
	from, oldNote := t.Status, t.StatusNote
	for _, f := range []struct{ dst, src *string }{
		{&t.Title, p.Title}, {&t.Description, p.Description}, {&t.Status, p.Status},
		{&t.StatusNote, p.StatusNote}, {&t.Assignee, p.Assignee}, {&t.DueOn, p.DueOn},
	} {
		if f.src != nil {
			*f.dst = strings.TrimSpace(*f.src)
		}
	}
	if t.Title == "" {
		return nil, fmt.Errorf("%w: title required", ErrInvalidInput)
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
	now := time.Now().UTC()
	if t.Status != WorkDone {
		t.CompletedAt = nil
	} else if changed {
		t.CompletedAt = &now
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE work_tasks SET title = ?, description = ?, status = ?, status_note = ?, assignee = ?,
		       due_on = ?, updated_at = ?, completed_at = ? WHERE id = ?`,
		t.Title, t.Description, t.Status, t.StatusNote, t.Assignee, t.DueOn, now, t.CompletedAt, id); err != nil {
		return nil, translateErr(err)
	}
	body := strings.TrimSpace(p.Report)
	if body == "" && t.StatusNote != oldNote {
		body = t.StatusNote
	}
	if changed || body != "" {
		r := &WorkReport{ProjectID: t.ProjectID, TaskID: id, SpaceID: t.SpaceID, Body: body, CreatedBy: by, CreatedAt: now}
		if changed {
			r.FromStatus, r.ToStatus = from, t.Status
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
		INSERT INTO work_reports(project_id, task_id, space_id, body, from_status, to_status, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ProjectID, nullable(r.TaskID), r.SpaceID, r.Body, r.FromStatus, r.ToStatus, r.CreatedBy, r.CreatedAt)
	if err != nil {
		return translateErr(err)
	}
	r.ID, err = res.LastInsertId()
	return err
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
	r.Body = strings.TrimSpace(r.Body)
	if r.Body == "" {
		return fmt.Errorf("%w: body required", ErrInvalidInput)
	}
	if err := s.resolveWorkTarget(ctx, r.TaskID, &r.ProjectID, &r.SpaceID); err != nil {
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
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.project_id, COALESCE(r.task_id,''), COALESCE(t.title,''), r.space_id, r.body,
		       r.from_status, r.to_status, r.created_by, r.created_at
		  FROM work_reports r LEFT JOIN work_tasks t ON t.id = r.task_id`+where+`
		 ORDER BY r.id DESC LIMIT ?`, append(args, f.limit())...)
	if err != nil {
		return nil, translateErr(err)
	}
	vals, err := mapRows[WorkReport](rows, func(c rowScanner, r *WorkReport) error {
		return c.Scan(&r.ID, &r.ProjectID, &r.TaskID, &r.TaskTitle, &r.SpaceID, &r.Body,
			&r.FromStatus, &r.ToStatus, &r.CreatedBy, &r.CreatedAt)
	})
	return ptrs(vals), err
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
