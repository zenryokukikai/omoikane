package api

import (
	"context"
	"testing"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// plantWork puts a marked task, report and artifact in the space.
func plantWork(t *testing.T, st *store.Store, spaceID string) (taskID, artifactID string) {
	t.Helper()
	ctx := context.Background()
	goal, one := "goal", 1.0
	if err := st.SetWorkProject(ctx, "p-leak", nil, &goal); err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateWorkTask(ctx, &store.WorkTask{ProjectID: "p-leak", SpaceID: spaceID, CreatedBy: "u-member",
		Title: leakMarker + " work task", Description: leakMarker + " work description", DoneWhen: leakMarker + " work end", Status: store.WorkDoing})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddWorkReport(ctx, &store.WorkReport{TaskID: task.ID, CreatedBy: "u-member",
		WorkProgress: store.WorkProgress{Now: leakMarker + " work report", Next: "next", Metrics: []*store.WorkMetric{{Name: leakMarker + " metric", Value: &one}}}}); err != nil {
		t.Fatal(err)
	}
	a := &store.WorkArtifact{TaskID: task.ID, Title: leakMarker + " work artifact", URL: "https://example.com/x", CreatedBy: "u-member"}
	if err := st.AddWorkArtifact(ctx, a); err != nil {
		t.Fatal(err)
	}
	return task.ID, a.ID
}

var leakCasesWork = []leakRow{
	{name: "work board", method: "GET", path: "/v1/work", outsiderStatus: 200, memberSees: true},
	{name: "work project", method: "GET", path: "/v1/work/projects/{project}", outsiderStatus: 200, memberSees: true},
	{name: "work project put", method: "PUT", path: "/v1/work/projects/{project}", body: map[string]any{"goal": "g"},
		outsiderStatus: 200, memberSees: true},
	{name: "work tasks", method: "GET", path: "/v1/work/tasks", outsiderStatus: 200, memberSees: true},
	{name: "work task create in hidden space", method: "POST", path: "/v1/work/tasks",
		body: map[string]any{"project_id": "p-leak", "space_id": "{spaceid}", "title": "x", "description": "x", "done_when": "x"}, outsiderStatus: 404},
	{name: "work task", method: "GET", path: "/v1/work/tasks/{worktask}", outsiderStatus: 404, memberSees: true},
	{name: "work task patch", method: "PATCH", path: "/v1/work/tasks/{worktask}",
		body: map[string]any{"assignee": "x"}, outsiderStatus: 404, memberSees: true},
	{name: "work reports", method: "GET", path: "/v1/work/reports", outsiderStatus: 200, memberSees: true},
	{name: "work reports of a hidden task", method: "GET", path: "/v1/work/reports?task_id={worktask}", outsiderStatus: 200, memberSees: true},
	{name: "work report on hidden task", method: "POST", path: "/v1/work/reports",
		body: map[string]any{"task_id": "{worktaskid}", "now": "x", "next": "x"}, outsiderStatus: 404},
	{name: "work artifacts", method: "GET", path: "/v1/work/artifacts", outsiderStatus: 200, memberSees: true},
	{name: "work artifact on hidden task", method: "POST", path: "/v1/work/artifacts",
		body: map[string]any{"task_id": "{worktaskid}", "title": "x", "url": "https://example.com"}, outsiderStatus: 404},
	{name: "work artifact from hidden attachment", method: "POST", path: "/v1/work/artifacts",
		body: map[string]any{"project_id": "p-leak", "title": "x", "attachment_id": "{attachmentid}"}, outsiderStatus: 404},
	{name: "work artifact", method: "GET", path: "/v1/work/artifacts/{workartifact}", outsiderStatus: 404, memberSees: true},
	{name: "work artifact delete", method: "DELETE", path: "/v1/work/artifacts/{workartifact}", outsiderStatus: 404},
}
