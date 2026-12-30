package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func testDecision() *WorkDecision {
	return &WorkDecision{Who: "carol", Recommend: "B", Reason: "cheaper", IfUndecided: "nothing ships", NeededBy: "2026-01-15",
		Evidence: []string{"https://example.com/q"}, Options: []*WorkOption{{Label: "A", Effect: "fast"}, {Label: "B", Effect: "cheap"}}}
}

func TestWorkDecisions(t *testing.T) {
	ctx, st := context.Background(), newTestStore(t)
	if err := st.CreateProject(ctx, &Project{ID: "p-dec", Name: "Dec"}); err != nil {
		t.Fatal(err)
	}
	goal := "g"
	if err := st.SetWorkProject(ctx, "p-dec", nil, &goal); err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	task, err := st.CreateWorkTask(ctx, &WorkTask{ProjectID: "p-dec", Title: "t", Description: "d", DoneWhen: "w", CreatedBy: "a"})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(d *WorkDecision) error {
		_, err := st.UpdateWorkTask(ctx, task.ID, "a", WorkTaskPatch{Status: str(WorkNeedsDecision), StatusNote: str("A or B?"), Decision: d,
			WorkProgress: WorkProgress{Now: "n", Next: "x"}})
		return err
	}
	// Everything missing is named at once; an unknown recommendation is refused.
	bad := testDecision()
	bad.Recommend, bad.IfUndecided, bad.Evidence = "C", " ", nil
	if err := ask(bad); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "recommend (") ||
		!strings.Contains(err.Error(), "if_undecided (") || !strings.Contains(err.Error(), "evidence (") {
		t.Fatalf("incomplete decision: %v", err)
	}
	if err := ask(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("no decision: %v", err)
	}
	if err := ask(testDecision()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AnswerWorkTask(ctx, task.ID, "carol", "", "C", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown choice: %v", err)
	}
	if a, err := st.AnswerWorkTask(ctx, task.ID, "carol", "A or B?", "A", "hurry"); err != nil || a.Answer != "A\nhurry" || a.Choice != "A" {
		t.Fatalf("answer: %+v %v", a, err)
	}
	if got, _ := st.GetWorkTask(ctx, task.ID); got.Status != WorkTodo || got.Decision != nil {
		t.Fatalf("after answer: %+v", got)
	}
	// Decided outside the answer box: the report that moves on is the record.
	if err := ask(testDecision()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateWorkTask(ctx, task.ID, "bob", WorkTaskPatch{Status: str(WorkDoing), WorkProgress: WorkProgress{Now: "B, by phone", Next: "x"}}); err != nil {
		t.Fatal(err)
	}
	ds, err := st.ListWorkDecided(ctx, "p-dec")
	if err != nil || len(ds) != 2 {
		t.Fatalf("decided: %+v %v", ds, err)
	}
	if d := ds[0]; d.Text != "B, by phone" || d.By != "bob" || d.Question != "A or B?" || d.Decision == nil || d.Task.Status != WorkDoing {
		t.Fatalf("by report: %+v", d)
	}
	if d := ds[1]; d.Choice != "A" || d.By != "carol" || d.Decision.Recommend != "B" || d.Answer == nil {
		t.Fatalf("by answer: %+v", d)
	}

	if err := st.SetWorkRepos(ctx, "p-dec", []string{"org/r", " "}); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.GetWorkProject(ctx, "p-dec"); len(p.Repos) != 1 || p.Repos[0] != "org/r" {
		t.Fatalf("repos: %+v", p)
	}
	if err := st.SetWorkRepos(ctx, "p-dec", []string{"just-a-name"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad repo: %v", err)
	}
}

func TestVisitOverview(t *testing.T) {
	ctx, st := context.Background(), newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	for _, c := range []struct{ at, want time.Duration }{
		{0, -24 * time.Hour},               // first visit: one day back
		{5 * time.Minute, -24 * time.Hour}, // reload: same visit
		{3 * time.Hour, 5 * time.Minute},   // next visit: since the last load
		{3*time.Hour + time.Minute, 5 * time.Minute},
	} {
		got, err := st.VisitOverview(ctx, "u", now.Add(c.at))
		if err != nil || !got.Equal(now.Add(c.want)) {
			t.Fatalf("at %v: got %v want %v (%v)", c.at, got, now.Add(c.want), err)
		}
	}
}
