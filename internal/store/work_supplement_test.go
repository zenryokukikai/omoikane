package store

import (
	"context"
	"testing"
)

func TestSupplementKeepsTheAsker(t *testing.T) {
	s := newTestStore(t)
	ctx, str := context.Background(), func(v string) *string { return &v }
	if err := s.CreateProject(ctx, &Project{ID: "sup", Name: "sup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO work_projects(project_id, goal) VALUES ('sup','g')`); err != nil {
		t.Fatal(err)
	}
	d := func(reason string) *WorkDecision {
		return &WorkDecision{Who: "w", Options: []*WorkOption{{Label: "A", Effect: "a"}, {Label: "B", Effect: "b"}},
			Recommend: "A", Reason: reason, IfUndecided: "x", NeededBy: "none", Evidence: []string{"e"}, By: "forged"}
	}
	p := WorkProgress{Now: "n", Next: "n"}
	task, err := s.CreateWorkTask(ctx, &WorkTask{ProjectID: "sup", CreatedBy: "asker", Title: "t", Description: "d", DoneWhen: "w",
		Status: WorkNeedsDecision, StatusNote: "A or B?", Decision: d("first")})
	if err != nil {
		t.Fatal(err)
	}
	if task.Decision.By != "asker" || task.AskedBy != "asker" {
		t.Fatalf("created: %+v by %q", task.Decision, task.AskedBy)
	}
	if task, err = s.UpdateWorkTask(ctx, task.ID, "helper", WorkTaskPatch{Decision: d("better"), WorkProgress: p}); err != nil {
		t.Fatal(err)
	}
	if task.AskedBy != "asker" || task.Decision.By != "helper" {
		t.Errorf("supplemented: asked by %q, material by %q", task.AskedBy, task.Decision.By)
	}
	if task, err = s.UpdateWorkTask(ctx, task.ID, "helper", WorkTaskPatch{StatusNote: str("B or C?"), Decision: d("new"), WorkProgress: p}); err != nil {
		t.Fatal(err)
	}
	if task.AskedBy != "helper" {
		t.Errorf("a new question belongs to %q", task.AskedBy)
	}
}
