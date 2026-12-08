package web

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

type searchProbe struct {
	*store.Store
	builds  atomic.Int32
	queries atomic.Int32
	fail    atomic.Bool
	block   <-chan struct{}
	entered chan<- struct{}
}

func (p *searchProbe) PublicSearchEntries(ctx context.Context) ([]store.PublicSearchEntry, error) {
	p.builds.Add(1)
	if p.fail.Load() {
		return nil, errors.New("provider-private-detail")
	}
	if p.entered != nil {
		p.entered <- struct{}{}
	}
	if p.block != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.block:
		}
	}
	return p.Store.PublicSearchEntries(ctx)
}

func (p *searchProbe) ListEntries(ctx context.Context, options store.ListOptions) ([]store.Entry, int, error) {
	if options.Query != "" {
		p.queries.Add(1)
	}
	return p.Store.ListEntries(ctx, options)
}

func (p *searchProbe) PublicArchive(ctx context.Context, options store.ListOptions, sort, direction string) ([]store.Entry, error) {
	if options.Query != "" {
		p.queries.Add(1)
	}
	return p.Store.PublicArchive(ctx, options, sort, direction)
}

func searchPayload(t *testing.T, s *Server) publicSearchPayload {
	t.Helper()
	response := request(s, "GET", "/search/index.json", "")
	if response.Code != http.StatusOK {
		t.Fatalf("index status %d: %s", response.Code, response.Body.String())
	}
	var payload publicSearchPayload
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestClientSearchRedirectsAllLegacyScopesWithoutQuerySQL(t *testing.T) {
	s, db, _ := fixture(t)
	category := store.Taxonomy{Kind: "category", Name: "Development", Slug: "development"}
	for _, kind := range []string{"home", "section", "archive"} {
		e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "page", Slug: "managed-" + kind, Title: kind, PageTemplate: "builtin-" + kind, Taxonomies: []store.Taxonomy{category}}, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID()); err != nil {
			t.Fatal(err)
		}
	}
	post, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "post", Slug: "scope-post", Title: "Scope", Body: "body", Visibility: "public", Taxonomies: []store.Taxonomy{category}}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "owner", post.ID, post.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	probe := &searchProbe{Store: db}
	s.db = probe
	for _, test := range []struct {
		path, key, value string
	}{
		{"/?q=needle", "", ""},
		{"/category/development?q=needle", "category", "development"},
		{"/tag/example?q=needle", "tag", "example"},
		{"/date/2026/11?q=needle", "month", "11"},
		{"/archives?q=needle", "", ""},
		{"/archives/?q=needle", "", ""},
		{"/managed-home?q=needle", "category", store.LegacyID("taxonomy", "category", "development")},
		{"/managed-section?q=needle", "category", store.LegacyID("taxonomy", "category", "development")},
		{"/managed-archive?q=needle", "category", store.LegacyID("taxonomy", "category", "development")},
	} {
		response := request(s, "GET", test.path, "")
		location, err := url.Parse(response.Header().Get("Location"))
		if err != nil || response.Code != http.StatusSeeOther || location.Path != "/search" || location.Query().Get("q") != "needle" {
			t.Fatalf("%s: status=%d location=%s err=%v", test.path, response.Code, response.Header().Get("Location"), err)
		}
		if test.key != "" && location.Query().Get(test.key) != test.value {
			t.Fatalf("%s lost scope %s=%s", test.path, test.key, test.value)
		}
	}
	response := request(s, "GET", "/search?q=needle&category=development&year=2026&month=11", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `data-public-search`) || !strings.Contains(response.Body.String(), `name="category" value="development"`) || !strings.Contains(response.Body.String(), `搜尋範圍：分類：Development · 日期：2026 年 11 月。`) {
		t.Fatal("search shell or scope unavailable", response.Code)
	}
	if probe.queries.Load() != 0 || probe.builds.Load() != 0 {
		t.Fatalf("public query did database search/index work: queries=%d builds=%d", probe.queries.Load(), probe.builds.Load())
	}
	for _, path := range []string{"/search?q=" + strings.Repeat("x", 501), "/search?q=x&month=11", "/search?q=x&category=c&tag=t"} {
		if response := request(s, "GET", path, ""); response.Code != http.StatusUnprocessableEntity {
			t.Fatal("invalid search accepted", path, response.Code)
		}
	}
}

func TestPublicSearchIndexIsPrebuiltPlainTextAndCacheValidated(t *testing.T) {
	s, db, cfg := fixture(t)
	in := store.EntryInput{Slug: "searchable", Title: "Published", Format: "html", Visibility: "public", Body: `<p>Ho<em>shi</em>ki &amp; stars</p><script>script-private-marker</script><style>style-private-marker</style><pre><code>fmt.Println(1)</code></pre>`, LegacyMetadata: json.RawMessage(`{"secret":"legacy-private-marker"}`)}
	e, err := db.CreateEntry(t.Context(), "author-private-marker", in, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "author-private-marker", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	in.Title, in.Body = "draft-private-marker", "draft-body-private-marker"
	if _, err = db.SaveEntry(t.Context(), "author-private-marker", e.ID, e.Revision, in, store.ID()); err != nil {
		t.Fatal(err)
	}
	probe := &searchProbe{Store: db}
	s, err = NewContext(t.Context(), cfg, probe, s.auth)
	if err != nil {
		t.Fatal(err)
	}
	payload := searchPayload(t, s)
	if len(payload.Items) != 1 || payload.Items[0].Kind != "post" || payload.Items[0].Title != "Published" || payload.Items[0].Text != "Hoshiki & stars fmt.Println(1)" || len(payload.Items[0].Date) != 10 {
		t.Fatalf("plain text projection: %#v", payload)
	}
	plain := request(s, "GET", "/search/index.json?q=ignored", "")
	for _, marker := range []string{"script-private-marker", "style-private-marker", "legacy-private-marker", "author-private-marker", "draft-private-marker", "draft-body-private-marker", `"body"`, `"input"`, `"author_id"`} {
		if strings.Contains(plain.Body.String(), marker) {
			t.Fatalf("index leaked %q", marker)
		}
	}
	if plain.Header().Get("ETag") == "" || plain.Header().Get("Cache-Control") != "public, no-cache, max-age=0, must-revalidate" || plain.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatal("index cache policy", plain.Header())
	}
	r := httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/search/index.json", nil)
	r.Header.Set("If-None-Match", `"other", W/`+plain.Header().Get("ETag"))
	conditional := httptest.NewRecorder()
	s.ServeHTTP(conditional, r)
	if conditional.Code != http.StatusNotModified || conditional.Body.Len() != 0 {
		t.Fatal("index conditional response", conditional.Code, conditional.Body.String())
	}
	r = httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/search/index.json", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	compressed := httptest.NewRecorder()
	s.ServeHTTP(compressed, r)
	gzipBytes := compressed.Body.Len()
	reader, err := gzip.NewReader(compressed.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(decoded) != plain.Body.String() || compressed.Header().Get("Content-Encoding") != "gzip" || compressed.Header().Get("ETag") == plain.Header().Get("ETag") {
		t.Fatal("gzip representation mismatch", compressed.Header(), err)
	}
	for _, header := range []string{"gzip;q=0", "gzip;q=0, *;q=1", "gzip;q=invalid"} {
		if searchAcceptsGzip(header) {
			t.Fatal("gzip refusal ignored", header)
		}
	}
	if probe.builds.Load() != 1 || probe.queries.Load() != 0 {
		t.Fatal("index GET rebuilt or searched the database", probe.builds.Load(), probe.queries.Load())
	}
	t.Logf("one-post index: json=%d gzip=%d bytes", plain.Body.Len(), gzipBytes)
}

func TestPublicSearchPublicationAndFailureInvalidation(t *testing.T) {
	s, db := adminUploadFixture(t)
	probe := &searchProbe{Store: db}
	s.db = probe
	e, err := db.CreateEntry(t.Context(), "author", store.EntryInput{Slug: "publication", Title: "Visible"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/admin/entries/" + e.ID
	mutate := func(action string) {
		t.Helper()
		response := adminJSONRequest(t, s, http.MethodPost, base+"/"+action, map[string]any{"revision": e.Revision})
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
	}
	mutate("publish")
	if payload := searchPayload(t, s); len(payload.Items) != 1 {
		t.Fatal("publication not indexed", payload)
	}
	// A private working draft does not revoke its still-public revision until
	// publication; publishing the private revision must remove it from search.
	e, err = db.SaveEntry(t.Context(), "author", e.ID, e.Revision, store.EntryInput{Slug: "publication", Title: "Private", Visibility: "private"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if payload := searchPayload(t, s); len(payload.Items) != 1 || payload.Items[0].Title != "Visible" {
		t.Fatal("working draft replaced indexed public revision", payload)
	}
	mutate("publish")
	if payload := searchPayload(t, s); len(payload.Items) != 0 {
		t.Fatal("private published revision remained indexed", payload)
	}
	e, err = db.SaveEntry(t.Context(), "author", e.ID, e.Revision, store.EntryInput{Slug: "publication", Title: "Visible", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	mutate("publish")
	mutate("trash")
	if payload := searchPayload(t, s); len(payload.Items) != 0 {
		t.Fatal("trashed entry remained indexed", payload)
	}
	mutate("restore")
	if payload := searchPayload(t, s); len(payload.Items) != 1 {
		t.Fatal("restored publication not indexed", payload)
	}
	probe.fail.Store(true)
	mutate("withdraw") // The successful mutation remains a success on build failure.
	response := request(s, "GET", "/search/index.json", "")
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "Visible") || strings.Contains(response.Body.String(), "provider-private-detail") || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("failed rebuild continued serving revoked content", response.Code, response.Body.String())
	}
	probe.fail.Store(false)
	if err := s.RebuildPublicSearch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if payload := searchPayload(t, s); len(payload.Items) != 0 {
		t.Fatal("manual recovery indexed a withdrawn entry", payload)
	}
	probe.fail.Store(true)
	if _, err := NewContext(t.Context(), s.cfg, probe, s.auth); err == nil {
		t.Fatal("startup accepted an unavailable public index")
	}
}

type legacySearchProbe struct {
	store.Repository
	archives atomic.Int32
	reads    atomic.Int32
}

func (p *legacySearchProbe) PublicArchive(ctx context.Context, options store.ListOptions, sort, direction string) ([]store.Entry, error) {
	p.archives.Add(1)
	return p.Repository.PublicArchive(ctx, options, sort, direction)
}
func (p *legacySearchProbe) Entry(ctx context.Context, id string, public bool) (store.Entry, error) {
	p.reads.Add(1)
	return p.Repository.Entry(ctx, id, public)
}

func TestPublicSearchLegacyProviderBuildsOnlyOnRefresh(t *testing.T) {
	s, db, cfg := fixture(t)
	e, err := db.CreateEntry(t.Context(), "author", store.EntryInput{Slug: "legacy-search", Title: "Legacy"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "author", e.ID, e.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	pageEntry, err := db.CreateEntry(t.Context(), "author", store.EntryInput{Kind: "page", Slug: "legacy-faq", Title: "Legacy FAQ", Body: "Legacy FAQ steps"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "author", pageEntry.ID, pageEntry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	provider := &legacySearchProbe{Repository: db}
	s, err = NewContext(t.Context(), cfg, provider, s.auth)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		payload := searchPayload(t, s)
		if len(payload.Items) != 2 {
			t.Fatal("legacy projection missing", payload)
		}
	}
	if provider.archives.Load() != 1 || provider.reads.Load() != 1 {
		t.Fatal("legacy index requests did database work", provider.archives.Load(), provider.reads.Load())
	}
}

func TestPublicSearchIndexesStandalonePagesAndExcludesCollectionShellsAndPrivatePages(t *testing.T) {
	s, db := adminUploadFixture(t)
	category := store.Taxonomy{Kind: "category", Name: "Support", Slug: "support"}
	create := func(in store.EntryInput, publish bool) store.Entry {
		t.Helper()
		entry, err := db.CreateEntry(t.Context(), "author", in, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if publish {
			entry, err = db.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, store.ID())
			if err != nil {
				t.Fatal(err)
			}
		}
		return entry
	}
	faq := create(store.EntryInput{Kind: "page", Slug: "faq", Title: "常見問題", Body: "帳號與登入設定", Visibility: "public"}, true)
	create(store.EntryInput{Kind: "page", Slug: "guide", Title: "快速入門", PageTemplate: "wide", Body: "安裝與啟用步驟", Visibility: "public"}, true)
	create(store.EntryInput{Kind: "page", Slug: "about", Title: "關於客服", PageTemplate: "builtin-about", Body: "服務時間", Visibility: "public"}, true)
	// Collection shell pages and non-public pages must stay out of /search/index.json.
	create(store.EntryInput{Kind: "page", Slug: "home-shell", Title: "首頁殼層", PageTemplate: "builtin-home", Visibility: "public", Taxonomies: []store.Taxonomy{category}}, true)
	create(store.EntryInput{Kind: "page", Slug: "archive-shell", Title: "歸檔殼層", PageTemplate: "builtin-archive", Visibility: "public", Taxonomies: []store.Taxonomy{category}}, true)
	create(store.EntryInput{Kind: "page", Slug: "section-shell", Title: "板塊殼層", PageTemplate: "builtin-section", Visibility: "public", Taxonomies: []store.Taxonomy{category}}, true)
	create(store.EntryInput{Kind: "page", Slug: "draft-page", Title: "未發佈頁面", Visibility: "public"}, false)
	create(store.EntryInput{Kind: "page", Slug: "private-page", Title: "私人頁面", Visibility: "private"}, true)
	trashed := create(store.EntryInput{Kind: "page", Slug: "trashed-page", Title: "垃圾桶頁面", Visibility: "public"}, true)
	if _, err := db.SetEntryState(t.Context(), "author", trashed.ID, trashed.Revision, "trash", store.ID()); err != nil {
		t.Fatal(err)
	}
	// Working draft edits to a published page must not leak into the index.
	faq, err := db.SaveEntry(t.Context(), "author", faq.ID, faq.Revision, store.EntryInput{Kind: "page", Slug: "faq", Title: "工作草稿未公開標題", Body: "draft-only-marker", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildPublicSearch(t.Context()); err != nil {
		t.Fatal(err)
	}
	payload := searchPayload(t, s)
	if len(payload.Items) != 3 {
		t.Fatalf("expected 3 standalone public pages, got %#v", payload.Items)
	}
	urls := map[string]publicSearchItem{}
	for _, item := range payload.Items {
		if item.Kind != "page" {
			t.Fatalf("expected page kind, got %#v", item)
		}
		urls[item.URL] = item
	}
	for _, expectedURL := range []string{"/faq", "/guide", "/about"} {
		if _, ok := urls[expectedURL]; !ok {
			t.Fatalf("missing standalone page %s in %#v", expectedURL, urls)
		}
	}
	if urls["/faq"].Title != "常見問題" {
		t.Fatalf("working draft leaked into /faq index item: %#v", urls["/faq"])
	}

	// Verify live admin API mutations for kind=page keep /search/index.json consistent.
	live := create(store.EntryInput{Kind: "page", Slug: "billing-policy", Title: "方案與退款", Body: "退款規則", Visibility: "public"}, false)
	mutate := func(action string) {
		t.Helper()
		response := adminJSONRequest(t, s, http.MethodPost, "/api/v1/admin/entries/"+live.ID+"/"+action, map[string]any{"revision": live.Revision})
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), &live); err != nil {
			t.Fatal(err)
		}
	}
	mutate("publish")
	if got := searchPayload(t, s); len(got.Items) != 4 {
		t.Fatalf("live publish did not index page: %#v", got.Items)
	}
	live, err = db.SaveEntry(t.Context(), "author", live.ID, live.Revision, store.EntryInput{Kind: "page", Slug: "billing-policy", Title: "Private Policy", Visibility: "private"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := searchPayload(t, s); len(got.Items) != 4 {
		t.Fatalf("saving private working draft should keep published page indexed: %#v", got.Items)
	}
	mutate("publish")
	if got := searchPayload(t, s); len(got.Items) != 3 {
		t.Fatalf("publishing private page revision should remove it from index: %#v", got.Items)
	}
	live, err = db.SaveEntry(t.Context(), "author", live.ID, live.Revision, store.EntryInput{Kind: "page", Slug: "billing-policy", Title: "方案與退款", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	mutate("publish")
	mutate("trash")
	if got := searchPayload(t, s); len(got.Items) != 3 {
		t.Fatalf("trashing page should remove it from index: %#v", got.Items)
	}
	mutate("restore")
	if got := searchPayload(t, s); len(got.Items) != 4 {
		t.Fatalf("restoring published page should re-index it: %#v", got.Items)
	}
	mutate("withdraw")
	if got := searchPayload(t, s); len(got.Items) != 3 {
		t.Fatalf("withdrawing page should remove it from index: %#v", got.Items)
	}
}

func TestPublicSearchBuildSerializesWithWithdrawal(t *testing.T) {
	s, db, _ := fixture(t)
	e, err := db.CreateEntry(t.Context(), "author", store.EntryInput{Slug: "concurrent-search", Title: "Visible"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "author", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	probe := &searchProbe{Store: db, block: release, entered: entered}
	s.db = probe
	done := make(chan error, 2)
	var unblocked sync.Once
	unblock := func() { unblocked.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	go func() { done <- s.RebuildPublicSearch(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("rebuild did not start")
	}
	go func() {
		_, err := s.mutatePublicSearch(t.Context(), func() (store.Entry, error) {
			return db.SetEntryState(t.Context(), "author", e.ID, e.Revision, "draft", store.ID())
		})
		done <- err
	}()
	if response := request(s, "GET", "/search/index.json", ""); response.Code != http.StatusServiceUnavailable {
		t.Fatal("in-progress rebuild served stale content", response.Code)
	}
	unblock()
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("serialized rebuild did not finish")
		}
	}
	if payload := searchPayload(t, s); len(payload.Items) != 0 {
		t.Fatal("older rebuild overwrote withdrawal", payload)
	}
}

func TestPublicSearchShellWorksWithOlderExternalThemes(t *testing.T) {
	s, db, cfg := fixture(t)
	cfg.ThemesDir = t.TempDir()
	dir := filepath.Join(cfg.ThemesDir, "old-theme")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, "theme.json", `{"id":"old-theme","name":"Old theme","version":"1"}`)
	writeFixture(t, dir, "page.gohtml", `<!doctype html><main>{{with .Entry}}{{.Title}}{{end}}</main>`)
	cfg.Theme = "old-theme"
	s, err := NewContext(t.Context(), cfg, db, s.auth)
	if err != nil {
		t.Fatal(err)
	}
	response := request(s, "GET", "/search?q=needle", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "data-public-search") || !strings.Contains(response.Body.String(), `data-theme="celestia"`) {
		t.Fatal("old theme prevented core search rendering", response.Code)
	}
}

func TestServerSearchModeRetainsDatabaseSearch(t *testing.T) {
	s, db, cfg := fixture(t)
	cfg.SearchMode = "server"
	probe := &searchProbe{Store: db}
	probe.fail.Store(true)
	s, err := NewContext(t.Context(), cfg, probe, s.auth)
	if err != nil {
		t.Fatal("server mode attempted to build the browser index", err)
	}
	response := request(s, "GET", "/?q=server-query", "")
	if response.Code != http.StatusOK || probe.queries.Load() != 1 || probe.builds.Load() != 0 {
		t.Fatal("explicit server search did not retain its database path", response.Code, probe.queries.Load(), probe.builds.Load())
	}
	if response := request(s, "GET", "/search?q=needle&tag=go", ""); response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/tag/go?q=needle" {
		t.Fatal("search route did not retain server scope", response.Code, response.Header().Get("Location"))
	}
}
