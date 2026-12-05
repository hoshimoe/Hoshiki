package web

import (
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestReaderOutlineAppliesToPostsAndStandardPublicPagesOnly(t *testing.T) {
	s, db, _ := fixture(t)
	for _, spec := range []struct {
		kind, slug, template string
	}{
		{"post", "outline-post", ""},
		{"page", "outline-page", ""},
		{"page", "outline-wide", "wide"},
		{"page", "outline-home", "builtin-home"},
		{"page", "outline-friends", "builtin-friends"},
		{"page", "links", ""},
	} {
		entry, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{
			Kind: spec.kind, Slug: spec.slug, Title: "Outline " + spec.slug, PageTemplate: spec.template,
			Body: "## First\n\nReading\n\n### Detail\n\n## Next", Format: "markdown", Visibility: "public",
		}, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.PublishEntry(t.Context(), "owner", entry.ID, entry.Revision, store.ID()); err != nil {
			t.Fatal(err)
		}
	}
	for _, theme := range []string{"paper", "midnight", "lumen", "celestia"} {
		if err := db.SetTheme(t.Context(), "owner", theme, store.ID()); err != nil {
			t.Fatal(err)
		}
		post := request(s, "GET", "/posts/outline-post", "")
		for _, marker := range []string{`data-reader-outline hidden`, `aria-label="文章章節"`, `/assets/reader-outline.js`, `/assets/reader-outline.css`, `/assets/translation.js`, `id="first"`, `id="detail"`} {
			if post.Code != 200 || !strings.Contains(post.Body.String(), marker) {
				t.Fatalf("%s post missing %q: %d", theme, marker, post.Code)
			}
		}
		stdPage := request(s, "GET", "/outline-page", "")
		for _, marker := range []string{`data-reader-outline hidden`, `aria-label="文章章節"`, `/assets/reader-outline.js`, `/assets/reader-outline.css`, `id="first"`, `id="detail"`} {
			if stdPage.Code != 200 || !strings.Contains(stdPage.Body.String(), marker) {
				t.Fatalf("%s standard page missing %q: %d", theme, marker, stdPage.Code)
			}
		}
		if strings.Contains(stdPage.Body.String(), "data-translation-root") || strings.Contains(stdPage.Body.String(), "data-translation-menu") {
			t.Fatalf("%s standard page unexpectedly enabled post-only translation controls", theme)
		}
		if !strings.Contains(stdPage.Body.String(), "/assets/translation.js") || !strings.Contains(stdPage.Body.String(), "data-global-translation") || !strings.Contains(stdPage.Body.String(), "data-floating-translation-toggle") {
			t.Fatalf("%s standard page missing global/floating translation support", theme)
		}
		for _, path := range []string{"/outline-wide", "/outline-home", "/outline-friends", "/links"} {
			managed := request(s, "GET", path, "")
			if managed.Code != 200 || strings.Contains(managed.Body.String(), "data-reader-outline") || strings.Contains(managed.Body.String(), "reader-outline.js") {
				t.Fatalf("%s managed/friends page %s unexpectedly has reader outline: %d", theme, path, managed.Code)
			}
			if !strings.Contains(managed.Body.String(), "data-floating-translation-toggle") {
				t.Fatalf("%s page %s missing floating dock language switcher", theme, path)
			}
		}
	}
	for _, asset := range []string{"reader-outline.js", "reader-outline.css"} {
		if response := request(s, "GET", "/assets/"+asset, ""); response.Code != 200 {
			t.Fatal("reader asset missing", asset, response.Code)
		}
	}
}
