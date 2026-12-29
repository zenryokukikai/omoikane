package store

import (
	"context"
	"errors"
	"testing"
)

func TestWorkLifecycle(t *testing.T) {
	st, ctx := newTestStore(t), context.Background()
	if err := st.CreateProject(ctx, &Project{ID: "p-work", Name: "Work"}); err != nil {
		t.Fatal(err)
	}
	if ps, _ := st.ListWorkProjects(ctx); len(ps) != 0 {
		t.Fatalf("a project with no work must stay off the board: %+v", ps)
	}
	add := func(title, status string) *WorkTask {
		t.Helper()
		task, err := st.CreateWorkTask(ctx, &WorkTask{ProjectID: "p-work", Title: title, Status: status, CreatedBy: "a"})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	a := add("a", "")
	add("b", WorkDone)
	add("c", WorkCancelled)

	str := func(s string) *string { return &s }
	got, err := st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Status: str(WorkNeedsDecision), StatusNote: str("A or B?")})
	if err != nil || got.StatusNote != "A or B?" {
		t.Fatalf("update: %+v %v", got, err)
	}
	// Leaving the state drops its reason; an edit alone adds no report.
	got, err = st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Status: str(WorkDoing), Report: "chose A"})
	if err != nil || got.StatusNote != "" {
		t.Fatalf("stale note kept: %+v %v", got, err)
	}
	if _, err = st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Assignee: str("carol")}); err != nil {
		t.Fatal(err)
	}
	reports, err := st.ListWorkReports(ctx, WorkFilter{TaskID: a.ID})
	if err != nil || len(reports) != 2 {
		t.Fatalf("reports: %+v %v", reports, err)
	}
	if r := reports[0]; r.Body != "chose A" || r.FromStatus != WorkNeedsDecision || r.ToStatus != WorkDoing || r.CreatedBy != "bob" {
		t.Fatalf("latest report: %+v", r)
	}

	p, err := st.GetWorkProject(ctx, "p-work")
	if err != nil {
		t.Fatal(err)
	}
	if p.Done != 1 || p.Total != 2 || len(p.Open) != 1 || p.State != "active" || p.LastReport == nil || p.LastActivityAt == nil {
		t.Fatalf("overview: %+v", p)
	}

	// Done and back again: completed_at follows the status.
	got, _ = st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Status: str(WorkDone)})
	if got.CompletedAt == nil {
		t.Fatal("completed_at missing")
	}
	// A report on a finished project does not reopen it; a new open task does.
	if err := st.SetWorkProject(ctx, "p-work", str("done"), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.AddWorkReport(ctx, &WorkReport{ProjectID: "p-work", Body: "wrap-up", CreatedBy: "a"}); err != nil {
		t.Fatal(err)
	}
	if p, _ = st.GetWorkProject(ctx, "p-work"); p.State != "done" {
		t.Fatalf("report reopened the project: %+v", p)
	}
	add("d", "")
	if p, _ = st.GetWorkProject(ctx, "p-work"); p.State != "active" {
		t.Fatalf("new task must reopen the project: %+v", p)
	}
}

func TestWorkRejectsBadInput(t *testing.T) {
	st, ctx := newTestStore(t), context.Background()
	if err := st.CreateProject(ctx, &Project{ID: "p-work", Name: "Work"}); err != nil {
		t.Fatal(err)
	}
	for name, task := range map[string]WorkTask{
		"no title":   {ProjectID: "p-work"},
		"no project": {ProjectID: "nope", Title: "x"},
		"status":     {ProjectID: "p-work", Title: "x", Status: "90%"},
		"due":        {ProjectID: "p-work", Title: "x", DueOn: "tomorrow"},
	} {
		if _, err := st.CreateWorkTask(ctx, &task); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, a := range map[string]WorkArtifact{
		"neither": {ProjectID: "p-work", Title: "x"},
		"both":    {ProjectID: "p-work", Title: "x", URL: "https://example.com", AttachmentID: "a-1"},
		"scheme":  {ProjectID: "p-work", Title: "x", URL: "javascript:alert(1)"},
	} {
		if err := st.AddWorkArtifact(ctx, &a); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
