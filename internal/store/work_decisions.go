package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// WorkDecision is what a person needs to decide without asking back. The
// question itself is the task's status_note.
type WorkDecision struct {
	Who         string        `json:"who"` // user id or name of the person who decides
	Options     []*WorkOption `json:"options"`
	Recommend   string        `json:"recommend"` // label of one option
	Reason      string        `json:"reason"`
	IfUndecided string        `json:"if_undecided"`
	NeededBy    string        `json:"needed_by"` // YYYY-MM-DD, or "none"
	Evidence    []string      `json:"evidence"`  // links, entry ids, measured facts
	// By is the user who wrote this material, set by the server: it need
	// not be the one who asked (work_tasks.asked_by).
	By string `json:"by,omitempty"`
}

// WorkOption is one choice and what taking it means.
type WorkOption struct {
	Label  string `json:"label"`
	Effect string `json:"effect"`
}

const decisionExample = `{"who":"name of the person who decides","options":[{"label":"Printer A","effect":"30,000 yen, 5 days"},{"label":"Printer B","effect":"20,000 yen, 10 days"}],"recommend":"Printer B","reason":"Cheaper, and 10 days is still in time","if_undecided":"Nothing is printed for the event on the 31st","needed_by":"2026-01-15","evidence":["https://example.com/quotes"]}`

// check trims the decision and names everything missing at once.
func (d *WorkDecision) check() error {
	if d == nil {
		return fmt.Errorf("%w: needs_decision needs decision, so the person can choose without asking back (status_note is the question). Example: %s", ErrInvalidInput, decisionExample)
	}
	for _, s := range []*string{&d.Who, &d.Recommend, &d.Reason, &d.IfUndecided, &d.NeededBy} {
		*s = strings.TrimSpace(*s)
	}
	var missing []string
	need := func(ok bool, what string) {
		if !ok {
			missing = append(missing, what)
		}
	}
	need(d.Who != "", "who (the person who decides)")
	labels := map[string]bool{}
	complete := true
	for _, o := range d.Options {
		if o == nil {
			complete = false
			continue
		}
		o.Label, o.Effect = strings.TrimSpace(o.Label), strings.TrimSpace(o.Effect)
		complete = complete && o.Label != "" && o.Effect != "" && !labels[o.Label]
		labels[o.Label] = true
	}
	need(complete && len(d.Options) >= 2, "options (two or more, each with its own label and its effect)")
	need(d.Recommend != "" && labels[d.Recommend], "recommend (the label of one of the options)")
	need(d.Reason != "", "reason (why you recommend it)")
	need(d.IfUndecided != "", "if_undecided (what happens if nobody decides)")
	need(d.NeededBy == "none" || (d.NeededBy != "" && validDueOn(d.NeededBy) == nil), `needed_by (YYYY-MM-DD, or "none" if nothing depends on a date)`)
	ev := d.Evidence[:0:0]
	for _, e := range d.Evidence {
		if e = strings.TrimSpace(e); e != "" {
			ev = append(ev, e)
		}
	}
	d.Evidence = ev
	need(len(ev) > 0, "evidence (links, entry ids or measured facts the recommendation rests on)")
	if len(missing) > 0 {
		return fmt.Errorf("%w: decision needs %s. Example: %s", ErrInvalidInput, strings.Join(missing, "; "), decisionExample)
	}
	return nil
}

// Text joins the free text, for the secrets scan and link lookup.
func (d *WorkDecision) Text() string {
	if d == nil {
		return ""
	}
	parts := append([]string{d.Who, d.Recommend, d.Reason, d.IfUndecided, d.NeededBy}, d.Evidence...)
	for _, o := range d.Options {
		if o != nil {
			parts = append(parts, o.Label, o.Effect)
		}
	}
	return strings.Join(parts, "\n")
}

func (d *WorkDecision) offers(label string) bool {
	if d != nil {
		for _, o := range d.Options {
			if o.Label == label {
				return true
			}
		}
	}
	return false
}

func (d *WorkDecision) column() string {
	if d == nil {
		return ""
	}
	b, _ := json.Marshal(d) // strings only: cannot fail
	return string(b)
}

// decisionDst scans a decision column; the empty string is nil.
type decisionDst struct{ p **WorkDecision }

func (x decisionDst) Scan(v any) error {
	var s sql.NullString
	if err := s.Scan(v); err != nil {
		return err
	}
	*x.p = nil
	if s.String == "" {
		return nil
	}
	return json.Unmarshal([]byte(s.String), x.p)
}

// WorkDecided is one decision that was taken: through the answer box
// (Answer set) or by a report that moved the task on.
type WorkDecided struct {
	TaskID    string        `json:"task_id"`
	TaskTitle string        `json:"task_title"`
	ProjectID string        `json:"project_id"`
	Question  string        `json:"question"`
	Decision  *WorkDecision `json:"decision,omitempty"`
	Choice    string        `json:"choice,omitempty"`
	Text      string        `json:"text"` // the answer, or the report's "now"
	By        string        `json:"by"`
	At        time.Time     `json:"at"`
	Answer    *WorkAnswer   `json:"answer,omitempty"`
	// Task is where the work stands now, with its last report.
	Task *WorkTask `json:"task"`
}

// ListWorkDecided lists the decisions on visible tasks, newest first.
func (s *Store) ListWorkDecided(ctx context.Context, projectID string) ([]*WorkDecided, error) {
	tasks, err := s.ListWorkTasks(ctx, WorkFilter{ProjectID: projectID, Limit: -1})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*WorkTask, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	out := []*WorkDecided{}
	add := func(d *WorkDecided) {
		if d.Task = byID[d.TaskID]; d.Task != nil {
			d.TaskTitle, d.ProjectID = d.Task.Title, d.Task.ProjectID
			out = append(out, d)
		}
	}
	answers, err := s.ListWorkAnswers(ctx, WorkAnswerFilter{})
	if err != nil {
		return nil, err
	}
	for _, a := range answers {
		add(&WorkDecided{TaskID: a.TaskID, Question: a.Question, Decision: a.Decision, Choice: a.Choice,
			Text: a.Answer, By: a.AnsweredBy, At: a.AnsweredAt, Answer: a})
	}
	// An answer's own status change has no text, so nothing appears twice.
	where, args := workWhere(ctx, "r", [][2]string{{"r.project_id", projectID}, {"r.from_status", WorkNeedsDecision}})
	reports, err := s.workReports(ctx, where+` AND r.body != ''`, args, -1)
	if err != nil {
		return nil, err
	}
	for _, r := range reports {
		add(&WorkDecided{TaskID: r.TaskID, Question: r.Question, Decision: r.Decision, Text: r.Now, By: r.CreatedBy, At: r.CreatedAt})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

// ---- repositories of a project ---------------------------------------

var repoNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// SetWorkRepos replaces the repositories whose activity belongs to a
// project that is on the board.
func (s *Store) SetWorkRepos(ctx context.Context, projectID string, repos []string) error {
	out := []string{}
	for _, r := range repos {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		if !repoNameRE.MatchString(r) {
			return fmt.Errorf(`%w: repos must be "owner/name", got %q`, ErrInvalidInput, r)
		}
		out = append(out, r)
	}
	b, _ := json.Marshal(out)
	_, err := s.db.ExecContext(ctx, `UPDATE work_projects SET repos = ? WHERE project_id = ?`, string(b), projectID)
	return translateErr(err)
}

// ---- visits of the overview ------------------------------------------

// visitGap: page loads closer together than this are one visit, so a
// reload does not empty the list of changes.
const visitGap = 30 * time.Minute

// VisitOverview records a page load and returns when the reader's
// previous visit ended; a first visit looks back one day.
func (s *Store) VisitOverview(ctx context.Context, userID string, now time.Time) (time.Time, error) {
	var since, seen time.Time
	err := s.db.QueryRowContext(ctx, `SELECT since, seen_at FROM overview_visits WHERE user_id = ?`, userID).Scan(&since, &seen)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		since = now.Add(-24 * time.Hour)
	case err != nil:
		return since, translateErr(err)
	case now.Sub(seen) > visitGap:
		since = seen
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO overview_visits(user_id, since, seen_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET since = excluded.since, seen_at = excluded.seen_at`, userID, since.UTC(), now.UTC())
	return since, translateErr(err)
}
