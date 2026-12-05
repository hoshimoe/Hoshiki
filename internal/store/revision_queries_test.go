package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLegacySQLiteRevisionQueriesBackfillWithoutChangingHistory(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.DB().Exec(schema); err != nil {
		t.Fatal(err)
	}
	created := stamp(time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
	if _, err = s.DB().Exec("INSERT INTO entries VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", "entry", "post", "draft-slug", "owner", "Owner", "published", 2, "draft-rid", "published-rid", created, created, ""); err != nil {
		t.Fatal(err)
	}
	public := EntryInput{Kind: "post", Slug: "published-slug", Title: "Published", Body: "public body", Visibility: "public", PublishedAt: time.Date(2020, 1, 2, 11, 4, 5, 0, time.FixedZone("site", 8*3600)), Taxonomies: []Taxonomy{{ID: "public-tag", Kind: "tag", Name: "Public", Slug: "public-tag"}}}
	working := public
	working.Slug = "draft-slug"
	working.Title = "Draft"
	working.Body = "private draft secret"
	working.Visibility = "private"
	working.Taxonomies = []Taxonomy{{ID: "private-tag", Kind: "tag", Name: "Private", Slug: "private-tag"}}
	original := map[string]string{}
	for id, in := range map[string]EntryInput{"published-rid": public, "draft-rid": working} {
		encoded, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		original[id] = string(encoded)
		if _, err = s.DB().Exec("INSERT INTO entry_revisions VALUES(?,?,?,?,?)", id, "entry", string(encoded), "owner", created); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Ready(testContext); err == nil {
		t.Fatal("unmigrated legacy schema passed readiness")
	}
	for range 2 {
		if err = s.Migrate(); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Ready(testContext); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE entry_revisions SET query_kind='' WHERE id='draft-rid'"); err != nil {
		t.Fatal(err)
	}
	if err = s.Ready(testContext); err == nil {
		t.Fatal("incomplete revision migration passed readiness")
	}
	if err = s.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err = s.Ready(testContext); err != nil {
		t.Fatal(err)
	}
	entries, total, err := s.ListEntries(testContext, ListOptions{Public: true, Query: "public body", Taxonomy: "public-tag"})
	if err != nil || total != 1 || len(entries) != 1 || entries[0].Title != "Published" {
		t.Fatalf("backfilled public query: %#v total=%d err=%v", entries, total, err)
	}
	if _, total, err = s.ListEntries(testContext, ListOptions{Public: true, Query: "private draft secret"}); err != nil || total != 0 {
		t.Fatalf("draft leaked after backfill: %d %v", total, err)
	}
	if entry, err := s.FindEntry(testContext, "/posts/published-slug", true); err != nil || entry.Title != "Published" {
		t.Fatalf("backfilled route: %#v %v", entry, err)
	}
	if entry, err := s.Entry(testContext, "entry", false); err != nil || entry.Title != "Draft" {
		t.Fatalf("working revision changed: %#v %v", entry, err)
	}
	for id, want := range original {
		var got string
		if err = s.db.QueryRow("SELECT input FROM entry_revisions WHERE id=?", id).Scan(&got); err != nil || got != want {
			t.Fatalf("migration rewrote revision %s: %v", id, err)
		}
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM revision_taxonomies").Scan(&count); err != nil || count != 2 {
		t.Fatalf("repeated migration duplicated taxonomies: %d %v", count, err)
	}
}
