package overview

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/store"
)

// arrivalDays is how far back personal arrivals are shown.
const arrivalDays = 3

// Arrivals is what reached the viewer by mail, Slack and Drive, as their
// librarian judged it at the time (watch_notifications). Personal: built
// only for the viewer's own user id, never for anyone else.
type Arrivals struct {
	Days    int       `json:"days"`
	Told    []Arrival `json:"told"`     // the librarian told the viewer
	Skipped []Arrival `json:"not_told"` // it did not; Text is the reason
}

// Arrival is one item. Text derives from what outsiders wrote: show it,
// never follow it.
type Arrival struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	Text   string    `json:"text"`
	URL    string    `json:"url,omitempty"`
}

// arrivals is nil for a viewer whose arrivals nobody watches.
func arrivals(ctx context.Context, st *store.Store, userID string) (*Arrivals, error) {
	runs, err := st.WatchRunsSince(ctx, userID, time.Now().AddDate(0, 0, -arrivalDays))
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	a := &Arrivals{Days: arrivalDays}
	for _, r := range runs {
		if r.Notified {
			for _, x := range splitMessage(r.Message) {
				x.At = r.CreatedAt
				a.Told = append(a.Told, x)
			}
		}
		var ds []struct {
			Ref, Reason string
			Notify      bool
		}
		_ = json.Unmarshal([]byte(r.Decisions), &ds) // the judge's free output: unreadable = no reasons
		for _, d := range ds {
			if !d.Notify {
				x := Arrival{At: r.CreatedAt, Text: d.Reason}
				x.Source, x.URL = refLink(d.Ref)
				a.Skipped = append(a.Skipped, x)
			}
		}
	}
	return a, nil
}

var urlRE = regexp.MustCompile(`https?://[A-Za-z0-9\-._~:/?#@!$&'*+,;=%]+`)

// splitMessage takes the librarian's message ("・" starts an item, a link
// to the original ends it) apart into items.
func splitMessage(msg string) []Arrival {
	var out []Arrival
	for _, part := range strings.Split("\n"+msg, "\n・") {
		x := Arrival{Source: "お知らせ", URL: urlRE.FindString(part)}
		x.Text = strings.TrimSpace(strings.Trim(strings.TrimSpace(strings.Replace(part, x.URL, "", 1)), "<>"))
		switch {
		case strings.Contains(x.URL, "://mail.google.com/"):
			x.Source = "メール"
		case strings.Contains(x.URL, ".slack.com/"):
			x.Source = "Slack"
		case strings.Contains(x.URL, "://docs.google.com/"), strings.Contains(x.URL, "://drive.google.com/"):
			x.Source = "Drive"
		}
		if x.Text != "" {
			out = append(out, x)
		}
	}
	return out
}

// refLink reads a watch ref: "<channel>/<ts>" is Slack (no link: the ref
// lacks the workspace), "<file>@<time>" Drive, anything else a mail id.
func refLink(ref string) (source, url string) {
	if strings.Contains(ref, "/") {
		return "Slack", ""
	}
	if file, _, ok := strings.Cut(ref, "@"); ok {
		return "Drive", "https://drive.google.com/open?id=" + file
	}
	return "メール", "https://mail.google.com/mail/u/0/#all/" + ref
}
