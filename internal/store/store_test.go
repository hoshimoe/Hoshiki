package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var testContext = context.Background()

func testStore(t *testing.T) *Store {
	t.Helper()
	if driver := os.Getenv("HOSHIKI_TEST_DATABASE_DRIVER"); driver != "" {
		return remoteTestStore(t, driver, os.Getenv("HOSHIKI_TEST_DATABASE_DSN"))
	}
	s, err := Open(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func input(title string) EntryInput {
	return EntryInput{Kind: "post", Slug: "hello", Title: title, Body: "Hello **world**", Format: "markdown", Visibility: "public", AllowComments: true, AllowFeed: true, AuthorName: "Hoshi"}
}
func published(t *testing.T, s *Store) Entry {
	t.Helper()
	e, err := s.CreateEntry(testContext, "admin", input("First"), ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestDraftPublicationAndIdempotency(t *testing.T) {
	s := testStore(t)
	key := ID()
	e, err := s.CreateEntry(testContext, "admin", input("First"), key)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.CreateEntry(testContext, "admin", input("First"), key)
	if err != nil || retry.ID != e.ID {
		t.Fatalf("create retry: %v %#v", err, retry)
	}
	if _, err = s.CreateEntry(testContext, "admin", input("Different"), key); !errors.Is(err, ErrConflict) {
		t.Fatalf("key conflict: %v", err)
	}
	if _, err = s.Entry(testContext, e.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("draft leaked: %v", err)
	}
	e, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	visible, err := s.Entry(testContext, e.ID, true)
	if err != nil || visible.Title != "First" {
		t.Fatal(err)
	}
	changed := input("Second")
	changed.Slug = "second"
	changed.Visibility = "private"
	e, err = s.SaveEntry(testContext, "admin", e.ID, e.Revision, changed, ID())
	if err != nil {
		t.Fatal(err)
	}
	stillVisible, err := s.Entry(testContext, e.ID, true)
	if err != nil || stillVisible.Title != "First" || stillVisible.Slug != "hello" || stillVisible.UpdatedAt != visible.UpdatedAt {
		t.Fatalf("draft changed public: %#v %v", stillVisible, err)
	}
	listed, total, err := s.ListEntries(testContext, ListOptions{Public: true})
	if err != nil || total != 1 || len(listed) != 1 || listed[0].Title != visible.Title || listed[0].UpdatedAt != visible.UpdatedAt || listed[0].WorkingRevisionID != "" || listed[0].AuthorID != "" {
		t.Fatalf("public list projection leaked working state: %#v %v", listed, err)
	}
	sitemap, err := s.PublicSitemap(testContext)
	if err != nil || len(sitemap) != 1 || sitemap[0].Slug != visible.Slug || sitemap[0].UpdatedAt != visible.UpdatedAt || sitemap[0].Body != "" || sitemap[0].AuthorID != "" {
		t.Fatalf("sitemap projection leaked working state: %#v %v", sitemap, err)
	}
	if _, err = s.SaveEntry(testContext, "admin", e.ID, e.Revision-1, changed, ID()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale write: %v", err)
	}
	e, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Entry(testContext, e.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("private public: %v", err)
	}
	if sitemap, err := s.PublicSitemap(testContext); err != nil || len(sitemap) != 0 {
		t.Fatalf("private entry listed in sitemap: %#v %v", sitemap, err)
	}
	revs, err := s.Revisions(testContext, e.ID)
	if err != nil || len(revs) != 2 {
		t.Fatalf("revisions %d %v", len(revs), err)
	}
}

func TestAnonymousLegacyPendingCommentIsPrivate(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	_, err := s.db.Exec(`INSERT INTO comments VALUES(?,?,NULL,'','Legacy author','Pending secret','pending',1,?,?,?)`, ID(), e.ID, now(), now(), "legacy-pending")
	if err != nil {
		t.Fatal(err)
	}
	comments, total, err := s.ListComments(testContext, e.ID, "", false, 1, 100)
	if err != nil || total != 0 || len(comments) != 0 {
		t.Fatalf("anonymous pending leaked: %#v total=%d err=%v", comments, total, err)
	}
	public, err := s.ExportSnapshot(testContext, true)
	if err != nil || len(public.Comments) != 0 {
		t.Fatalf("public export leaked pending: %#v %v", public.Comments, err)
	}
}

func TestMediaUploadIdempotency(t *testing.T) {
	s := testStore(t)
	m := Media{ID: ID(), StorageKey: ID(), Name: "image.png", MIME: "image/png", Size: 128, Checksum: "sha256-value"}
	key := ID()
	first, err := s.SaveMedia(testContext, "uploader", m, key)
	if err != nil {
		t.Fatal(err)
	}
	m.ID, m.StorageKey = ID(), ID()
	m.CreatedAt = time.Now().Add(time.Hour)
	retry, err := s.SaveMedia(testContext, "uploader", m, key)
	if err != nil || retry.ID != first.ID || retry.StorageKey != first.StorageKey {
		t.Fatalf("media replay %#v %v", retry, err)
	}
	m.Checksum = "other-file"
	if _, err = s.SaveMedia(testContext, "uploader", m, key); !errors.Is(err, ErrConflict) {
		t.Fatalf("different file reused key: %v", err)
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM media").Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate upload row count=%d err=%v", count, err)
	}
}

func TestThemeSwitchIdempotencyAndExport(t *testing.T) {
	s := testStore(t)
	if theme, err := s.Theme(testContext); err != nil || theme != "" {
		t.Fatalf("initial theme %q %v", theme, err)
	}
	key := ID()
	if err := s.SetTheme(testContext, "admin", "typecho-g", key); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTheme(testContext, "admin", "typecho-g", key); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTheme(testContext, "admin", "other", key); !errors.Is(err, ErrConflict) {
		t.Fatalf("theme key reuse %v", err)
	}
	if err := s.SetTheme(testContext, "admin", "other", ID()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTheme(testContext, "admin", "typecho-g", key); err != nil {
		t.Fatal(err)
	}
	if theme, err := s.Theme(testContext); err != nil || theme != "other" {
		t.Fatalf("retry reverted current theme %q %v", theme, err)
	}
	for _, public := range []bool{false, true} {
		snapshot, err := s.ExportSnapshot(testContext, public)
		if err != nil || string(snapshot.Settings["theme"]) != `"other"` {
			t.Fatalf("theme export %#v %v", snapshot.Settings, err)
		}
		if _, err := s.ImportSnapshot(testContext, snapshot); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrateRejectsFutureSchema(t *testing.T) {
	s := testStore(t)
	if _, err := s.db.Exec("UPDATE hoshiki_schema SET version=99"); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err == nil {
		t.Fatal("migration accepted a future schema")
	}
	if err := s.Ready(testContext); err == nil {
		t.Fatal("future schema is ready")
	}
	var version int
	if err := s.db.QueryRow("SELECT version FROM hoshiki_schema").Scan(&version); err != nil || version != 99 {
		t.Fatalf("future schema was changed %d %v", version, err)
	}
}

func TestNewEntryReusesImportedTaxonomyIdentity(t *testing.T) {
	s := testStore(t)
	legacy := Taxonomy{ID: LegacyID("old-site", "taxonomy", "7"), Kind: "category", Name: "Existing category", Slug: "existing-category"}
	if _, err := s.ImportSnapshot(testContext, Snapshot{Version: 1, Source: "old-site", Checksum: "one", Taxonomies: []Taxonomy{legacy}}); err != nil {
		t.Fatal(err)
	}
	in := input("A new article")
	in.Taxonomies = []Taxonomy{{Kind: legacy.Kind, Name: legacy.Name, Slug: legacy.Slug}}
	e, err := s.CreateEntry(testContext, "author", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Taxonomies) != 1 || e.Taxonomies[0].ID != legacy.ID {
		t.Fatalf("taxonomy identity changed: %#v", e.Taxonomies)
	}
	all, err := s.AllTaxonomies(testContext)
	if err != nil || len(all) != 1 {
		t.Fatalf("duplicated taxonomy %#v %v", all, err)
	}
}

func TestConcurrentSaveOneWinner(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.SaveEntry(testContext, "admin", e.ID, e.Revision, input("Concurrent"), ID())
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("success=%d conflict=%d", successes, conflicts)
	}
}

func TestCommentsLimitsLinksAndTreePrivacy(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	key := ID()
	in := CommentInput{EntryID: e.ID, Body: "Hello", AuthorName: "Reader"}
	if _, err := s.AddComment(testContext, "", in, key); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	for _, text := range []string{"HTTPS://x.test", "ｗｗｗ.example.com", "[label](/path)", "<a href='x'>x</a>", "h\u200bttps://x.test"} {
		in.Body = text
		if _, err := s.AddComment(testContext, "reader", in, ID()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("link accepted %q: %v", text, err)
		}
	}
	in.Body = "Hello"
	c, err := s.AddComment(testContext, "reader", in, key)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := s.AddComment(testContext, "reader", in, key); err != nil || replay.ID != c.ID {
		t.Fatalf("comment retry %v", err)
	}
	in.Body = "Second"
	if _, err = s.AddComment(testContext, "reader", in, ID()); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate %v", err)
	}
	child, err := s.AddComment(testContext, "another", CommentInput{EntryID: e.ID, ParentID: c.ID, Body: "Reply"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeComment(testContext, "admin", c.ID, c.Revision, "hidden", ID(), true); err != nil {
		t.Fatal(err)
	}
	rows, total, err := s.ListComments(testContext, e.ID, "", false, 1, 20)
	if err != nil || total != 2 {
		t.Fatalf("list %v count %d", err, total)
	}
	if rows[0].ID != child.ID || rows[1].ID != c.ID || rows[1].Body != "" || rows[1].AuthorName != "" {
		t.Fatalf("hidden parent leaked or tree lost %#v", rows)
	}
	if _, err = s.ChangeComment(testContext, "stranger", child.ID, child.Revision, "deleted", ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign deletion %v", err)
	}
	if _, err = s.ChangeComment(testContext, "another", child.ID, child.Revision, "deleted", ID(), false); err != nil {
		t.Fatal(err)
	}
	rows, _, err = s.ListComments(testContext, e.ID, "", false, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rows {
		if c.Body != "" {
			t.Fatalf("deleted body %q", c.Body)
		}
	}
}

func TestRestrictionsAndPendingAreDurable(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	if err := s.RestrictMember(testContext, "admin", "reader", "spam", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "hello"}, ID()); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if err := s.UnrestrictMember(testContext, "admin", "reader"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCommentPolicy(testContext, "admin", CommentPolicy{Moderated: true}); err != nil {
		t.Fatal(err)
	}
	c, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "hello"}, ID())
	if err != nil || c.Status != "pending" {
		t.Fatal(err)
	}
	rows, total, err := s.ListComments(testContext, e.ID, "stranger", false, 1, 20)
	if err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("pending leaked: %#v %v", rows, err)
	}
	rows, total, err = s.ListComments(testContext, e.ID, "reader", false, 1, 20)
	if err != nil || total != 1 || !rows[0].CanWithdraw {
		t.Fatalf("own pending: %#v %v", rows, err)
	}
}

func TestMediaVisibilityAndRestore(t *testing.T) {
	s := testStore(t)
	media := Media{ID: ID(), StorageKey: "safe-key", Name: "image.png", MIME: "image/png", Size: 20, Checksum: "abc"}
	if err := s.AddMedia(testContext, "admin", media); err != nil {
		t.Fatal(err)
	}
	in := input("First")
	in.MediaIDs = []string{media.ID}
	e, err := s.CreateEntry(testContext, "admin", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if visible, err := s.MediaPublic(testContext, media.ID); err != nil || visible {
		t.Fatal("draft media exposed", err)
	}
	e, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	if visible, err := s.MediaPublic(testContext, media.ID); err != nil || !visible {
		t.Fatal("published media unavailable", err)
	}
	in.MediaIDs = nil
	e, err = s.SaveEntry(testContext, "admin", e.ID, e.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if visible, _ := s.MediaPublic(testContext, media.ID); !visible {
		t.Fatal("draft prematurely revoked media")
	}
	e, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	if visible, _ := s.MediaPublic(testContext, media.ID); visible {
		t.Fatal("historical revision exposed media")
	}
	revisions, _ := s.Revisions(testContext, e.ID)
	e, err = s.RestoreRevision(testContext, "admin", e.ID, revisions[len(revisions)-1].ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	if visible, _ := s.MediaPublic(testContext, media.ID); visible {
		t.Fatal("restored working draft exposed media")
	}
	if _, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	if visible, _ := s.MediaPublic(testContext, media.ID); !visible {
		t.Fatal("restored published media not visible")
	}
}

func TestImportAndPortableRoundTrip(t *testing.T) {
	s := testStore(t)
	id := LegacyID("source", "entry", "1")
	comment := LegacyID("source", "comment", "2")
	snapshot := Snapshot{Version: 1, Source: "source", Checksum: "abc", Entries: []Entry{{ID: id, LegacyID: "1", Kind: "post", Slug: "文章", Title: "Old", Body: "old markdown", Format: "markdown", Visibility: "public", Status: "published", PublishedAt: time.Unix(1660000000, 0), CreatedAt: time.Unix(1660000000, 0), UpdatedAt: time.Unix(1660000000, 0), AllowComments: true}}, Comments: []Comment{{ID: comment, LegacyID: "2", EntryID: id, AuthorName: "Visitor", Body: "Old reply", Status: "published", CreatedAt: time.Unix(1660000001, 0)}}, Aliases: []Alias{{Path: "/archives/1/", EntryID: id}}, Taxonomies: []Taxonomy{{ID: "empty", Kind: "category", Name: "Empty", Slug: "empty"}}}
	r, err := s.ImportSnapshot(testContext, snapshot)
	if err != nil || r.Entries != 1 || r.Comments != 1 {
		t.Fatalf("import %#v %v", r, err)
	}
	r, err = s.ImportSnapshot(testContext, snapshot)
	if err != nil || r.Skipped != 2 {
		t.Fatalf("repeat %#v %v", r, err)
	}
	if e, err := s.FindEntry(testContext, "/archives/1/", true); err != nil || e.ID != id {
		t.Fatal(err)
	}
	e, _ := s.Entry(testContext, id, false)
	in := input("Working")
	in.Slug = "new-slug"
	e, err = s.SaveEntry(testContext, "admin", id, e.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	exported, err := s.ExportSnapshot(testContext, false)
	if err != nil {
		t.Fatal(err)
	}
	target := testStore(t)
	if _, err = target.ImportSnapshot(testContext, exported); err != nil {
		t.Fatal(err)
	}
	public, err := target.Entry(testContext, id, true)
	if err != nil || public.Title != "Old" {
		t.Fatalf("public lost %#v %v", public, err)
	}
	working, err := target.Entry(testContext, id, false)
	if err != nil || working.Title != "Working" {
		t.Fatalf("working lost %#v %v", working, err)
	}
	taxonomies, err := target.AllTaxonomies(testContext)
	if err != nil || len(taxonomies) != 1 {
		t.Fatalf("empty taxonomy lost %v", err)
	}
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	err = target.Backup(testContext, backupPath)
	if target.Driver() == "sqlite" {
		if err != nil {
			t.Fatal(err)
		}
	} else {
		if err == nil {
			t.Fatal("SQL backend silently created a local SQLite backup")
		}
		if _, statErr := os.Stat(backupPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("SQL backup created a file: %v", statErr)
		}
	}
}

func TestAliasCannotBeHijacked(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	in := input("Updated")
	in.Slug = "new"
	e, err := s.SaveEntry(testContext, "admin", e.ID, e.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishEntry(testContext, "admin", e.ID, e.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateEntry(testContext, "admin", input("Hijack"), ID()); !errors.Is(err, ErrConflict) {
		t.Fatalf("alias hijack %v", err)
	}
}
