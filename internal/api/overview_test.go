package api

import (
	"context"
	"strings"
	"testing"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func TestOverviewArrivalsOnlyForTheCaller(t *testing.T) {
	f := newLeakFixture(t)
	if _, err := f.st.AddWatchNotification(context.Background(), &store.WatchNotification{UserID: "u-member", ItemsSeen: 1, Notified: true, Message: "・PRIVATEMAIL"}); err != nil {
		t.Fatal(err)
	}
	for tok, sees := range map[string]bool{f.memberTok: true, f.outsiderTok: false, f.adminTok: false} {
		code, b := doJSON(t, "GET", f.base+"/v1/overview", tok, nil, nil)
		if code != 200 || strings.Contains(string(b), "PRIVATEMAIL") != sees {
			t.Errorf("%d, want visible=%v: %s", code, sees, b)
		}
	}
	if code, _ := doJSON(t, "GET", f.base+"/v1/overview?since=yesterday", f.memberTok, nil, nil); code != 400 {
		t.Errorf("bad since: %d", code)
	}
}
