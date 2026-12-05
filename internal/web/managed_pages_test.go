package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestManagedPagesUseTemplatesAndKeepIndependentPagination(t *testing.T) {
	s, db, _ := fixture(t)
	ctx := t.Context()
	one := 1
	if _, err := db.SetReadingPolicy(ctx, "owner", store.ReadingPolicyPatch{HomePageSize: &one, CommentPageSize: &one, LinksPageSize: &one}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	category := store.Taxonomy{ID: store.ID(), Kind: "category", Name: "News", Slug: "news"}
	for _, name := range []string{"one", "two", "other"} {
		in := store.EntryInput{Title: name, Slug: name, Kind: "post", Body: "public body", Visibility: "public"}
		if name != "other" {
			in.Taxonomies = []store.Taxonomy{category}
		}
		e, err := db.CreateEntry(ctx, "owner", in, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.PublishEntry(ctx, "owner", e.ID, e.Revision, store.ID()); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Alpha", "Beta"} {
		if _, err := db.CreateFriend(ctx, "owner", store.FriendInput{Name: name, URL: "https://example.test/" + name, Visible: true}, store.ID()); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"home", "archive", "section", "friends"} {
		in := store.EntryInput{Kind: "page", Slug: "custom-" + kind, Title: "Custom " + kind, PageTemplate: "builtin-" + kind, Visibility: "public", AllowComments: true}
		if kind != "friends" {
			in.Taxonomies = []store.Taxonomy{category}
		}
		e, err := db.CreateEntry(ctx, "owner", in, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		e, err = db.PublishEntry(ctx, "owner", e.ID, e.Revision, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "http://localhost:26820/"+in.Slug+"?page=2", nil)
		p, err := s.prepareEntryPage(r, e)
		if err != nil {
			t.Fatal(kind, err)
		}
		if p.PageKind != kind || !p.IndependentCommentPage || p.CommentPage != 1 {
			t.Fatalf("%s wrong page model %#v", kind, p)
		}
		if kind == "friends" {
			if p.Friends == nil || !strings.HasPrefix(p.FriendsPrevious, "/custom-friends?") || len(p.Friends.Items) != 1 {
				t.Fatal("friends bound to legacy slug", p.FriendsPrevious, p.Friends)
			}
		} else if kind == "archive" {
			if len(p.Entries) != 2 {
				t.Fatal("archive category projection", len(p.Entries))
			}
		} else if len(p.Entries) != 1 || p.PageCount != 2 || !strings.HasPrefix(p.Previous, "/custom-"+kind+"?") {
			t.Fatal("collection pagination", kind, p.PageCount, p.Previous, len(p.Entries))
		}
	}
}

func TestPublishedPageOverridesLegacyArchiveRoute(t *testing.T) {
	s, db, _ := fixture(t)
	s.cfg.SearchMode = "server" // This test covers the old route's server-search compatibility.
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "page", Slug: "archives", Title: "My archive", Body: "Custom archive body", PageTemplate: "wide", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/archives", "/archives/", "/archives?q=test"} {
		w := request(s, "GET", path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Custom archive body") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}

func TestSiteNavigationNeverProjectsDraftTargets(t *testing.T) {
	s, db, _ := fixture(t)
	draft, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "page", Slug: "secret-page", Title: "Private working title", Body: "Private body"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	layout := store.DefaultSiteLayout()
	layout.HeaderLinks = []store.SiteLayoutLink{{PageID: draft.ID, Label: "Secret navigation"}, {URL: "/archives/", Label: "Archive"}}
	layout.HomePageID = draft.ID
	if _, err := db.SetSiteLayout(t.Context(), "owner", layout.Revision, layout, store.ID()); err != nil {
		t.Fatal(err)
	}
	var p page
	if err := s.applySiteLayout(t.Context(), "/", &p); err != nil {
		t.Fatal(err)
	}
	if len(p.HeaderNavigation) != 1 || p.HeaderNavigation[0].Label != "Archive" || p.SiteLayout.HomePageID != "" || len(p.SiteLayout.HeaderLinks) != 0 {
		t.Fatal("draft navigation projected", p.HeaderNavigation, p.SiteLayout)
	}
	w := request(s, "GET", "/", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "Private working title") {
		t.Fatal("draft homepage leaked", w.Code)
	}
	if _, err = db.PublishEntry(t.Context(), "owner", draft.ID, draft.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	w = request(s, "GET", "/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Private body") {
		t.Fatal("published homepage unavailable", w.Code, w.Body.String())
	}
}
