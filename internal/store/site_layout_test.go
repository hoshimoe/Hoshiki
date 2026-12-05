package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func layoutEntry(t *testing.T, s *Store, kind, slug string) Entry {
	t.Helper()
	input := EntryInput{Kind: kind, Slug: slug, Title: slug}
	if kind == "page" {
		input.PageTemplate = "builtin-home"
	}
	entry, err := s.CreateEntry(t.Context(), "owner", input, "layout-entry-"+slug)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestSiteLayoutRevisionAndReferences(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	defaults, err := s.SiteLayout(ctx)
	if err != nil || defaults.Revision != 1 || len(defaults.HeaderLinks) != 4 || len(defaults.FooterLinks) != 3 {
		t.Fatalf("default layout: %#v %v", defaults, err)
	}
	page := layoutEntry(t, s, "page", "homepage-draft")
	post := layoutEntry(t, s, "post", "normal-post")
	newLayout := SiteLayout{HeaderEnabled: true, HeaderTitle: "  Custom title  ", HomePageID: page.ID,
		HeaderLinks: []SiteLayoutLink{{PageID: page.ID, Group: "  Pages  "}}, FooterLinks: []SiteLayoutLink{}}
	wrote, err := s.SetSiteLayout(ctx, "owner", 1, newLayout, "layout-first-write")
	if err != nil || wrote.Revision != 2 || wrote.HeaderTitle != "Custom title" || wrote.HeaderLinks[0].Label != "" || wrote.HeaderLinks[0].Group != "Pages" {
		t.Fatalf("normalized saved layout: %#v %v", wrote, err)
	}
	replay, err := s.SetSiteLayout(ctx, "owner", 1, newLayout, "layout-first-write")
	if err != nil || !reflect.DeepEqual(replay, wrote) {
		t.Fatalf("layout replay: %#v %v", replay, err)
	}
	if _, err := s.SetSiteLayout(ctx, "owner", 1, newLayout, "layout-stale-write"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale layout write: %v", err)
	}
	newLayout.HomePageID = post.ID
	if _, err := s.SetSiteLayout(ctx, "owner", 1, newLayout, "layout-first-write"); !errors.Is(err, ErrConflict) {
		t.Fatalf("same idempotency key accepted different layout: %v", err)
	}
	if _, err := s.SetSiteLayout(ctx, "owner", 2, newLayout, "layout-post-target"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("post used for homepage: %v", err)
	}
	newLayout.HomePageID = ""
	newLayout.HeaderLinks = []SiteLayoutLink{{PageID: "missing"}}
	if _, err := s.SetSiteLayout(ctx, "owner", 2, newLayout, "layout-missing-page"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing page accepted: %v", err)
	}
	for _, target := range []string{"//not-local.test", "/%2fnot-local.test", "javascript:alert(1)", "https://user:pass@example.test", "/path%0a"} {
		newLayout.HeaderLinks = []SiteLayoutLink{{Label: "Link", URL: target}}
		if _, err := s.SetSiteLayout(ctx, "owner", 2, newLayout, "layout-unsafe-link"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unsafe layout link %q: %v", target, err)
		}
	}
	newLayout.HeaderLinks = []SiteLayoutLink{{URL: "/about"}}
	if _, err := s.SetSiteLayout(ctx, "owner", 2, newLayout, "layout-url-without-label"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("direct URL without label accepted: %v", err)
	}
	read, err := s.SiteLayout(ctx)
	if err != nil || !reflect.DeepEqual(read, wrote) {
		t.Fatalf("rejected operations changed layout: %#v %v", read, err)
	}
}

func TestSiteLayoutPrivateAndPublicSnapshots(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	draft := layoutEntry(t, s, "page", "private-home")
	visible := layoutEntry(t, s, "page", "public-page")
	if _, err := s.PublishEntry(ctx, "owner", visible.ID, visible.Revision, "layout-public-page"); err != nil {
		t.Fatal(err)
	}
	layout := SiteLayout{HomePageID: draft.ID, HeaderEnabled: true, FooterEnabled: false, FooterText: "Unpublished footer",
		HeaderLinks: []SiteLayoutLink{{PageID: visible.ID}, {PageID: draft.ID, Label: "Unpublished target"}},
		FooterLinks: []SiteLayoutLink{{Label: "Hidden external link", URL: "https://example.test/"}}}
	wrote, err := s.SetSiteLayout(ctx, "owner", 1, layout, "layout-save-projection")
	if err != nil {
		t.Fatal(err)
	}
	private, err := s.ExportSnapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	copy := testStore(t)
	if _, err := copy.ImportSnapshot(ctx, private); err != nil {
		t.Fatal(err)
	}
	read, err := copy.SiteLayout(ctx)
	if err != nil || !reflect.DeepEqual(read, wrote) {
		t.Fatalf("private layout did not round-trip: %#v %v", read, err)
	}
	public, err := s.ExportSnapshot(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	projected, err := decodeSiteLayout(public.Settings[siteLayoutKey])
	if err != nil || projected.HomePageID != "" || !slices.Equal(projected.HeaderLinks, []SiteLayoutLink{{PageID: visible.ID}}) || projected.FooterText != "" || len(projected.FooterLinks) != 0 {
		t.Fatalf("public layout exposed disabled or unpublished content: %#v %v", projected, err)
	}
	pubCopy := testStore(t)
	if _, err := pubCopy.ImportSnapshot(ctx, public); err != nil {
		t.Fatal(err)
	}
	read, err = pubCopy.SiteLayout(ctx)
	if err != nil || !reflect.DeepEqual(read, projected) {
		t.Fatalf("public layout did not round-trip: %#v %v", read, err)
	}
	draft, err = s.PublishEntry(ctx, "owner", draft.ID, draft.Revision, "layout-release-target")
	if err != nil {
		t.Fatal(err)
	}
	public, err = s.ExportSnapshot(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	projected, err = decodeSiteLayout(public.Settings[siteLayoutKey])
	if err != nil || projected.HomePageID != draft.ID || !slices.Equal(projected.HeaderLinks, wrote.HeaderLinks) {
		t.Fatalf("published target did not appear in projection: %#v %v", projected, err)
	}
}

func TestCreateCategorySharesExistingTaxonomyIdentity(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	category, err := s.CreateCategory(ctx, "owner", "手記", "日記-2026", "category-create")
	if err != nil || category.Kind != "category" || category.ID == "" {
		t.Fatalf("create category: %#v %v", category, err)
	}
	seen, err := s.AllTaxonomies(ctx)
	if err != nil || !slices.Contains(seen, category) {
		t.Fatalf("empty category was not selectable: %#v %v", seen, err)
	}
	post, err := s.CreateEntry(ctx, "owner", EntryInput{Slug: "category-post", Title: "Post", Taxonomies: []Taxonomy{
		{Kind: category.Kind, Name: category.Name, Slug: category.Slug},
	}}, "category-post-create")
	if err != nil || len(post.Taxonomies) != 1 || post.Taxonomies[0].ID != category.ID {
		t.Fatalf("entry did not reuse category: %#v %v", post.Taxonomies, err)
	}
	reused, err := s.CreateCategory(ctx, "owner", category.Name, category.Slug, "category-reuse")
	if err != nil || reused != category {
		t.Fatalf("same category name and slug: %#v %v", reused, err)
	}
	if _, err := s.CreateCategory(ctx, "owner", "另一個名稱", category.Slug, "category-overwrite"); !errors.Is(err, ErrConflict) {
		t.Fatalf("existing category renamed by creation: %v", err)
	}
	if _, err := s.CreateCategory(ctx, "owner", category.Name, "another-slug", "category-create"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate idempotency key accepted: %v", err)
	}
	if _, err := s.CreateCategory(ctx, "owner", "Invalid slug", "../other", "category-invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe category slug accepted: %v", err)
	}
}
