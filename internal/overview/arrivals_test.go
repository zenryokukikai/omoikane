package overview

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestArrivalsAreTheViewersOwn(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	users := map[string]*store.User{}
	for _, id := range []string{"a", "b"} {
		users[id] = &store.User{ID: id, Name: id, Role: "member"}
		if err := st.CreateUser(ctx, users[id]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AddWatchNotification(ctx, &store.WatchNotification{UserID: "a", ItemsSeen: 3, Notified: true,
		Message:   "・Lee asked for a quote\nhttps://x.slack.com/archives/C1/p1\n・Contract arrived <https://mail.google.com/mail/u/0/#all/abc>",
		Decisions: `[{"ref":"C1/1.2","notify":true,"reason":"asked"},{"ref":"f1@2026-01-01T00:00:00Z","notify":false,"reason":"own edit"},{"ref":"abc","notify":false,"reason":"advert"}]`}); err != nil {
		t.Fatal(err)
	}
	o, err := Build(ctx, st, users["a"], time.Now())
	if err != nil || o.Arrivals == nil {
		t.Fatalf("owner: %+v %v", o, err)
	}
	told, skipped := o.Arrivals.Told, o.Arrivals.Skipped
	if len(told) != 2 || told[0].Source != "Slack" || told[0].Text != "Lee asked for a quote" ||
		told[1].Source != "メール" || told[1].Text != "Contract arrived" || told[1].URL != "https://mail.google.com/mail/u/0/#all/abc" {
		t.Errorf("told: %+v", told)
	}
	if len(skipped) != 2 || skipped[0].URL != "https://drive.google.com/open?id=f1" || skipped[1].Text != "advert" {
		t.Errorf("not told: %+v", skipped)
	}
	for _, me := range []*store.User{users["b"], nil} {
		if o, err := Build(ctx, st, me, time.Now()); err != nil || o.Arrivals != nil {
			t.Errorf("shown to %v: %+v %v", me, o.Arrivals, err)
		}
	}
}
