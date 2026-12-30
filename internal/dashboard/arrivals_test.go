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
