package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestWorkAnswerReachesTheAsker(t *testing.T) {
	f := newLeakFixture(t)
	ctx, str := context.Background(), func(s string) *string { return &s }
	task, err := f.st.CreateWorkTask(ctx, &store.WorkTask{ProjectID: "p-leak", CreatedBy: "u-member", Title: "print", Description: "x", DoneWhen: "x"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(tok, method, path string, body any) (int, string) {
		t.Helper()
		code, raw := doJSON(t, method, f.base+path, tok, body, nil)
		return code, string(raw)
	}
	path, notice := "/v1/work/tasks/"+task.ID, "work_answers_for_you"
	if code, b := call(f.memberTok, "POST", path+"/answer", map[string]any{"answer": "A"}); code != http.StatusBadRequest {
		t.Fatalf("answered a task that asks nothing: %d %s", code, b)
	}
	// The outsider asks; the member only reports on it afterwards.
	ask := store.WorkTaskPatch{Status: str(store.WorkNeedsDecision), StatusNote: str("A or B?\n1. A"),
		Decision: &store.WorkDecision{Who: "who", Recommend: "A", Reason: "why", IfUndecided: "else", NeededBy: "none", Evidence: []string{"proof"},
			Options: []*store.WorkOption{{Label: "A", Effect: "effect"}, {Label: "B", Effect: "b"}}}, WorkProgress: store.WorkProgress{Now: "n", Next: "n"}}
	if _, err := f.st.UpdateWorkTask(ctx, task.ID, "u-outsider", ask); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateWorkTask(ctx, task.ID, "u-member", store.WorkTaskPatch{WorkProgress: store.WorkProgress{Now: "n", Next: "n"}}); err != nil {
		t.Fatal(err)
	}
	if code, b := call(f.memberTok, "POST", path+"/answer", map[string]any{"question": "C?", "answer": "A"}); code != http.StatusBadRequest {
		t.Fatalf("answered a question that has changed: %d %s", code, b)
	}
	if code, b := call(f.memberTok, "POST", path+"/answer", map[string]any{"question": "A or B?\r\n1. A", "answer": "take A"}); code != http.StatusCreated || strings.Contains(b, notice) {
		t.Fatalf("answer: %d %s", code, b)
	}
	got, _ := f.st.GetWorkTask(ctx, task.ID)
	if got.Status != store.WorkTodo || got.StatusNote != "" {
		t.Fatalf("task after the answer: %+v", got)
	}
	// Any call carries it, a refused one too, until it is acknowledged.
	for _, p := range []string{"/v1/projects", "/v1/entries/nope", "/v1/auth/me"} {
		if _, b := call(f.outsiderTok, "GET", p, nil); !strings.HasPrefix(b, `{"`+notice) || !strings.Contains(b, "take A") || !json.Valid([]byte(b)) {
			t.Errorf("%s without the notice: %s", p, b)
		}
		if _, b := call(f.memberTok, "GET", p, nil); strings.Contains(b, notice) {
			t.Errorf("%s: notice shown to someone else", p)
		}
	}
	as, err := f.st.ListWorkAnswers(ctx, store.WorkAnswerFilter{TaskID: task.ID})
	if err != nil || len(as) != 1 || as[0].AskedBy != "u-outsider" || as[0].ReceivedAt != nil {
		t.Fatalf("answers: %+v %v", as, err)
	}
	if code, b := call(f.outsiderTok, "POST", "/v1/work/answers/"+as[0].ID+"/received", nil); code != 200 || strings.Contains(b, notice) {
		t.Fatalf("receipt: %d %s", code, b)
	}
	if _, b := call(f.outsiderTok, "GET", "/v1/projects", nil); strings.Contains(b, notice) {
		t.Error("notice repeated after the receipt")
	}
	// A later receipt by someone else does not replace the first.
	call(f.memberTok, "POST", "/v1/work/answers/"+as[0].ID+"/received", nil)
	if as, _ = f.st.ListWorkAnswers(ctx, store.WorkAnswerFilter{TaskID: task.ID}); as[0].ReceivedBy != "u-outsider" {
		t.Errorf("receipt overwritten: %+v", as[0])
	}
}
