package overview

import (
	"testing"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestStuckWork(t *testing.T) {
	ago := func(days int) *store.WorkReport {
		return &store.WorkReport{CreatedAt: time.Now().Add(-time.Duration(days) * 24 * time.Hour)}
	}
	got := StuckWork([]*store.WorkTask{
		{ID: "fresh", Status: store.WorkDoing, LastReport: ago(1)},
		{ID: "quiet", Status: store.WorkDoing, LastReport: ago(QuietDays + 1)},
		{ID: "blocked", Status: store.WorkBlocked, LastReport: ago(2)},
		{ID: "late", Status: store.WorkTodo, DueOn: "2020-01-01", LastReport: ago(3)},
		{ID: "asked", Status: store.WorkNeedsDecision, LastReport: ago(30)},
		{ID: "over", Status: store.WorkDone, DueOn: "2020-01-01", LastReport: ago(30)},
	}, func(id string) string { return id })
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
		if OwnsRepo(p, repo) != want {
			t.Errorf("%s: want %v", repo, want)
		}
	}
}

func TestDecider(t *testing.T) {
	me := &store.User{ID: "u-1", Name: "Carol", Email: "c@example.com"}
	old := &store.WorkTask{Assignee: "carol"}
	asked := &store.WorkTask{Assignee: "carol", Decision: &store.WorkDecision{Who: "bob"}}
	if !IsMe(me, Decider(old)) || IsMe(me, Decider(asked)) || IsMe(me, "") || IsMe(nil, "carol") {
		t.Fatal("decider mismatch")
	}
}
