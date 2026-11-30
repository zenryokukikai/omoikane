package store

import (
	"context"
	"testing"
)

// ExcludeTypes is one filter for both list and search (typeConds): the
// human screens use it to keep librarian work records out by default.
func TestExcludeTypesListAndSearch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_ = s.CreateProject(ctx, &Project{ID: "p", Name: "P"})
	trapID, _ := s.CreateEntry(ctx, &Entry{ProjectID: "p", Type: "trap",
		Title: "zebracorn trap", Body: "zebracorn body", Status: "ACTIVE"})
	_, _ = s.CreateEntry(ctx, &Entry{ProjectID: "p", Type: "librarian_meta",
		Title: "zebracorn summary", Body: "zebracorn body", Status: "DRAFT"})
	f := EntryFilter{ExcludeTypes: []string{"librarian_meta"}, Limit: 10}

	list, total, err := s.ListEntries(ctx, f)
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != trapID {
		t.Fatalf("list = %d/%v err=%v, want only the trap", total, list, err)
	}
	res, n, _, err := s.SearchFTS(ctx, "zebracorn", f)
	if err != nil || n != 1 || len(res) != 1 || res[0].Entry.ID != trapID {
		t.Fatalf("search = %d err=%v, want only the trap", n, err)
	}
	// No exclusion → both.
	if _, n, _, _ := s.SearchFTS(ctx, "zebracorn", EntryFilter{Limit: 10}); n != 2 {
		t.Fatalf("unfiltered search = %d, want 2", n)
	}
}

// MetaKind narrows the list to one metadata.kind (journals, repo
// activity) without scanning in memory.
func TestListEntriesMetaKind(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_ = s.CreateProject(ctx, &Project{ID: "p", Name: "P"})
	orgID, _ := s.CreateEntry(ctx, &Entry{ProjectID: "p", Type: "librarian_meta",
		Title: "org", Body: "x", Status: "ACTIVE", Metadata: []byte(`{"kind":"org_daily"}`)})
	_, _ = s.CreateEntry(ctx, &Entry{ProjectID: "p", Type: "librarian_meta",
		Title: "repo", Body: "x", Status: "ACTIVE", Metadata: []byte(`{"kind":"repo_daily"}`)})
	list, total, err := s.ListEntries(ctx, EntryFilter{MetaKind: "org_daily", Limit: 10})
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != orgID {
		t.Fatalf("MetaKind=org_daily → %d %v err=%v, want just the org entry", total, list, err)
	}
}
