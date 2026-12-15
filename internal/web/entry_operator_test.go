package web

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/media"
)

type operatorRepository struct {
	store.Repository
	attempts []string
	refs     []string
}

func (r *operatorRepository) ReadingPolicy(context.Context, int) (store.ReadingPolicy, error) {
	return store.ReadingPolicy{PostSlugMode: "cid"}, nil
}
func (r *operatorRepository) CreateEntry(ctx context.Context, actor string, in store.EntryInput, key string) (store.Entry, error) {
	r.attempts = append(r.attempts, in.Slug)
	r.refs = slices.Clone(in.MediaIDs)
	if len(r.attempts) == 1 {
		return store.Entry{}, store.ErrConflict
	}
	return r.Repository.CreateEntry(ctx, actor, in, key)
}

func operatorStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestOperatorExternalSlugAndBlobs(t *testing.T) {
	ctx := t.Context()
	cfg := config.Defaults()
	cfg.MediaDir = t.TempDir()
	db := &operatorRepository{Repository: operatorStore(t)}
	blobs := media.LocalDir(t.TempDir())
	a, b := store.ID(), store.ID()
	for _, id := range []string{a, b} {
		data := []byte(id)
		m := store.Media{ID: id, Name: id, MIME: "image/png", StorageKey: id, Size: int64(len(data)), Checksum: fmt.Sprintf("%x", sha256.Sum256(data))}
		if err := db.AddMedia(ctx, "operator", m); err != nil {
			t.Fatal(err)
		}
		if err := blobs.Put(ctx, id, data); err != nil {
			t.Fatal(err)
		}
	}
	op := EntryOperation{Mode: "upsert", Publish: true, Actor: " editor ", Input: store.EntryInput{
		Title: "Test", Body: "/media/" + a + "/a",
		Translations: []store.EntryTranslation{{Lang: "en", Title: "English", Body: "/media/" + a + "/a /media/" + b + "/b"}},
	}}
	result, err := RunEntry(ctx, cfg, db, blobs, op)
	if err != nil {
		t.Fatal(err)
	}
	e := result.(store.Entry)
	if e.Status != "published" || e.AuthorID != "editor" || e.AuthorName != "operator" || !slices.Equal(db.attempts, []string{"1", "2"}) || !slices.Equal(db.refs, []string{a, b}) {
		t.Fatalf("entry %+v attempts %v refs %v", e, db.attempts, db.refs)
	}
	op.ID = e.ID
	op.Input.Title = "Changed"
	op.Publish = false
	result, err = RunEntry(ctx, cfg, db, blobs, op)
	if err != nil || result.(store.Entry).Slug != "2" {
		t.Fatalf("slug lost: %v %v", result, err)
	}
	op.ID = "missing"
	if _, err = RunEntry(ctx, cfg, db, blobs, op); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing ID: %v", err)
	}
}

func TestOperatorManagedPage(t *testing.T) {
	ctx := t.Context()
	db := operatorStore(t)
	run := func(op EntryOperation) (any, error) { return RunEntry(ctx, config.Defaults(), db, nil, op) }
	op := EntryOperation{Mode: "upsert", Publish: true, Input: store.EntryInput{Kind: "page", Slug: "section", Title: "Section", PageTemplate: "builtin-section"}}
	if _, err := run(op); !errors.Is(err, store.ErrInvalid) || !strings.Contains(err.Error(), "revision 1") {
		t.Fatalf("publish: %v", err)
	}
	result, err := run(EntryOperation{Mode: "get", Input: store.EntryInput{Slug: "section"}})
	if err != nil {
		t.Fatal(err)
	}
	e := result.(store.Entry)
	if e.Status != "draft" || e.Kind != "page" {
		t.Fatalf("page: %+v", e)
	}
	if _, err = run(EntryOperation{Mode: "publish", ID: e.ID}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("standalone publish: %v", err)
	}
	op.Input.Taxonomies = []store.Taxonomy{{Kind: "category", Slug: "one"}, {Kind: "category", Slug: "two"}}
	if _, err = run(op); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("invalid save: %v", err)
	}
	op.Input.Taxonomies = op.Input.Taxonomies[:1]
	result, err = run(op)
	if err != nil {
		t.Fatal(err)
	}
	got := result.(store.Entry)
	if got.ID != e.ID || got.Revision != 3 || got.Status != "published" {
		t.Fatalf("published: %+v", got)
	}
	op.ID = e.ID
	op.Input.Slug = "renamed"
	if _, err = run(op); err != nil {
		t.Fatal(err)
	}
	if _, err = run(EntryOperation{Mode: "trash", Input: store.EntryInput{Slug: "section"}}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old alias selected current page: %v", err)
	}
}

func TestOperatorTaxonomies(t *testing.T) {
	ctx := t.Context()
	db := operatorStore(t)
	if _, err := db.DB().Exec("INSERT INTO taxonomies VALUES('c','category','FAQ','faq','parent'),('t','tag','Help','faq','')"); err != nil {
		t.Fatal(err)
	}
	terms := []store.Taxonomy{
		{ID: " c "}, {Kind: " category ", Slug: " faq ", Name: " FAQ "}, {ID: "c", Slug: "faq", ParentID: " parent "},
		{Slug: " faq "}, {ID: "t"}, {Slug: " new "}, {Kind: "tag", Slug: "new"},
	}
	original := slices.Clone(terms)
	got, err := resolveTaxonomies(ctx, db, terms)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != (store.Taxonomy{ID: "c", Kind: "category", Slug: "faq", Name: "FAQ", ParentID: "parent"}) || got[1].ID != "t" || got[1].Name != "Help" || got[2].Name != "new" {
		t.Fatalf("normalized: %+v", got)
	}
	got[0].Name = "mutated"
	if !slices.Equal(original, terms) {
		t.Fatalf("modified caller input: %+v", terms)
	}
	got, err = resolveTaxonomies(ctx, db, terms[1:2])
	if err != nil || len(got) != 1 || got[0].ID != "c" || got[0].ParentID != "parent" {
		t.Fatalf("name/slug resolution: %+v %v", got, err)
	}
	for _, bad := range []store.Taxonomy{
		{ID: "missing"}, {ID: "c", Kind: "tag"}, {ID: "c", Slug: "other"}, {ID: "unknown", Kind: "category", Slug: "faq"},
		{Kind: "category", Slug: "faq", Name: "Renamed"}, {ID: "c", ParentID: "wrong"},
		{Slug: "faq", ParentID: "new-parent"}, {Name: "  ", Slug: "faq"}, {Name: "Name", Slug: "  "},
	} {
		if _, err := resolveTaxonomies(ctx, db, []store.Taxonomy{bad}); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("accepted %+v: %v", bad, err)
		}
	}
	result, err := RunEntry(ctx, config.Defaults(), db, nil, EntryOperation{Mode: "upsert", Publish: true, Input: store.EntryInput{
		Kind: "page", Slug: "faq-page", PageTemplate: "builtin-section", Title: "FAQ", Taxonomies: terms,
	}})
	if err != nil || len(result.(store.Entry).Taxonomies) != 3 {
		t.Fatalf("duplicate category: %+v %v", result, err)
	}
}

type entryLookupRepository struct {
	store.Repository
	t      *testing.T
	posts  []store.Entry
	pages  []store.Entry
	routes map[string]store.Entry
	calls  []string
}

func (r *entryLookupRepository) FindEntry(_ context.Context, path string, public bool) (store.Entry, error) {
	if public {
		r.t.Fatal("public route lookup")
	}
	r.calls = append(r.calls, path)
	if e, ok := r.routes[path]; ok {
		return e, nil
	}
	return store.Entry{}, store.ErrNotFound
}

func (r *entryLookupRepository) ListEntries(_ context.Context, o store.ListOptions) ([]store.Entry, int, error) {
	if o.Public || o.Status != "" || o.Limit != 25 {
		r.t.Fatalf("unexpected filters: %+v", o)
	}
	r.calls = append(r.calls, fmt.Sprintf("%s:%d", o.Kind, o.Page))
	entries := r.posts
	if o.Kind == "page" {
		entries = r.pages
	}
	// Simulate a provider that caps each page below the requested size.
	const capRows = 10
	start := min(len(entries), (o.Page-1)*capRows)
	end := min(len(entries), start+capRows)
	var summaries []store.Entry
	for _, e := range entries[start:end] {
		summaries = append(summaries, store.Entry{ID: e.ID, Kind: e.Kind, Slug: e.Slug})
	}
	return summaries, len(entries), nil
}

func (r *entryLookupRepository) Entry(_ context.Context, id string, public bool) (store.Entry, error) {
	if public {
		r.t.Fatal("public entry lookup")
	}
	r.calls = append(r.calls, "read:"+id)
	for _, entries := range [][]store.Entry{r.posts, r.pages} {
		for _, e := range entries {
			if e.ID == id {
				return e, nil
			}
		}
	}
	return store.Entry{}, store.ErrNotFound
}

func TestOperatorLookupPagesAndAmbiguity(t *testing.T) {
	ctx := t.Context()
	r := &entryLookupRepository{t: t, routes: map[string]store.Entry{}}
	for n := 1; n <= 205; n++ {
		id := fmt.Sprint(n)
		r.posts = append(r.posts, store.Entry{ID: id, Slug: "item-" + id, Kind: "post", Body: "full", Status: "draft"})
	}
	r.posts[204].Status = "trash"
	for _, n := range []int{101, 205} {
		want := r.posts[n-1]
		r.calls = nil
		got, err := lookupEntry(ctx, r, "", "", want.Slug)
		if err != nil || got.ID != want.ID || got.Body != "full" || got.Status != want.Status {
			t.Fatalf("item %d: %+v %v", n, got, err)
		}
		if !slices.Equal(r.calls[:3], []string{"/posts/" + want.Slug, "/" + want.Slug, "post:1"}) || !slices.Contains(r.calls, "read:"+want.ID) {
			t.Fatalf("lookup order: %v", r.calls)
		}
	}
	post := r.posts[100]
	page := store.Entry{Kind: "page", ID: "other", Slug: post.Slug, Status: "trash"}
	r.pages = []store.Entry{page}
	for _, route := range []store.Entry{{}, post, page} {
		if route.ID != "" {
			r.routes[store.Path(route)] = route
		}
		_, err := lookupEntry(ctx, r, "", "", post.Slug)
		if err == nil || !strings.Contains(err.Error(), "--kind") || !strings.Contains(err.Error(), "--id") {
			t.Fatalf("ambiguous lookup: %v", err)
		}
	}
	got, err := lookupEntry(ctx, r, "", "page", page.Slug)
	if err != nil || got.ID != page.ID {
		t.Fatalf("explicit kind: %+v %v", got, err)
	}
}

func TestOperatorListBoundsAndExternalRetry(t *testing.T) {
	ctx := t.Context()
	db := &operatorRepository{Repository: operatorStore(t)}
	for _, tc := range []struct{ page, limit, wantPage, wantLimit int }{{0, 0, 1, 20}, {-1, -1, 1, 20}, {3, 101, 3, 100}, {2, 30, 2, 30}} {
		result, err := RunEntry(ctx, config.Defaults(), db, nil, EntryOperation{Mode: "list", List: store.ListOptions{Page: tc.page, Limit: tc.limit}})
		if err != nil {
			t.Fatal(err)
		}
		list := result.(map[string]any)
		if list["page"] != tc.wantPage || list["limit"] != tc.wantLimit {
			t.Fatalf("bounds %+v: %+v", tc, list)
		}
	}
	op := EntryOperation{Mode: "upsert", Key: "external-key", ExplicitKey: true, Input: store.EntryInput{Title: "Missing slug"}}
	if _, err := RunEntry(ctx, config.Defaults(), db, nil, op); err == nil || !strings.Contains(err.Error(), "--slug") || len(db.attempts) != 0 {
		t.Fatalf("external auto slug: %v %v", err, db.attempts)
	}
}
