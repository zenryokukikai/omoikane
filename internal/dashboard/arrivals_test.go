package dashboard

import (
	"context"
	"strings"
	"testing"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestHomeShowsArrivalsOnlyToTheirOwner(t *testing.T) {
	f, srv := newDashLeakFixture(t)
	if _, err := f.st.AddWatchNotification(context.Background(), &store.WatchNotification{UserID: "u-member", ItemsSeen: 1, Notified: true, Message: "・PRIVATEMAIL"}); err != nil {
		t.Fatal(err)
	}
	for tok, sees := range map[string]bool{f.memberTok: true, f.outsiderTok: false, f.adminTok: false} {
		if code, b := get(t, srv, "/", tok); code != 200 || strings.Contains(string(b), "PRIVATEMAIL") != sees {
			t.Errorf("status %d, want visible=%v", code, sees)
		}
	}
}

// The project page leads with the AI summary, marked as one, and says how
// many reports it does not cover; stopped work is grouped by who it waits for.
func TestWorkProjectPageLeadsWithTheWhole(t *testing.T) {
	f, srv := newDashLeakFixture(t)
	code, body := get(t, srv, "/work/p-leak", f.memberTok)
	b := string(body)
	if code != 200 {
		t.Fatal(code)
	}
	last := -1
	for _, want := range []string{" headline", "担当者の報告ではありません", "この後に新しい報告", ">推移<", " waited 待ち", "リポジトリの動き", ">記録<", "書き込む"} {
		i := strings.Index(b, want)
		if i <= last {
			t.Errorf("%q at %d, after %d", want, i, last)
		}
		last = max(last, i)
	}
}
