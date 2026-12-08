package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestHomepagePaginationUsesSettingAndKeepsSearch(t *testing.T) {
	s, db, _ := fixture(t)
	s.cfg.SearchMode = "server" // Preserve explicit coverage of the compatibility mode.
	if err := db.SetTheme(t.Context(), "operator", "celestia", "set-theme-celestia"); err != nil {
		t.Fatal(err)
	}
	for index := range 10 {
		entry, err := db.CreateEntry(t.Context(), "author", store.EntryInput{Title: fmt.Sprintf("Journal entry %d", index), Slug: fmt.Sprintf("entry-%d", index), Body: "Content", Kind: "post", Format: "markdown", Visibility: "public"}, fmt.Sprintf("create-post-%d", index))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, fmt.Sprintf("publish-post-%d", index)); err != nil {
			t.Fatal(err)
		}
	}
	first := request(s, "GET", "/", "")
	if first.Code != 200 || strings.Count(first.Body.String(), "<article") != 7 {
		t.Fatal("first page size", first.Code, strings.Count(first.Body.String(), "<article"))
	}
	if !strings.Contains(first.Body.String(), `aria-current="page">1</span>`) || !strings.Contains(first.Body.String(), `class="masthead"`) {
		t.Fatal("first page navigation missing")
	}
	second := request(s, "GET", "/?page=2", "")
	if second.Code != 200 || strings.Count(second.Body.String(), "<article") != 3 {
		t.Fatal("second page size", second.Code)
	}
	if strings.Contains(second.Body.String(), `class="masthead"`) {
		t.Fatal("subsequent page repeats long masthead")
	}
	if request(s, "GET", "/?page=3", "").Code != 404 {
		t.Fatal("out-of-range page accepted")
	}
	archive := request(s, "GET", "/archives/?page=2", "")
	if archive.Code != 200 || strings.Count(archive.Body.String(), "<article data-published=") != 10 || strings.Contains(archive.Body.String(), `class="page-numbers"`) {
		t.Fatal("archive must contain all entries without pagination", archive.Code)
	}
	if err := db.SetHomepagePageSize(t.Context(), "operator", 3, "change-page-size"); err != nil {
		t.Fatal(err)
	}
	filtered := request(s, "GET", "/?q=Journal&page=2", "")
	if filtered.Code != 200 || strings.Count(filtered.Body.String(), "<article") != 3 || !strings.Contains(filtered.Body.String(), "q=Journal") {
		t.Fatal("setting or search not preserved")
	}
}

func TestPageLinksRemainBounded(t *testing.T) {
	links := pageLinks("/", "phrase with spaces", 500, 1000)
	if len(links) > 9 || len(links) < 5 {
		t.Fatal("unbounded or missing pages", len(links))
	}
	var current int
	for _, link := range links {
		if link.Current {
			current++
		}
		if !link.Gap && !strings.Contains(link.URL, "q=phrase+with+spaces") {
			t.Fatal("search lost", link.URL)
		}
	}
	if current != 1 {
		t.Fatal("invalid current page count", current)
	}
}
