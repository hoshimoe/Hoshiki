package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestPageTemplatesAPIMetadata(t *testing.T) {
	s, _ := adminUploadFixture(t)
	if w := request(s, "GET", "/api/v1/admin/page-templates", ""); w.Code != 401 {
		t.Fatalf("anonymous page-templates status=%d", w.Code)
	}
	w := adminJSONRequest(t, s, "GET", "/api/v1/admin/page-templates", nil)
	if w.Code != 200 {
		t.Fatalf("GET /api/v1/admin/page-templates status=%d body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Items []pageTemplateOption `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	got := map[string]pageTemplateOption{}
	for _, item := range payload.Items {
		got[item.ID] = item
	}
	for _, id := range []string{"builtin-home", "builtin-archive", "builtin-friends", "builtin-about", "builtin-section", "wide", "landing"} {
		opt, ok := got[id]
		if !ok || opt.Name == "" || !opt.BuiltIn {
			t.Fatalf("missing or invalid built-in option %s: %+v", id, opt)
		}
	}
	if got["builtin-section"].CategoryMode != "required" {
		t.Fatalf("builtin-section category_mode=%q", got["builtin-section"].CategoryMode)
	}
	if got["builtin-home"].CategoryMode != "optional" || got["builtin-archive"].CategoryMode != "optional" {
		t.Fatalf("optional category_mode mismatch: home=%+v archive=%+v", got["builtin-home"], got["builtin-archive"])
	}
}

func TestManagedPagesRenderDynamicContentAndPaths(t *testing.T) {
	s, db := adminUploadFixture(t)
	ctx := t.Context()
	one := 1
	if _, err := db.SetReadingPolicy(ctx, "owner", store.ReadingPolicyPatch{HomePageSize: &one, CommentPageSize: &one, LinksPageSize: &one}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	notesRes := adminJSONRequest(t, s, "POST", "/api/v1/admin/categories", map[string]string{"name": "Notes", "slug": "notes"})
	if notesRes.Code != 201 {
		t.Fatal(notesRes.Code, notesRes.Body.String())
	}
	var notesCat store.Taxonomy
	if err := json.Unmarshal(notesRes.Body.Bytes(), &notesCat); err != nil {
		t.Fatal(err)
	}
	otherRes := adminJSONRequest(t, s, "POST", "/api/v1/admin/categories", map[string]string{"name": "Other", "slug": "other"})
	if otherRes.Code != 201 {
		t.Fatal(otherRes.Code, otherRes.Body.String())
	}
	var otherCat store.Taxonomy
	if err := json.Unmarshal(otherRes.Body.Bytes(), &otherCat); err != nil {
		t.Fatal(err)
	}

	createPublished := func(in store.EntryInput) store.Entry {
		e, err := db.CreateEntry(ctx, "owner", in, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		e, err = db.PublishEntry(ctx, "owner", e.ID, e.Revision, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	createPublished(store.EntryInput{Kind: "post", Slug: "note-1", Title: "Note One", Body: "First note", Visibility: "public", Taxonomies: []store.Taxonomy{notesCat}})
	createPublished(store.EntryInput{Kind: "post", Slug: "note-2", Title: "Note Two", Body: "Second note", Visibility: "public", Taxonomies: []store.Taxonomy{notesCat}})
	createPublished(store.EntryInput{Kind: "post", Slug: "other-1", Title: "Other Entry", Body: "Other body", Visibility: "public", Taxonomies: []store.Taxonomy{otherCat}})
	if _, err := db.CreateEntry(ctx, "owner", store.EntryInput{Kind: "post", Slug: "draft-note", Title: "Draft Secret Note", Body: "Hidden", Visibility: "public", Taxonomies: []store.Taxonomy{notesCat}}, store.ID()); err != nil {
		t.Fatal(err)
	}

	if _, err := db.CreateFriend(ctx, "owner", store.FriendInput{Name: "Visible Alpha", URL: "https://alpha.example/", Category: "Dev", Visible: true}, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateFriend(ctx, "owner", store.FriendInput{Name: "Visible Beta", URL: "https://beta.example/", Category: "Art", Visible: true}, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateFriend(ctx, "owner", store.FriendInput{Name: "Hidden Friend", URL: "https://hidden.example/", Visible: false}, store.ID()); err != nil {
		t.Fatal(err)
	}

	createPublished(store.EntryInput{Kind: "page", Slug: "custom-home", Title: "My Home", PageTemplate: "builtin-home", Body: "Welcome home", Visibility: "public", AllowComments: true, Taxonomies: []store.Taxonomy{notesCat}})
	createPublished(store.EntryInput{Kind: "page", Slug: "custom-archive", Title: "Notes Archive", PageTemplate: "builtin-archive", Body: "Archive intro", Visibility: "public", AllowComments: true, Taxonomies: []store.Taxonomy{notesCat}})
	createPublished(store.EntryInput{Kind: "page", Slug: "custom-friends", Title: "My Friends", PageTemplate: "builtin-friends", Body: "Exchange links here", Visibility: "public", AllowComments: true})
	createPublished(store.EntryInput{Kind: "page", Slug: "about-me", Title: "About Me", PageTemplate: "builtin-about", Excerpt: "Short bio", Body: "About prose", Visibility: "public"})
	createPublished(store.EntryInput{Kind: "page", Slug: "tech-section", Title: "Notes Section", PageTemplate: "builtin-section", Body: "Section intro", Visibility: "public", AllowComments: true, Taxonomies: []store.Taxonomy{notesCat}})
	createPublished(store.EntryInput{Kind: "page", Slug: "links", Title: "Legacy Links", Body: "Legacy friends", Visibility: "public", AllowComments: true})

	homeHTML := request(s, "GET", "/custom-home?page=2", "").Body.String()
	for _, want := range []string{
		`data-page-template="builtin-home"`,
		`action="/search"`,
		`name="category"`,
		`/custom-home?page=1`,
		`data-comment-independent-page="true"`,
		`href="/login?return=%2fcustom-home%23comments"`,
	} {
		if !strings.Contains(homeHTML, want) {
			t.Fatalf("custom-home missing %q\n%s", want, homeHTML)
		}
	}
	if strings.Contains(homeHTML, "Other Entry") || strings.Contains(homeHTML, "Draft Secret Note") {
		t.Fatal("custom-home leaked unfiltered or draft posts")
	}
	if strings.Count(homeHTML, `class="pagination"`) != 1 {
		t.Fatalf("expected exactly one pagination block on custom-home, got %d", strings.Count(homeHTML, `class="pagination"`))
	}

	archiveHTML := request(s, "GET", "/custom-archive", "").Body.String()
	for _, want := range []string{
		`data-page-template="builtin-archive"`,
		`/assets/collections.js`,
		`data-archive-sort`,
		`Note One`,
		`Note Two`,
		`共 2 篇`,
	} {
		if !strings.Contains(archiveHTML, want) {
			t.Fatalf("custom-archive missing %q", want)
		}
	}
	if strings.Contains(archiveHTML, "Other Entry") || strings.Contains(archiveHTML, "Draft Secret Note") {
		t.Fatal("custom-archive leaked unfiltered or draft posts")
	}

	friendsHTML := request(s, "GET", "/custom-friends", "").Body.String()
	for _, want := range []string{
		`data-page-template="builtin-friends"`,
		`action="/custom-friends#friends"`,
		`/assets/collections.js`,
		`Visible Alpha`,
		`data-comment-independent-page="true"`,
	} {
		if !strings.Contains(friendsHTML, want) {
			t.Fatalf("custom-friends missing %q", want)
		}
	}
	if strings.Contains(friendsHTML, "Hidden Friend") || strings.Contains(friendsHTML, `action="/links#friends"`) {
		t.Fatal("custom-friends leaked hidden friend or bound form action to /links")
	}
	if strings.Count(friendsHTML, `id="friends"`) != 1 {
		t.Fatalf("expected exactly one friends section, got %d", strings.Count(friendsHTML, `id="friends"`))
	}

	aboutHTML := request(s, "GET", "/about-me", "").Body.String()
	for _, want := range []string{`data-page-template="builtin-about"`, `About prose`, `Short bio`} {
		if !strings.Contains(aboutHTML, want) {
			t.Fatalf("about-me missing %q", want)
		}
	}

	sectionHTML := request(s, "GET", "/tech-section", "").Body.String()
	for _, want := range []string{
		`data-page-template="builtin-section"`,
		`action="/search"`,
		`name="category"`,
		`/tech-section?page=2`,
		`data-comment-independent-page="true"`,
	} {
		if !strings.Contains(sectionHTML, want) {
			t.Fatalf("tech-section missing %q", want)
		}
	}
	if strings.Contains(sectionHTML, "Other Entry") || strings.Contains(sectionHTML, "Draft Secret Note") {
		t.Fatal("tech-section leaked other or draft posts")
	}

	legacyLinksHTML := request(s, "GET", "/links", "").Body.String()
	if !strings.Contains(legacyLinksHTML, `action="/links#friends"`) || !strings.Contains(legacyLinksHTML, `data-comment-independent-page="true"`) {
		t.Fatal("legacy /links regression")
	}
}

func TestManagedPagePreviewUsesPublicCollectionsAndTaxonomies(t *testing.T) {
	s, db := adminUploadFixture(t)
	ctx := t.Context()
	catRes := adminJSONRequest(t, s, "POST", "/api/v1/admin/categories", map[string]string{"name": "Guides", "slug": "guides"})
	if catRes.Code != 201 {
		t.Fatal(catRes.Code, catRes.Body.String())
	}
	var cat store.Taxonomy
	if err := json.Unmarshal(catRes.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	pubPost, err := db.CreateEntry(ctx, "owner", store.EntryInput{Kind: "post", Slug: "guide-pub", Title: "Public Guide", Body: "Body", Visibility: "public", Taxonomies: []store.Taxonomy{cat}}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(ctx, "owner", pubPost.ID, pubPost.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateEntry(ctx, "owner", store.EntryInput{Kind: "post", Slug: "guide-draft", Title: "Secret Draft Guide", Body: "Hidden", Visibility: "public", Taxonomies: []store.Taxonomy{cat}}, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateFriend(ctx, "owner", store.FriendInput{Name: "Preview Friend", URL: "https://pf.example/", Visible: true}, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateFriend(ctx, "owner", store.FriendInput{Name: "Secret Hidden Friend", URL: "https://hf.example/", Visible: false}, store.ID()); err != nil {
		t.Fatal(err)
	}

	previewSection := adminJSONRequest(t, s, "POST", "/api/v1/admin/preview", map[string]any{
		"kind":          "page",
		"title":         "Guides Hub",
		"slug":          "guides-hub",
		"body":          "Intro text",
		"page_template": "builtin-section",
		"taxonomies":    []store.Taxonomy{cat},
	})
	if previewSection.Code != 200 {
		t.Fatalf("section preview failed: %d %s", previewSection.Code, previewSection.Body.String())
	}
	var sectionResp map[string]string
	if err := json.Unmarshal(previewSection.Body.Bytes(), &sectionResp); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`data-page-template="builtin-section"`, `Public Guide`, `action="/search"`, `name="category"`} {
		if !strings.Contains(sectionResp["html"], want) {
			t.Fatalf("section preview missing %q\n%s", want, sectionResp["html"])
		}
	}
	if strings.Contains(sectionResp["html"], "Secret Draft Guide") {
		t.Fatal("section preview leaked draft post")
	}

	previewFriends := adminJSONRequest(t, s, "POST", "/api/v1/admin/preview", map[string]any{
		"kind":          "page",
		"title":         "Friends Preview",
		"slug":          "neighbors",
		"body":          "Welcome",
		"page_template": "builtin-friends",
	})
	if previewFriends.Code != 200 {
		t.Fatalf("friends preview failed: %d %s", previewFriends.Code, previewFriends.Body.String())
	}
	var friendsResp map[string]string
	if err := json.Unmarshal(previewFriends.Body.Bytes(), &friendsResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(friendsResp["html"], "Preview Friend") || !strings.Contains(friendsResp["html"], `action="/neighbors#friends"`) || strings.Contains(friendsResp["html"], "Secret Hidden Friend") {
		t.Fatalf("friends preview unexpected: %s", friendsResp["html"])
	}
}

func TestPublicSiteLayoutHeaderFooterGroupsAndAdminIsolation(t *testing.T) {
	s, db := adminUploadFixture(t)
	ctx := t.Context()
	pubPage, err := db.CreateEntry(ctx, "owner", store.EntryInput{Kind: "page", Slug: "notes-page", Title: "Notes Public Title", Body: "Notes body", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	pubPage, err = db.PublishEntry(ctx, "owner", pubPage.ID, pubPage.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	draftPage, err := db.CreateEntry(ctx, "owner", store.EntryInput{Kind: "page", Slug: "secret-nav", Title: "Draft Secret Page", Body: "Secret"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}

	layoutRes := adminJSONRequest(t, s, "GET", "/api/v1/admin/site-layout", nil)
	if layoutRes.Code != 200 {
		t.Fatal(layoutRes.Code, layoutRes.Body.String())
	}
	var current struct {
		Layout store.SiteLayout `json:"layout"`
	}
	if err := json.Unmarshal(layoutRes.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	next := current.Layout
	next.HeaderEnabled = true
	next.HeaderTitle = "星海筆記"
	next.HeaderLinks = []store.SiteLayoutLink{
		{PageID: pubPage.ID, Group: "站內"},
		{Label: "Hidden Draft", PageID: draftPage.ID, Group: "站內"},
		{Label: "External", URL: "https://example.org/docs", Group: "外部"},
	}
	next.FooterEnabled = true
	next.FooterText = "Line 1\nLine 2"
	next.FooterLinks = []store.SiteLayoutLink{
		{Label: "歸檔", URL: "/archives/", Group: "導覽"},
		{Label: "RSS", URL: "/feed/", Group: "訂閱"},
	}
	if putRes := adminJSONRequest(t, s, "PUT", "/api/v1/admin/site-layout", next); putRes.Code != 200 {
		t.Fatalf("PUT site-layout failed: %d %s", putRes.Code, putRes.Body.String())
	}

	homeHTML := request(s, "GET", "/", "").Body.String()
	for _, want := range []string{
		`has-custom-brand`,
		`<span class="wordmark-name">星海筆記</span>`,
		`class="nav-group"`,
		`Notes Public Title`,
		`https://example.org/docs`,
		`footer-nav has-groups`,
		`footer-nav-group-title`,
		"Line 1\nLine 2",
	} {
		if !strings.Contains(homeHTML, want) {
			t.Fatalf("public HTML missing %q", want)
		}
	}
	if strings.Contains(homeHTML, "Hidden Draft") || strings.Contains(homeHTML, "Draft Secret Page") {
		t.Fatal("draft page leaked into public header navigation")
	}

	// Admin must remain completely isolated from custom public headbar and footer.
	r := httptest.NewRequest("GET", s.cfg.PublicURL+"/admin", nil)
	r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
	adminRec := httptest.NewRecorder()
	s.ServeHTTP(adminRec, r)
	adminHTML := adminRec.Body.String()
	for _, forbidden := range []string{`class="site-header"`, `class="site-footer"`, `星海筆記`, `Line 1`} {
		if strings.Contains(adminHTML, forbidden) {
			t.Fatalf("/admin leaked public layout element %q", forbidden)
		}
	}
	if !strings.Contains(adminHTML, `data-entry-new="page"`) || !strings.Contains(adminHTML, `id="admin-site-layout-form"`) {
		t.Fatal("/admin missing new custom page or site layout controls")
	}

	// Disabling header and footer hides both on public pages while keeping #page-top and floating controls.
	next.Revision++
	next.HeaderEnabled = false
	next.FooterEnabled = false
	if putRes := adminJSONRequest(t, s, "PUT", "/api/v1/admin/site-layout", next); putRes.Code != 200 {
		t.Fatalf("PUT disable header/footer failed: %d %s", putRes.Code, putRes.Body.String())
	}
	hiddenHTML := request(s, "GET", "/", "").Body.String()
	if strings.Contains(hiddenHTML, `class="site-header"`) || strings.Contains(hiddenHTML, `class="site-footer"`) {
		t.Fatal("disabled header or footer still rendered on public page")
	}
	if !strings.Contains(hiddenHTML, `id="page-top"`) || !strings.Contains(hiddenHTML, `class="floating-controls"`) {
		t.Fatal("hidden header/footer broke floating controls or #page-top anchor")
	}
}

func TestExternalThemeReceivesManagedPageBody(t *testing.T) {
	setup, db := adminUploadFixture(t)
	cfg := setup.cfg
	cfg.ThemesDir = t.TempDir()
	dir := filepath.Join(cfg.ThemesDir, "notebook")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, "theme.json", `{"id":"notebook","name":"Notebook","version":"1","page_templates":[]}`)
	writeFixture(t, dir, "page.gohtml", `<!doctype html><main>{{if .PageBody}}{{.PageBody}}{{else}}{{with .Entry}}<h1>{{.Title}}</h1><div>{{.HTML}}</div>{{end}}{{end}}</main>`)
	s, err := New(cfg, db, setup.auth)
	if err != nil {
		t.Fatal(err)
	}
	cat := store.Taxonomy{ID: store.ID(), Kind: "category", Name: "Journal", Slug: "journal"}
	post, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "post", Slug: "ext-post", Title: "External Theme Post", Body: "Hello", Visibility: "public", Taxonomies: []store.Taxonomy{cat}}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "owner", post.ID, post.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	sec, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "page", Slug: "ext-section", Title: "Journal Hub", PageTemplate: "builtin-section", Visibility: "public", Taxonomies: []store.Taxonomy{cat}}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "owner", sec.ID, sec.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	if err := s.setTheme(t.Context(), "notebook", "owner", store.ID()); err != nil {
		t.Fatal(err)
	}
	res := request(s, "GET", "/ext-section", "")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `data-page-template="builtin-section"`) || !strings.Contains(res.Body.String(), "External Theme Post") {
		t.Fatalf("external theme did not render managed PageBody: %d %s", res.Code, res.Body.String())
	}
	_ = config.Defaults()
	_ = auth.ErrUnauthenticated
}

func TestLegacyEmptyArchivesPageFallsBackToBuiltInArchive(t *testing.T) {
	s, db := adminUploadFixture(t)
	ctx := t.Context()

	post, err := db.CreateEntry(ctx, "owner", store.EntryInput{
		Kind: "post", Slug: "hello-archive", Title: "Archive Entry", Body: "Post body", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(ctx, "owner", post.ID, post.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	emptyArchive, err := db.CreateEntry(ctx, "owner", store.EntryInput{
		Kind: "page", Slug: "archives", Title: "文章", Body: "   ", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	emptyArchive, err = db.PublishEntry(ctx, "owner", emptyArchive.ID, emptyArchive.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildPublicSearch(ctx); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/archives/", "/archives"} {
		res := request(s, "GET", path, "")
		body := res.Body.String()
		if res.Code != 200 || !strings.Contains(body, `class="view-archive`) || !strings.Contains(body, `data-archive-entries`) || !strings.Contains(body, "Archive Entry") {
			t.Fatalf("%s did not fall back to built-in archive: status=%d\n%s", path, res.Code, body)
		}
		if strings.Contains(body, `class="view-entry`) {
			t.Fatalf("%s unexpectedly rendered empty entry view", path)
		}
	}

	qRes := request(s, "GET", "/archives/?q=hello", "")
	if qRes.Code != http.StatusSeeOther || qRes.Header().Get("Location") != "/search?q=hello" {
		t.Fatalf("GET /archives/?q=hello got status=%d location=%q", qRes.Code, qRes.Header().Get("Location"))
	}

	idxRes := request(s, "GET", "/search/index.json", "")
	if idxRes.Code != 200 {
		t.Fatalf("GET /search/index.json status=%d", idxRes.Code)
	}
	var payload publicSearchPayload
	if err := json.Unmarshal(idxRes.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, item := range payload.Items {
		if item.ID == emptyArchive.ID {
			t.Fatalf("empty legacy archives page was indexed in public search: %+v", item)
		}
	}

	updated, err := db.SaveEntry(ctx, "owner", emptyArchive.ID, emptyArchive.Revision, store.EntryInput{
		Kind: "page", Slug: "archives", Title: "所有歸檔", PageTemplate: "builtin-archive", Body: "", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	updated, err = db.PublishEntry(ctx, "owner", updated.ID, updated.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	tplRes := request(s, "GET", "/archives/", "")
	if tplRes.Code != 200 || !strings.Contains(tplRes.Body.String(), `data-page-template="builtin-archive"`) || !strings.Contains(tplRes.Body.String(), "Archive Entry") {
		t.Fatalf("builtin-archive page did not render via serveEntry: status=%d", tplRes.Code)
	}

	custom, err := db.SaveEntry(ctx, "owner", updated.ID, updated.Revision, store.EntryInput{
		Kind: "page", Slug: "archives", Title: "歸檔指南", PageTemplate: "", Body: "Custom archive guide", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(ctx, "owner", custom.ID, custom.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	customRes := request(s, "GET", "/archives/", "")
	if customRes.Code != 200 || !strings.Contains(customRes.Body.String(), `class="view-entry`) || !strings.Contains(customRes.Body.String(), "Custom archive guide") {
		t.Fatalf("custom non-empty archives page did not render via serveEntry: status=%d", customRes.Code)
	}
}
