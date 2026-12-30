package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// WorkAnswer is a person's answer to the question a task stopped on
// (migration 043). It is visible to whoever can see the task.
type WorkAnswer struct {
	ID         string        `json:"id"`
	TaskID     string        `json:"task_id"`
	TaskTitle  string        `json:"task_title"`
	ProjectID  string        `json:"project_id"`
	Question   string        `json:"question"`
	Answer     string        `json:"answer"`           // the choice, if any, then the comment
	Choice     string        `json:"choice,omitempty"` // label of the option taken
	Decision   *WorkDecision `json:"-"`                // what was put to the person
	AskedBy    string        `json:"asked_by"`
	AnsweredBy string        `json:"answered_by"`
	AnsweredAt time.Time     `json:"answered_at"`
	ReceivedBy string        `json:"received_by,omitempty"`
	ReceivedAt *time.Time    `json:"received_at,omitempty"`
}

// WorkAnswerFilter narrows ListWorkAnswers; zero fields do not filter.
type WorkAnswerFilter struct {
	ID      string
	TaskID  string
	AskedBy string
	Waiting bool // only answers nobody has acknowledged yet
}

// AnswerWorkTask records the answer and takes the task out of
// needs_decision, back to todo: nobody is working on it until the one who
// asked picks the answer up. question, when given, is what the answerer
// read; if the task asks something else by now the answer is refused.
func (s *Store) AnswerWorkTask(ctx context.Context, taskID, by, question, choice, answer string) (*WorkAnswer, error) {
	choice, answer = strings.TrimSpace(choice), strings.TrimSpace(answer)
	if choice == "" && answer == "" {
		return nil, fmt.Errorf("%w: choose an option or write an answer", ErrInvalidInput)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	t, err := getWorkTask(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != WorkNeedsDecision {
		return nil, fmt.Errorf("%w: this task is not waiting for a decision (status %s)", ErrInvalidInput, t.Status)
	}
	if question != "" && lf(question) != lf(t.StatusNote) {
		return nil, fmt.Errorf("%w: the question has changed since you read it; it is now: %s", ErrInvalidInput, t.StatusNote)
	}
	if choice != "" {
		if !t.Decision.offers(choice) {
			return nil, fmt.Errorf("%w: %q is not one of the options (any more)", ErrInvalidInput, choice)
		}
		answer = strings.TrimSpace(choice + "\n" + answer)
	}
	id, now := newLibrarianID("wd"), time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO work_answers(id, task_id, question, answer, asked_by, answered_by, answered_at, choice, decision)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, taskID, t.StatusNote, answer, t.AskedBy, by, now, choice, t.Decision.column()); err != nil {
		return nil, translateErr(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_tasks SET status = ?, status_note = '', decision = '', updated_at = ? WHERE id = ?`,
		WorkTodo, now, taskID); err != nil {
		return nil, translateErr(err)
	}
	if err := insertWorkReport(ctx, tx, &WorkReport{ProjectID: t.ProjectID, TaskID: taskID, SpaceID: t.SpaceID,
		FromStatus: WorkNeedsDecision, ToStatus: WorkTodo, CreatedBy: by, CreatedAt: now}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.getWorkAnswer(ctx, id)
}

// lf undoes what a round trip through an HTML form does to a text.
func lf(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

// ReceiveWorkAnswer acknowledges an answer, which ends its notice. The
// first receipt stands.
func (s *Store) ReceiveWorkAnswer(ctx context.Context, id, by string) (*WorkAnswer, error) {
	if _, err := s.getWorkAnswer(ctx, id); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE work_answers SET received_by = ?, received_at = ? WHERE id = ? AND received_at IS NULL`,
		by, time.Now().UTC(), id); err != nil {
		return nil, translateErr(err)
	}
	return s.getWorkAnswer(ctx, id)
}

func (s *Store) getWorkAnswer(ctx context.Context, id string) (*WorkAnswer, error) {
	if id == "" {
		return nil, ErrNotFound
	}
	as, err := s.ListWorkAnswers(ctx, WorkAnswerFilter{ID: id})
	if err != nil {
		return nil, err
	}
	if len(as) == 0 {
		return nil, ErrNotFound
	}
	return as[0], nil
}

// ListWorkAnswers lists answers on visible tasks, newest first.
func (s *Store) ListWorkAnswers(ctx context.Context, f WorkAnswerFilter) ([]*WorkAnswer, error) {
	where, args := workWhere(ctx, "t", [][2]string{{"a.id", f.ID}, {"a.task_id", f.TaskID}, {"a.asked_by", f.AskedBy}})
	if f.Waiting {
		where += " AND a.received_at IS NULL"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, a.task_id, t.title, t.project_id, a.question, a.answer, a.asked_by, a.answered_by, a.answered_at,
		       a.received_by, a.received_at, a.choice, a.decision
		  FROM work_answers a JOIN work_tasks t ON t.id = a.task_id`+where+` ORDER BY a.answered_at DESC, a.id`, args...)
	if err != nil {
		return nil, translateErr(err)
	}
	vals, err := mapRows[WorkAnswer](rows, func(r rowScanner, a *WorkAnswer) error {
		return r.Scan(&a.ID, &a.TaskID, &a.TaskTitle, &a.ProjectID, &a.Question, &a.Answer, &a.AskedBy, &a.AnsweredBy, &a.AnsweredAt,
			&a.ReceivedBy, &a.ReceivedAt, &a.Choice, decisionDst{&a.Decision})
	})
	return ptrs(vals), err
}
