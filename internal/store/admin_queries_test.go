package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAdminFilteredPagination(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	for n := 0; n < 7; n++ {
		c, err := s.AddComment(testContext, fmt.Sprint("reader", n), CommentInput{EntryID: e.ID, Body: fmt.Sprint("search ", n)}, ID())
		if err != nil {
			t.Fatal(err)
		}
		if n%2 == 0 {
			if _, err = s.ModerateComments(testContext, "owner", []string{c.ID}, "spam"); err != nil {
				t.Fatal(err)
			}
		}
	}
	seen := map[string]bool{}
	for page := 1; page <= 2; page++ {
		rows, total, err := s.AdminComments(testContext, AdminCommentOptions{Page: page, Limit: 2, Status: "spam", EntryID: e.ID, Query: "search"})
		if err != nil || total != 4 || len(rows) != 2 {
			t.Fatal(page, total, len(rows), err)
		}
		for _, row := range rows {
			if seen[row.ID] || row.Status != "spam" {
				t.Fatal("filter/page overlap", row)
			}
			seen[row.ID] = true
		}
	}
	for n := 0; n < 5; n++ {
		mime := "image/png"
		if n%2 == 0 {
			mime = "application/pdf"
		}
		err := s.AddMedia(testContext, "owner", Media{ID: ID(), StorageKey: ID(), Name: fmt.Sprintf("asset-%d", n), MIME: mime, Size: 1, Checksum: fmt.Sprintf("%064d", n), CreatedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, total, err := s.AdminMedia(testContext, AdminMediaOptions{Page: 2, Limit: 2, Kind: "document", Query: "asset"})
	if err != nil || total != 3 || len(rows) != 1 || rows[0].MIME != "application/pdf" {
		t.Fatal(total, len(rows), err)
	}
	if _, _, err := s.AdminMedia(testContext, AdminMediaOptions{Kind: "invalid"}); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, _, err := s.AdminComments(testContext, AdminCommentOptions{Status: "invalid"}); err != ErrInvalid {
		t.Fatal(err)
	}
}

// Search text is matched literally on every backend: % and _ are not
// wildcards, and neither ! nor a backslash escapes the character after it.
func TestSearchMatchesLikeMetacharactersLiterally(t *testing.T) {
	s := testStore(t)
	names := []string{"100% done", "1000 done", "snake_case", "snakeXcase", "bang!mark", "bangmark", `back\slash`, "backslash"}
	for n, name := range names {
		in := input(name)
		in.Slug = fmt.Sprint("literal-", n)
		e, err := s.CreateEntry(testContext, "admin", in, ID())
		if err != nil {
			t.Fatal(err)
		}
		if e, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID()); err != nil {
			t.Fatal(err)
		}
		if _, err = s.AddComment(testContext, fmt.Sprint("reader", n), CommentInput{EntryID: e.ID, Body: "re: " + name}, ID()); err != nil {
			t.Fatal(err)
		}
		if err = s.AddMedia(testContext, "owner", Media{ID: ID(), StorageKey: ID(), Name: name, MIME: "application/pdf", Size: 1, Checksum: fmt.Sprintf("%064d", n), CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		addAccessMember(t, s, name)
	}
	for query, want := range map[string]string{"%": "100% done", "0%": "100% done", "_": "snake_case", "e_c": "snake_case", "g!m": "bang!mark", "!": "bang!mark", `k\s`: `back\slash`, `\`: `back\slash`} {
		entries, total, err := s.ListEntries(testContext, ListOptions{Public: true, Kind: "post", Query: query})
		if err != nil || total != 1 || len(entries) != 1 || entries[0].Title != want {
			t.Errorf("entries for %q: %d %v, want only %q", query, total, err, want)
		}
		comments, total, err := s.AdminComments(testContext, AdminCommentOptions{Query: query})
		if err != nil || total != 1 || len(comments) != 1 || comments[0].Body != "re: "+want {
			t.Errorf("comments for %q: %d %v, want only %q", query, total, err, want)
		}
		media, total, err := s.AdminMedia(testContext, AdminMediaOptions{Query: query})
		if err != nil || total != 1 || len(media) != 1 || media[0].Name != want {
			t.Errorf("media for %q: %d %v, want only %q", query, total, err, want)
		}
		members, total, err := s.ListMembers(testContext, 1, 20, query, "")
		if err != nil || total != 1 || len(members) != 1 || members[0].Member.DisplayName != want {
			t.Errorf("members for %q: %d %v, want only %q", query, total, err, want)
		}
	}
}

func TestListEntriesActiveStatusExcludesOnlyTrash(t *testing.T) {
	s := testStore(t)
	create := func(actor, kind, slug, state string) {
		t.Helper()
		in := input(slug)
		in.Kind, in.Slug = kind, slug
		e, err := s.CreateEntry(testContext, actor, in, ID())
		if err != nil {
			t.Fatal(err)
		}
		if state == "published" || state == "trash" {
			if e, err = s.PublishEntry(testContext, actor, e.ID, e.Revision, ID()); err != nil {
				t.Fatal(err)
			}
		}
		if state == "trash" {
			if _, err = s.SetEntryState(testContext, actor, e.ID, e.Revision, "trash", ID()); err != nil {
				t.Fatal(err)
			}
		}
	}
	create("alice", "post", "alice-published", "published")
	create("alice", "post", "alice-draft", "draft")
	create("alice", "post", "alice-trash", "trash")
	create("bob", "post", "bob-published", "published")
	create("bob", "page", "bob-trash", "trash")

	list := func(options ListOptions, author string) (string, int) {
		t.Helper()
		var entries []Entry
		var total int
		var err error
		if author == "" {
			entries, total, err = s.ListEntries(testContext, options)
		} else {
			entries, total, err = s.ListEntriesByAuthor(testContext, options, author)
		}
		if err != nil {
			t.Fatal(options, author, err)
		}
		titles := make([]string, 0, len(entries))
		for _, entry := range entries {
			titles = append(titles, entry.Title)
		}
		slices.Sort(titles)
		return strings.Join(titles, ","), total
	}
	for _, test := range []struct {
		name    string
		options ListOptions
		author  string
		want    string
		total   int
	}{
		{"every status", ListOptions{}, "", "alice-draft,alice-published,alice-trash,bob-published,bob-trash", 5},
		{"active", ListOptions{Status: ListStatusActive}, "", "alice-draft,alice-published,bob-published", 3},
		{"published", ListOptions{Status: "published"}, "", "alice-published,bob-published", 2},
		{"draft", ListOptions{Status: "draft"}, "", "alice-draft", 1},
		{"trash", ListOptions{Status: "trash"}, "", "alice-trash,bob-trash", 2},
		{"active pages", ListOptions{Status: ListStatusActive, Kind: "page"}, "", "", 0},
		{"active and search", ListOptions{Status: ListStatusActive, Query: "alice"}, "", "alice-draft,alice-published", 2},
		{"active by author", ListOptions{Status: ListStatusActive}, "alice", "alice-draft,alice-published", 2},
		{"active by other author", ListOptions{Status: ListStatusActive}, "bob", "bob-published", 1},
		{"trash by author", ListOptions{Status: "trash"}, "bob", "bob-trash", 1},
		{"public ignores status", ListOptions{Public: true, Status: ListStatusActive}, "", "alice-published,bob-published", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, total := list(test.options, test.author)
			if got != test.want || total != test.total {
				t.Fatalf("%+v listed %q (%d), want %q (%d)", test.options, got, total, test.want, test.total)
			}
		})
	}
	// The total counts the whole filtered set, not the visible page.
	page, total, err := s.ListEntries(testContext, ListOptions{Status: ListStatusActive, Page: 2, Limit: 2})
	if err != nil || total != 3 || len(page) != 1 {
		t.Fatalf("second page of active entries: %d entries of %d, %v", len(page), total, err)
	}
}
