package dashboard

// Human find/ask surfaces (UX pass 2026-11): what a person sees by
// default, the opt-in back to librarian records, and the ask links.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/store"
)

func humanSrv(t *testing.T) *httptest.Server {
	t.Helper()
	s := newDashStore(t)
	ctx := context.Background()
	if err := s.CreateProject(ctx, &store.Project{ID: "p", Name: "P"}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct{ Type, Title string }{
		{"trap", "quokkafish trap"},
		{"librarian_meta", "quokkafish relation proposal"},
	} {
		if _, err := s.CreateEntry(ctx, &store.Entry{ProjectID: "p", Type: e.Type,
			Title: e.Title, Body: "quokkafish body", Status: "DRAFT"}); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := New(s, true)
	r := chi.NewRouter()
	h.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func body(t *testing.T, srv *httptest.Server, path string) string {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// Search hides librarian records by default, says how many it hid, and
// shows them with ?all=1. Rows carry the human type label, not the id
// or score.
func TestSearchHidesLibrarianRecordsByDefault(t *testing.T) {
	srv := humanSrv(t)
	b := body(t, srv, "/search?q=quokkafish")
	if !strings.Contains(b, "quokkafish trap") {
		t.Fatal("trap missing from default search")
	}
	if strings.Contains(b, "quokkafish relation proposal") {
		t.Fatal("librarian record shown in default search")
	}
	if !strings.Contains(b, "司書の作業記録も含める(+1 件)") {
		t.Fatalf("opt-in link should count the hidden librarian records:\n%s", b)
	}
	if !strings.Contains(b, "⚠️ 罠") || strings.Contains(b, "score ") {
		t.Fatal("result rows should show the human type label and no score")
	}
	all := body(t, srv, "/search?q=quokkafish&all=1")
	if !strings.Contains(all, "quokkafish relation proposal") {
		t.Fatal("?all=1 must include librarian records")
	}
	// An explicit type tab is an explicit choice — never excluded.
	if !strings.Contains(body(t, srv, "/search?q=quokkafish&type=librarian_meta"), "quokkafish relation proposal") {
		t.Fatal("type=librarian_meta must show librarian records")
	}
}

// The home page's fresh list is knowledge only.
func TestHomeFreshExcludesLibrarianRecords(t *testing.T) {
	b := body(t, humanSrv(t), "/")
	if !strings.Contains(b, "quokkafish trap") || strings.Contains(b, "quokkafish relation proposal") {
		t.Fatalf("home fresh list should show the trap only:\n%s", b)
	}
}

// Ask links carry the query to /talk, and /talk prefills it (nothing is
// sent on the viewer's behalf). The responder name is configuration, not
// code: with no personal librarian it is the deployment default.
func TestAskLinkPrefillsTalk(t *testing.T) {
	srv := humanSrv(t)
	b := body(t, srv, "/search?q=quokkafish")
	if !strings.Contains(b, `href="/talk?q=quokkafish"`) || !strings.Contains(b, talkAgentName()+"に聞く") {
		t.Fatalf("search should offer asking the responder about the query:\n%s", b)
	}
}

func TestTalkPrefillFromQuery(t *testing.T) {
	srv, _, tok := mountAuthed(t)
	_, b := get(t, srv, "/talk?q=quokkafish%20GPU", tok)
	if !strings.Contains(string(b), ">quokkafish GPU</textarea>") {
		t.Fatalf("/talk?q= should prefill the compose box:\n%s", b)
	}
}

// /activity lists the chronicler's repository summaries by kind, with
// the narrative (動向) as the teaser rather than the metrics table.
func TestActivityPage(t *testing.T) {
	s := newDashStore(t)
	ctx := context.Background()
	_ = s.CreateProject(ctx, &store.Project{ID: "repo-activity", Name: "R"})
	for _, e := range []struct{ Title, Kind string }{
		{"org — 2026-11-30 overall", "org_daily"},
		{"org/cloudpbx — 2026-11-30", "repo_daily"},
		{"org/kaigi — 2026-11-30", "repo_daily"},
		{"org — 2026-11 monthly", "org_monthly"},
	} {
		if _, err := s.CreateEntry(ctx, &store.Entry{ProjectID: "repo-activity", Type: "librarian_meta",
			Title: e.Title, Status: "ACTIVE", Metadata: []byte(`{"kind":"` + e.Kind + `"}`),
			Body: "# t\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n## 動向 / What happened\n\nwombat narrative\n\n## 主な PR\n"}); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := New(s, true)
	r := chi.NewRouter()
	h.Mount(r)
	srv := httptest.NewServer(r)
	defer srv.Close()

	d := body(t, srv, "/activity")
	if !strings.Contains(d, "org — 2026-11-30 overall") || strings.Contains(d, "org/cloudpbx") {
		t.Fatalf("default view should list the overall dailies only:\n%s", d)
	}
	if !strings.Contains(d, "wombat narrative") || strings.Contains(d, "| a | b |") {
		t.Fatal("teaser should be the narrative, not the metrics table")
	}
	repo := body(t, srv, "/activity?view=repo&q=cloudpbx")
	if !strings.Contains(repo, "org/cloudpbx") || strings.Contains(repo, "org/kaigi") {
		t.Fatalf("repo view should filter by name:\n%s", repo)
	}
	if !strings.Contains(body(t, srv, "/activity?view=monthly"), "org — 2026-11 monthly") {
		t.Fatal("monthly view missing the monthly report")
	}
	if !strings.Contains(body(t, srv, "/"), `href="/activity`) {
		t.Fatal("home/header should link to /activity")
	}
}
