package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPublicSearchProjectionUsesPublishedPublicContentOnly(t *testing.T) {
	s := testStore(t)
	in := input("Published title")
	in.LegacyMetadata = json.RawMessage(`{"secret":"legacy-private-marker"}`)
	in.AuthorName = "internal-author-marker"
	in.Taxonomies = []Taxonomy{{Kind: "category", Name: "Development", Slug: "development"}}
	e, err := s.CreateEntry(t.Context(), "private-member-marker", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = s.PublishEntry(t.Context(), "private-member-marker", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	in.Title, in.Body = "private-working-marker", "private-working-body-marker"
	e, err = s.SaveEntry(t.Context(), "private-member-marker", e.ID, e.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	pageIn := input("Published page")
	pageIn.Kind, pageIn.Slug, pageIn.PageTemplate = "page", "faq", "wide"
	pageEntry, err := s.CreateEntry(t.Context(), "private-member-marker", pageIn, ID())
	if err != nil {
		t.Fatal(err)
	}
	pageEntry, err = s.PublishEntry(t.Context(), "private-member-marker", pageEntry.ID, pageEntry.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	pageIn.Title, pageIn.Body = "private-working-page-marker", "private-working-page-body-marker"
	pageEntry, err = s.SaveEntry(t.Context(), "private-member-marker", pageEntry.ID, pageEntry.Revision, pageIn, ID())
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []struct {
		name       string
		kind       string
		visibility string
		publish    bool
	}{
		{"draft-post", "post", "public", false},
		{"draft-page", "page", "public", false},
		{"private-post", "post", "private", true},
		{"private-page", "page", "private", true},
	} {
		candidate := input("excluded-" + excluded.name)
		candidate.Slug = excluded.name
		candidate.Kind = excluded.kind
		candidate.Visibility = excluded.visibility
		entry, err := s.CreateEntry(t.Context(), "author", candidate, ID())
		if err != nil {
			t.Fatal(err)
		}
		if excluded.publish {
			if _, err := s.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, ID()); err != nil {
				t.Fatal(err)
			}
		}
	}
	items, err := s.PublicSearchEntries(t.Context())
	if err != nil || len(items) != 2 {
		t.Fatalf("public projection: %#v %v", items, err)
	}
	byKind := map[string]PublicSearchEntry{}
	for _, item := range items {
		byKind[item.Kind] = item
	}
	if byKind["post"].Title != "Published title" || byKind["post"].Body != "Hello **world**" || len(byKind["post"].Taxonomies) != 1 {
		t.Fatalf("post projection: %#v", byKind["post"])
	}
	if byKind["page"].Title != "Published page" || byKind["page"].Slug != "faq" || byKind["page"].PageTemplate != "wide" {
		t.Fatalf("page projection: %#v", byKind["page"])
	}
	encoded, _ := json.Marshal(items)
	for _, marker := range []string{"private-working", "legacy-private", "internal-author", "private-member", "excluded-"} {
		if strings.Contains(string(encoded), marker) {
			t.Fatalf("projection exposed %q", marker)
		}
	}
	for _, idAndRev := range []struct {
		id  string
		rev int64
	}{{e.ID, e.Revision}, {pageEntry.ID, pageEntry.Revision}} {
		if _, err = s.SetEntryState(t.Context(), "private-member-marker", idAndRev.id, idAndRev.rev, "draft", ID()); err != nil {
			t.Fatal(err)
		}
	}
	items, err = s.PublicSearchEntries(t.Context())
	if err != nil || len(items) != 0 || items == nil {
		t.Fatal("withdrawn content remained indexed", items, err)
	}
}
