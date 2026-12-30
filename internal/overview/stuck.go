package overview

import (
	"sort"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// Stuck is work that will not move by itself, and why.
type Stuck struct {
	T     *store.WorkTask `json:"task"`
	Why   string          `json:"why"`
	For   string          `json:"waiting_for"` // who or what has to move; "" = not recorded
	Since time.Time       `json:"last_report_at"`
}

// StuckGroup is the stuck work one person or thing holds up.
type StuckGroup struct {
	For   string
	Items []Stuck // longest first
}

// StuckWork: blocked, overdue, or ongoing without a report; longest first.
// Overdue and silent work waits for whoever it is assigned to. who names
// a user id.
func StuckWork(tasks []*store.WorkTask, who func(string) string) []Stuck {
	var out []Stuck
	for _, t := range tasks {
		s := Stuck{T: t, For: who(t.Assignee), Since: reportedAt(t)}
		switch {
		case t.Status == store.WorkBlocked:
			s.Why, s.For = "停止中", who(t.WaitingFor)
		case t.Status != store.WorkDoing && t.Status != store.WorkTodo:
			continue // over, or listed as a pending decision
		case Past(t.DueOn):
			s.Why = "期限切れ"
		case t.Status == store.WorkDoing && time.Since(s.Since) >= QuietDays*24*time.Hour:
			s.Why = "報告なし"
		default:
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}

// groupKey lets "Bob", "bob" and "Bob さん" be one person.
func groupKey(name string) string {
	k := strings.ToLower(strings.TrimSpace(name))
	for _, suffix := range []string{"さん", "様"} {
		k = strings.TrimSpace(strings.TrimSuffix(k, suffix))
	}
	return k
}

// GroupStuck gathers stuck work by what it waits for: the one holding up
// the most first, unrecorded ones last.
func GroupStuck(stuck []Stuck) []StuckGroup {
	idx, out := map[string]int{}, []StuckGroup{}
	for _, s := range stuck {
		k := groupKey(s.For)
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, StuckGroup{For: s.For})
		}
		out[i].Items = append(out[i].Items, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].For == "") != (out[j].For == "") {
			return out[j].For == ""
		}
		return len(out[i].Items) > len(out[j].Items)
	})
	return out
}
