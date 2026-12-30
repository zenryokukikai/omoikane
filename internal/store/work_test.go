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
	str := func(s string) *string { return &s }
	if _, err := st.CreateWorkTask(ctx, &WorkTask{ProjectID: "p-work", Title: "x", Description: "x", DoneWhen: "x"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("task accepted in a project without a goal: %v", err)
	}
	if ps, _ := st.ListWorkProjects(ctx); len(ps) != 0 {
		t.Fatalf("a project with no work must stay off the board: %+v", ps)
	}
	if err := st.SetWorkProject(ctx, "p-work", nil, str("goal")); err != nil {
		t.Fatal(err)
	}
	add := func(title, status string) *WorkTask {
		t.Helper()
		task, err := st.CreateWorkTask(ctx, &WorkTask{ProjectID: "p-work", Title: title, Description: "why", DoneWhen: "when", Status: status, CreatedBy: "a"})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	a := add("a", "")
	add("b", WorkDone)
	add("c", WorkCancelled)

	say := func(now, next string) WorkProgress { return WorkProgress{Now: now, Next: next} }
	got, err := st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Status: str(WorkNeedsDecision), StatusNote: str("A or B?"), Decision: testDecision(), WorkProgress: say("compared", "ask")})
	if err != nil || got.StatusNote != "A or B?" {
		t.Fatalf("update: %+v %v", got, err)
	}
	// Leaving the state drops its reason; an edit alone adds no report.
	got, err = st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Status: str(WorkDoing), WorkProgress: say("chose A", "build it")})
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
	if r := reports[0]; r.Now != "chose A" || r.Next != "build it" || r.FromStatus != WorkNeedsDecision || r.ToStatus != WorkDoing || r.CreatedBy != "bob" {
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
	got, _ = st.UpdateWorkTask(ctx, a.ID, "bob", WorkTaskPatch{Status: str(WorkDone), WorkProgress: say("finished", "")})
	if got.CompletedAt == nil {
		t.Fatal("completed_at missing")
	}
	// A report on a finished project does not reopen it; a new open task does.
	if err := st.SetWorkProject(ctx, "p-work", str("done"), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.AddWorkReport(ctx, &WorkReport{ProjectID: "p-work", WorkProgress: say("wrap-up", ""), CreatedBy: "a"}); err != nil {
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
	if err := st.SetWorkProject(ctx, "p-work", nil, func() *string { g := "goal"; return &g }()); err != nil {
		t.Fatal(err)
	}
	for name, task := range map[string]WorkTask{
		"no title":    {ProjectID: "p-work"},
		"no project":  {ProjectID: "nope", Title: "x", Description: "x", DoneWhen: "x"},
		"no purpose":  {ProjectID: "p-work", Title: "x", DoneWhen: "x"},
		"no end":      {ProjectID: "p-work", Title: "x", Description: "x"},
		"no reason":   {ProjectID: "p-work", Title: "x", Description: "x", DoneWhen: "x", Status: WorkBlocked},
		"no one":      {ProjectID: "p-work", Title: "x", Description: "x", DoneWhen: "x", Status: WorkBlocked, StatusNote: "x"},
		"not stopped": {ProjectID: "p-work", Title: "x", Description: "x", DoneWhen: "x", WaitingFor: "Bob"},
		"status":      {ProjectID: "p-work", Title: "x", Description: "x", DoneWhen: "x", Status: "90%"},
		"due":         {ProjectID: "p-work", Title: "x", Description: "x", DoneWhen: "x", DueOn: "tomorrow"},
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

// The fixed format: what a report must say, and numbers that come back
// with exactly the report they were measured at.
func TestWorkReportFormat(t *testing.T) {
	st, ctx := newTestStore(t), context.Background()
	if err := st.CreateProject(ctx, &Project{ID: "p-work", Name: "Work"}); err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	if err := st.SetWorkProject(ctx, "p-work", nil, str("goal")); err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateWorkTask(ctx, &WorkTask{ProjectID: "p-work", Title: "t", Description: "why", DoneWhen: "when", CreatedBy: "a"})
	if err != nil {
		t.Fatal(err)
	}
	v := func(f float64) *float64 { return &f }
	for name, p := range map[string]WorkTaskPatch{
		"status without a report": {Status: str(WorkDoing)},
		"no next while going on":  {WorkProgress: WorkProgress{Now: "n"}},
		"stopped without reason":  {Status: str(WorkBlocked), WorkProgress: WorkProgress{Now: "n", Next: "x"}},
		"metric without a value":  {WorkProgress: WorkProgress{Now: "n", Next: "x", Metrics: []*WorkMetric{{Name: "m"}}}},
		"same metric twice":       {WorkProgress: WorkProgress{Now: "n", Next: "x", Metrics: []*WorkMetric{{Name: "m", Value: v(1)}, {Name: "m", Value: v(2)}}}},
		"emptied end":             {DoneWhen: str(" ")},
	} {
		if _, err := st.UpdateWorkTask(ctx, task.ID, "a", p); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, n := range []float64{0, 2.5} {
		if err := st.AddWorkReport(ctx, &WorkReport{TaskID: task.ID, CreatedBy: "a",
			WorkProgress: WorkProgress{Now: "n", Next: "x", Metrics: []*WorkMetric{{Name: "m", Value: v(n), Unit: "%"}}}}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := st.ListWorkReports(ctx, WorkFilter{TaskID: task.ID})
	if err != nil || len(rs) != 2 {
		t.Fatalf("a refused report must leave no row: %+v %v", rs, err)
	}
	for i, want := range []float64{2.5, 0} {
		if m := rs[i].Metrics; len(m) != 1 || *m[0].Value != want || m[0].Unit != "%" {
			t.Fatalf("report %d metrics: %+v", i, m)
		}
	}
	ts, err := st.ListWorkTasks(ctx, WorkFilter{ProjectID: "p-work"})
	if err != nil || len(ts) != 1 || ts[0].LastReport == nil || ts[0].LastReport.ID != rs[0].ID {
		t.Fatalf("last report on the task: %+v %v", ts, err)
	}
}

// Stopped work names who has to move; work stopped before that existed can
// be completed without a report, and moving on clears the name.
func TestWorkWaitingFor(t *testing.T) {
	st, ctx := newTestStore(t), context.Background()
	str := func(s string) *string { return &s }
	if err := st.CreateProject(ctx, &Project{ID: "p-work", Name: "Work"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetWorkProject(ctx, "p-work", nil, str("goal")); err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateWorkTask(ctx, &WorkTask{ProjectID: "p-work", Title: "t", Description: "x", DoneWhen: "x", Status: WorkBlocked, StatusNote: "no reply", WaitingFor: "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE work_tasks SET waiting_for = ''`); err != nil {
		t.Fatal(err)
	}
	report := WorkProgress{Now: "n", Next: "x"}
	if _, err := st.UpdateWorkTask(ctx, task.ID, "a", WorkTaskPatch{WorkProgress: report}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("report on a stopped task without waiting_for: %v", err)
	}
	if got, err := st.UpdateWorkTask(ctx, task.ID, "a", WorkTaskPatch{WaitingFor: str("Carol")}); err != nil || got.WaitingFor != "Carol" {
		t.Fatalf("fill in: %+v %v", got, err)
	}
	if rs, err := st.ListWorkReports(ctx, WorkFilter{TaskID: task.ID}); err != nil || len(rs) != 0 {
		t.Fatalf("filling in is not a report: %+v %v", rs, err)
	}
	if got, err := st.UpdateWorkTask(ctx, task.ID, "a", WorkTaskPatch{Status: str(WorkDoing), WorkProgress: report}); err != nil || got.WaitingFor != "" {
		t.Fatalf("moving on: %+v %v", got, err)
	}
}
