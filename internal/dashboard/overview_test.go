package dashboard

import (
	"strings"
	"testing"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestStuckWork(t *testing.T) {
	ago := func(days int) *store.WorkReport {
		return &store.WorkReport{CreatedAt: time.Now().Add(-time.Duration(days) * 24 * time.Hour)}
	}
	got := stuckWork([]*store.WorkTask{
		{ID: "fresh", Status: store.WorkDoing, LastReport: ago(1)},
		{ID: "quiet", Status: store.WorkDoing, LastReport: ago(quietDays + 1)},
		{ID: "blocked", Status: store.WorkBlocked, LastReport: ago(2)},
		{ID: "late", Status: store.WorkTodo, DueOn: "2020-01-01", LastReport: ago(3)},
		{ID: "asked", Status: store.WorkNeedsDecision, LastReport: ago(30)},
		{ID: "over", Status: store.WorkDone, DueOn: "2020-01-01", LastReport: ago(30)},
	})
	want := []string{"quiet 報告なし", "late 期限切れ", "blocked 停止中"}
	if len(got) != len(want) {
		t.Fatalf("got %d, want %v", len(got), want)
	}
	for i, s := range got {
		if s.T.ID+" "+s.Why != want[i] {
			t.Errorf("%d: %s %s, want %s", i, s.T.ID, s.Why, want[i])
		}
	}
}

func TestOwnsRepo(t *testing.T) {
	p := &store.WorkProject{ProjectID: "shop", Repos: []string{"org/shop-web"}}
	for repo, want := range map[string]bool{"org/shop": true, "org/shop-web": true, "org/other": false, "else/shop-web": false} {
		if ownsRepo(p, repo) != want {
			t.Errorf("%s: want %v", repo, want)
		}
	}
}

func TestDecider(t *testing.T) {
	me := &store.User{ID: "u-1", Name: "Carol", Email: "c@example.com"}
	old := &store.WorkTask{Assignee: "carol"}
	asked := &store.WorkTask{Assignee: "carol", Decision: &store.WorkDecision{Who: "bob"}}
	if !isMe(me, decider(old)) || isMe(me, decider(asked)) || isMe(me, "") || isMe(nil, "carol") {
		t.Fatal("decider mismatch")
	}
}

// The answer form's script declares constants: loading it twice on one
// page is a syntax error.
func TestHomeLoadsWorkScriptOnce(t *testing.T) {
	b, err := templatesFS.ReadFile("templates/home.html")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `{{template "work-js"`); n != 1 {
		t.Fatalf("work-js loaded %d times", n)
	}
}
