package overview

import (
	"fmt"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// CompareDays: the counts are shown next to what they were this long ago.
const CompareDays = 7

type statusChange struct {
	at time.Time
	to string
}

// History replays each task's status from the report log.
type History struct {
	Start    time.Time // when the first task was recorded; zero without tasks
	log      map[string][]statusChange
	reported map[string][]time.Time
}

// NewHistory reads reports newest first, as the store lists them.
func NewHistory(tasks []*store.WorkTask, reports []*store.WorkReport) *History {
	h := &History{log: map[string][]statusChange{}, reported: map[string][]time.Time{}}
	first := map[string]string{} // status a task was created with
	for i := len(reports) - 1; i >= 0; i-- {
		r := reports[i]
		if r.TaskID == "" {
			continue
		}
		if r.Now != "" {
			h.reported[r.TaskID] = append(h.reported[r.TaskID], r.CreatedAt)
		}
		if r.ToStatus != "" {
			if _, ok := first[r.TaskID]; !ok {
				first[r.TaskID] = r.FromStatus
			}
			h.log[r.TaskID] = append(h.log[r.TaskID], statusChange{r.CreatedAt, r.ToStatus})
		}
	}
	for _, t := range tasks {
		s := t.Status
		if v, ok := first[t.ID]; ok {
			s = v
		}
		h.log[t.ID] = append([]statusChange{{t.CreatedAt, s}}, h.log[t.ID]...)
		if h.Start.IsZero() || t.CreatedAt.Before(h.Start) {
			h.Start = t.CreatedAt
		}
	}
	return h
}

// At is the status just before end; "" = the task did not exist yet.
func (h *History) At(id string, end time.Time) string {
	s := ""
	for _, c := range h.log[id] {
		if c.at.Before(end) {
			s = c.to
		}
	}
	return s
}

// ReportedAt is the last report before end, else the creation.
func (h *History) ReportedAt(t *store.WorkTask, end time.Time) time.Time {
	last := t.CreatedAt
	for _, at := range h.reported[t.ID] {
		if at.Before(end) {
			last = at
		}
	}
	return last
}

// Number is one headline count.
type Number struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	N     int    `json:"count"`
	// Before is the same count CompareDays ago (for work finished within a
	// period: in the period before it). nil = no records from then.
	Before *int `json:"before"`
	Warn   bool `json:"-"` // needs attention when not zero
}

// Done, Stopped: the status groups the pages count by.
func Done(status string) bool { return status == store.WorkDone }
func Stopped(status string) bool {
	return status == store.WorkBlocked || status == store.WorkNeedsDecision
}

func open(status string) bool {
	return status == store.WorkTodo || status == store.WorkDoing || Stopped(status)
}

// periodStart is the first moment of the last days days; 0 = no limit.
func periodStart(days int, now time.Time) time.Time {
	if days <= 0 {
		return time.Time{}
	}
	return Day(now).AddDate(0, 0, 1-days)
}

// Counts reports whether t is part of the number key right now.
func Counts(key string, t *store.WorkTask, days int, now time.Time) bool {
	switch key {
	case "late":
		return open(t.Status) && t.DueOn != "" && t.DueOn < Day(now).Format("2006-01-02")
	case "done":
		return Done(t.Status) && (t.CompletedAt == nil || !t.CompletedAt.Before(periodStart(days, now)))
	}
	return counts(key, t.Status, reportedAt(t), now)
}

// counts covers the numbers that follow from status and last report, so
// they can be asked about any moment.
func counts(key, status string, reported, at time.Time) bool {
	switch key {
	case "open":
		return open(status)
	case "doing":
		return status == store.WorkDoing
	case "stopped":
		return Stopped(status)
	case "quiet":
		return status == store.WorkDoing && at.Sub(reported) >= QuietDays*24*time.Hour
	case "done":
		return Done(status)
	}
	return false
}

// Numbers are the headline counts of tasks, each with its earlier value.
// days limits the finished ones to a period; 0 counts all of them.
func Numbers(tasks []*store.WorkTask, h *History, days int, now time.Time) []Number {
	out := []Number{
		{Key: "open", Label: "残り"},
		{Key: "doing", Label: "進行中"},
		{Key: "stopped", Label: "停止中・判断待ち", Warn: true},
		{Key: "late", Label: "期限切れ", Warn: true},
		{Key: "quiet", Label: fmt.Sprintf("進行中で%d日以上報告なし", QuietDays), Warn: true},
		{Key: "done", Label: "完了"},
	}
	if days > 0 {
		out[len(out)-1].Label = fmt.Sprintf("%d日間に完了", days)
	}
	then := now.AddDate(0, 0, -CompareDays)
	from := periodStart(days, now)
	for i := range out {
		n, before := &out[i], 0
		since := then
		inPast := func(t *store.WorkTask) bool { return counts(n.Key, h.At(t.ID, then), h.ReportedAt(t, then), then) }
		if n.Key == "done" && days > 0 {
			since = from.AddDate(0, 0, -days)
			inPast = func(t *store.WorkTask) bool {
				return Done(t.Status) && t.CompletedAt != nil && !t.CompletedAt.Before(since) && t.CompletedAt.Before(from)
			}
		}
		for _, t := range tasks {
			if Counts(n.Key, t, days, now) {
				n.N++
			}
			if inPast(t) {
				before++
			}
		}
		// Changes of a due date are not recorded, so "late" has no past.
		if n.Key != "late" && !h.Start.IsZero() && !h.Start.After(since) {
			n.Before = &before
		}
	}
	return out
}

// Week sums repository activity over the last CompareDays finished days
// and the same span before it. Today is left out: its daily is written at
// the end of the day.
type Week struct {
	Commits     int `json:"commits"`
	Merged      int `json:"pr_merged"`
	PrevCommits int `json:"commits_before"`
	PrevMerged  int `json:"pr_merged_before"`
}

func (w *Week) add(x Week) {
	w.Commits += x.Commits
	w.Merged += x.Merged
	w.PrevCommits += x.PrevCommits
	w.PrevMerged += x.PrevMerged
}

// addDay counts one daily; date is YYYY-MM-DD.
func (w *Week) addDay(date string, commits, merged int, today time.Time) {
	day := func(back int) string { return today.AddDate(0, 0, -back).Format("2006-01-02") }
	switch {
	case date >= day(0) || date < day(2*CompareDays):
	case date >= day(CompareDays):
		w.Commits, w.Merged = w.Commits+commits, w.Merged+merged
	default:
		w.PrevCommits, w.PrevMerged = w.PrevCommits+commits, w.PrevMerged+merged
	}
}

// Empty: nothing happened in either span.
func (w Week) Empty() bool { return w == Week{} }

// WeekOf sums the weeks of several repositories.
func WeekOf(repos []*Repo) Week {
	var w Week
	for _, r := range repos {
		w.add(r.Week)
	}
	return w
}
