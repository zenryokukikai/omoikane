package overview

import (
	"strings"
	"testing"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func find(ns []Number, key string) Number {
	for _, n := range ns {
		if n.Key == key {
			return n
		}
	}
	return Number{}
}

func TestNumbersCompareWithAWeekAgo(t *testing.T) {
	now := time.Now()
	ago := func(days int) time.Time { return now.AddDate(0, 0, -days) }
	doneAt, longDone := ago(2), ago(10)
	tasks := []*store.WorkTask{
		{ID: "finished", Status: store.WorkDone, CreatedAt: ago(20), CompletedAt: &doneAt},
		{ID: "earlier", Status: store.WorkDone, CreatedAt: ago(20), CompletedAt: &longDone},
		{ID: "stopped", Status: store.WorkBlocked, CreatedAt: ago(20), DueOn: "2020-01-01"},
		{ID: "new", Status: store.WorkTodo, CreatedAt: ago(1)},
		{ID: "dropped", Status: store.WorkCancelled, CreatedAt: ago(20)},
	}
	reports := []*store.WorkReport{ // newest first
		{TaskID: "finished", Now: "x", FromStatus: store.WorkDoing, ToStatus: store.WorkDone, CreatedAt: doneAt},
		{TaskID: "stopped", Now: "x", FromStatus: store.WorkDoing, ToStatus: store.WorkBlocked, CreatedAt: ago(3)},
		{TaskID: "dropped", Now: "x", FromStatus: store.WorkTodo, ToStatus: store.WorkCancelled, CreatedAt: ago(4)},
		{TaskID: "earlier", Now: "x", FromStatus: store.WorkTodo, ToStatus: store.WorkDone, CreatedAt: longDone},
		{TaskID: "stopped", Now: "x", CreatedAt: ago(8)},
	}
	h := NewHistory(tasks, reports)
	ns := Numbers(tasks, h, 0, now)
	for key, want := range map[string][2]int{
		"open":    {2, 3}, // then: finished, stopped, dropped
		"doing":   {0, 2},
		"stopped": {1, 0},
		"quiet":   {0, 1}, // then: finished had no report for 13 days, stopped had one the day before
		"done":    {2, 1},
	} {
		n := find(ns, key)
		if n.Before == nil || n.N != want[0] || *n.Before != want[1] {
			t.Errorf("%s: %+v, want %v", key, n, want)
		}
	}
	if n := find(ns, "late"); n.N != 1 || n.Before != nil {
		t.Errorf("late: %+v", n)
	}
	if n := find(Numbers(tasks, h, 7, now), "done"); n.N != 1 || n.Before == nil || *n.Before != 1 {
		t.Errorf("done in a period: %+v", n)
	}
	// Records younger than a week have nothing to compare with.
	young := tasks[3:4]
	if n := find(Numbers(young, NewHistory(young, nil), 0, now), "open"); n.N != 1 || n.Before != nil {
		t.Errorf("young: %+v", n)
	}
}

func TestWeekLeavesTodayOut(t *testing.T) {
	today, w := Day(time.Now()), Week{}
	for back, commits := range map[int]int{0: 1000, 1: 1, 7: 2, 8: 10, 14: 20, 15: 1000} {
		w.addDay(today.AddDate(0, 0, -back).Format("2006-01-02"), commits, 0, today)
	}
	if w != (Week{Commits: 3, PrevCommits: 30}) {
		t.Fatalf("%+v", w)
	}
}

func TestGroupStuck(t *testing.T) {
	names := map[string]string{"u-1": "Bob"}
	who := func(id string) string {
		if n := names[id]; n != "" {
			return n
		}
		return id
	}
	task := func(id, waits string) *store.WorkTask {
		return &store.WorkTask{ID: id, Status: store.WorkBlocked, WaitingFor: waits}
	}
	late := &store.WorkTask{ID: "late", Status: store.WorkTodo, DueOn: "2020-01-01", Assignee: "u-1"}
	var got []string
	for _, g := range GroupStuck(StuckWork([]*store.WorkTask{
		task("a", ""), task("b", ""), task("c", ""), task("d", ""), task("e", "firmware"), task("f", "bob さん"), task("g", "Bob"), late}, who)) {
		ids := []string{}
		for _, s := range g.Items {
			ids = append(ids, s.T.ID)
		}
		got = append(got, g.For+":"+strings.Join(ids, ","))
	}
	if s := strings.Join(got, " | "); s != "bob さん:f,g,late | firmware:e | :a,b,c,d" {
		t.Fatal(s)
	}
}
