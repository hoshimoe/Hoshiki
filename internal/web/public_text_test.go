package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

// The "#" beside a heading is a link affordance, not text: list excerpts, the
// search excerpt and the searchable text leave it out, and search excerpts
// skip code the way list excerpts do.
func TestExcerptsLeaveOutHeadingPermalinksAndCode(t *testing.T) {
	s, db, cfg := fixture(t)
	body := "## 前言\n\n這是正文的第一段。\n\n## 參考 [連結](https://example.test/)\n\n```go\nfunc main() {}\n```\n\n結尾。"
	rendered := string(s.renderer.HTML(body, "markdown"))
	if strings.Count(rendered, ">#<") != 2 {
		t.Fatalf("both heading shapes need a # permalink for this test: %s", rendered)
	}
	excerpt := contentExcerpt(rendered, 140)
	if strings.Contains(excerpt, "#") || !strings.Contains(excerpt, "前言 這是正文的第一段。") || strings.Contains(excerpt, "func main") {
		t.Fatalf("list excerpt: %q", excerpt)
	}
	if text := searchPlainText(rendered); strings.Contains(text, "#") || !strings.Contains(text, "func main() {}") {
		t.Fatalf("searchable text keeps code but no permalink marks: %q", text)
	}
	in := store.EntryInput{Kind: "post", Slug: "headings", Title: "Headings", Format: "markdown", Visibility: "public", Body: body}
	entry, err := db.CreateEntry(t.Context(), "author", in, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	// The index is built when the server starts or publishes through the API.
	if s, err = NewContext(t.Context(), cfg, db, s.auth); err != nil {
		t.Fatal(err)
	}
	payload := searchPayload(t, s)
	if len(payload.Items) != 1 {
		t.Fatalf("index items: %#v", payload.Items)
	}
	if got := payload.Items[0].Excerpt; strings.Contains(got, "#") || strings.Contains(got, "func main") || !strings.HasPrefix(got, "前言 這是正文的第一段。") {
		t.Fatalf("search excerpt: %q", got)
	}
	if home := request(s, "GET", "/", "").Body.String(); strings.Contains(home, "前言 # 這是") {
		t.Fatal("home excerpt kept the permalink mark")
	}
}

// Category and tag pages are titled with the name readers know, not the slug
// in the address.
func TestTaxonomyArchivesUseTheDisplayName(t *testing.T) {
	s, db, _ := fixture(t)
	in := store.EntryInput{Kind: "post", Slug: "named", Title: "Named", Format: "markdown", Visibility: "public", Body: "Body",
		Taxonomies: []store.Taxonomy{{Kind: "category", Name: "技術筆記", Slug: "tech"}, {Kind: "tag", Name: "部署心得", Slug: "deploy-notes"}}}
	entry, err := db.CreateEntry(t.Context(), "author", in, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	for path, name := range map[string]string{"/category/tech/": "技術筆記", "/tag/deploy-notes/": "部署心得"} {
		w := request(s, "GET", path, "")
		page := w.Body.String()
		if w.Code != 200 || !strings.Contains(page, "<title>"+name) || !strings.Contains(page, ">"+name+"<") {
			t.Fatalf("%s: %d, want the name %s in the title and heading", path, w.Code, name)
		}
		if !strings.Contains(page, `<form class="search" action="/search"`) {
			t.Fatalf("%s: archive toolbar search form must target /search", path)
		}
		if strings.HasPrefix(path, "/category/") && !strings.Contains(page, `class="taxonomy-strip"`) {
			t.Fatalf("%s: category archive missing taxonomy strip", path)
		}
		if strings.HasPrefix(path, "/category/") && !strings.Contains(page, `href="/category/tech/" aria-current="page"`) {
			t.Fatalf("%s: active category chip missing aria-current", path)
		}
	}
	s.cfg.SearchMode = "server"
	if serverCat := request(s, "GET", "/category/tech/", "").Body.String(); !strings.Contains(serverCat, `<form class="search" action="/search"`) {
		t.Fatal("server-mode archive search form must still submit through /search redirect")
	}
	// Without a public entry there is no name to show; the slug stays.
	if w := request(s, "GET", "/category/unused/", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "<title>unused") {
		t.Fatalf("unknown slug: %d", w.Code)
	}
}

// A built-in page template shows a lede only when the author wrote one; an
// excerpt made from the body would repeat the first paragraph right above it.
func TestPageTemplatesShowOnlyAWrittenLede(t *testing.T) {
	s, db, _ := fixture(t)
	for _, page := range []store.EntryInput{
		{Kind: "page", Slug: "about-plain", Title: "About", PageTemplate: "builtin-about", Format: "markdown", Visibility: "public", Body: "第一段介紹文字。"},
		{Kind: "page", Slug: "about-lede", Title: "About", PageTemplate: "builtin-about", Format: "markdown", Visibility: "public", Body: "第一段介紹文字。", Excerpt: "手寫的導言"},
	} {
		entry, err := db.CreateEntry(t.Context(), "author", page, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, store.ID()); err != nil {
			t.Fatal(err)
		}
	}
	if plain := request(s, "GET", "/about-plain", "").Body.String(); strings.Contains(plain, "reading-lede") || strings.Count(plain, "第一段介紹文字。") < 1 {
		t.Fatal("a page without a written excerpt must not repeat its first paragraph as a lede")
	}
	if written := request(s, "GET", "/about-lede", "").Body.String(); !strings.Contains(written, `<p class="reading-lede">手寫的導言</p>`) {
		t.Fatal("a written excerpt is the lede")
	}
}

func TestMarkdownLineBreaksPreviewPublicExcerptAndSearch(t *testing.T) {
	s, db, _ := fixture(t)
	owner, err := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "owner"}}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: owner, Issuer: "test", Subject: "owner", CSRFToken: "test-csrf"}}

	body := "第一行\n第二行\n\n\n第三段"

	payload, _ := json.Marshal(map[string]string{"body": body, "format": "markdown", "kind": "post", "title": "換行測試"})
	req := httptest.NewRequest("POST", "http://localhost:26820/api/v1/admin/preview", strings.NewReader(string(payload)))
	req.Header.Set("X-CSRF-Token", "test-csrf")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	var preview struct {
		HTML string `json:"html"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil {
		t.Fatalf("preview failed: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(preview.HTML, "<p>第一行<br/>\n第二行</p>") || !strings.Contains(preview.HTML, `class="prose-blank"`) {
		t.Fatalf("preview HTML missing preserved line breaks: %s", preview.HTML)
	}

	entry, err := db.CreateEntry(t.Context(), owner, store.EntryInput{
		Kind: "post", Slug: "line-breaks", Title: "換行測試", Body: body, Format: "markdown", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if entry, err = db.PublishEntry(t.Context(), owner, entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	pub := request(s, "GET", store.Path(entry), "")
	if pub.Code != 200 {
		t.Fatalf("GET public post = %d", pub.Code)
	}
	pubHTML := pub.Body.String()
	if !strings.Contains(pubHTML, "<p>第一行<br/>\n第二行</p>") || !strings.Contains(pubHTML, `class="prose-blank"`) {
		t.Fatalf("public page missing preserved line breaks: %s", pubHTML)
	}

	rendered := string(s.renderer.HTML(body, "markdown"))
	if got := contentExcerpt(rendered, 140); got != "第一行 第二行 第三段" {
		t.Fatalf("contentExcerpt = %q, want %q", got, "第一行 第二行 第三段")
	}
	if got := searchPlainText(rendered); got != "第一行 第二行 第三段" {
		t.Fatalf("searchPlainText = %q, want %q", got, "第一行 第二行 第三段")
	}
}
