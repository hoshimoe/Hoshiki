package web

import (
	"bytes"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestBuiltinTemplatesPreserveInteractiveContracts(t *testing.T) {
	registry, err := ThemeRegistry(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	entry := entryView{
		Entry: store.Entry{ID: "post", Kind: "post", Title: "Post", AllowComments: true, PublishedAt: time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)},
		URL:   "/posts/post", Date: "2026-11-19", HTML: template.HTML(`<h2 id="section">Section</h2><p>Body</p>`),
	}
	for _, themeID := range []string{"celestia", "paper", "midnight", "lumen"} {
		t.Run(themeID, func(t *testing.T) {
			bundle, ok := registry.Get(themeID)
			if !ok {
				t.Fatal("missing built-in theme")
			}
			render := func(p page) string {
				t.Helper()
				p.SiteTitle = "Hoshiki"
				setThemeFields(&p, bundle)
				var body bytes.Buffer
				if err := bundle.Render(&body, p); err != nil {
					t.Fatal(err)
				}
				return body.String()
			}
			entry.ExplicitExcerpt = true
			entry.Excerpt = "Summary lede"
			entry.Taxonomies = []store.Taxonomy{{Kind: "category", Slug: "tech", Name: "Tech"}}
			post := render(page{View: "entry", Entry: &entry, CommentsEnabled: true, ClientSearch: true})
			for _, marker := range []string{
				`<meta name="darkreader-lock">`,
				`/themes/` + themeID + `/assets/base.css`, `/assets/comments.css`, `/assets/emotes.css`,
				`/assets/reader-outline.js`, `/assets/translation.js`, `data-translation-menu`,
				`data-translation-root`, `data-reader-outline`, `data-translation-title`,
				`class="icon-button header-search-link"`, `href="/search"`,
				`class="reading-lede" data-translation-excerpt`, `class="reading-followup"`, `href="/category/tech/"`,
				`id="page-top"`, `href="#page-top"`, `data-settings-open`, `data-settings-dialog`,
				`data-comment-composer`, `data-show-comment-time="false"`,
			} {
				if !strings.Contains(post, marker) {
					t.Errorf("post lost %q", marker)
				}
			}
			if strings.Count(post, `id="visitor-settings"`) != 1 {
				t.Error("post must have one shared settings form")
			}
			header, _, _ := strings.Cut(post, "</header>")
			if strings.Contains(header, `href="/settings"`) || strings.Index(header, `href="/links"`) > strings.Index(header, `href="/about"`) {
				t.Error("header changed floating settings or navigation order")
			}
			plain := entry
			plain.Kind = "page"
			plain.PageTemplate = "wide"
			pageBody := template.HTML(`<article data-page-template="wide"><p>Custom layout</p></article>`)
			publicPage := render(page{View: "entry", Entry: &plain, PageBody: pageBody})
			if !strings.Contains(publicPage, string(pageBody)) || strings.Contains(publicPage, `data-translation-root`) || strings.Contains(publicPage, `data-translation-menu`) {
				t.Error("page template or post-only article translation control boundary changed")
			}
			if !strings.Contains(publicPage, `/assets/translation.js`) || !strings.Contains(publicPage, `data-global-translation`) {
				t.Error("public page missing global translation script or settings control")
			}
			settings := render(page{View: "settings"})
			if strings.Count(settings, `id="visitor-settings"`) != 1 || strings.Contains(settings, `data-settings-dialog`) {
				t.Error("settings route duplicated its form in a dialog")
			}
			if !strings.Contains(settings, `data-global-translation`) || !strings.Contains(settings, `/assets/translation.js`) {
				t.Error("settings route missing global translation setting")
			}
			archive := render(page{View: "archive", Entries: []entryView{entry}, Reading: store.ReadingPolicy{ArchiveSort: "date"}})
			for _, marker := range []string{`data-archive-sort`, `data-archive-entries data-archive-years`, `data-archive-date="2026-11-19"`, `<h2 class="archive-year">2026</h2>`, `<time>11-19</time><h3>`, `/assets/collections.js`} {
				if !strings.Contains(archive, marker) {
					t.Errorf("archive lost %q", marker)
				}
			}
			archive = render(page{View: "archive", Entries: []entryView{entry}, Reading: store.ReadingPolicy{ArchiveSort: "title"}})
			if strings.Contains(archive, `class="archive-year"`) || !strings.Contains(archive, `<time>2026-11-19</time>`) {
				t.Error("title-sorted archive retained date groups")
			}
		})
	}
}

func TestLoginWearsTheSelectedThemeBeforeItsOwnStyles(t *testing.T) {
	s, _ := adminSignInFixture(t)
	for _, id := range []string{"paper", "midnight", "lumen", "celestia"} {
		t.Run(id, func(t *testing.T) {
			if err := s.db.SetTheme(t.Context(), "operator", id, "login-theme-"+id); err != nil {
				t.Fatal(err)
			}
			w := request(s, "GET", "/login", "")
			body := w.Body.String()
			if w.Code != 200 || !strings.Contains(body, `data-theme="`+id+`"`) || !strings.Contains(body, `class="backdrop"`) {
				t.Fatal("login lacks the theme marker or the public backdrop", w.Code)
			}
			// The theme's own stylesheets (in the order its metadata gives) come first, then the login layout.
			theme, _ := s.themes.Get(id)
			last := -1
			for _, style := range theme.Metadata().Styles {
				link := strings.Index(body, `href="/themes/`+id+`/assets/`+style+`"`)
				if link <= last {
					t.Fatalf("theme stylesheet %s missing or out of order", style)
				}
				last = link
			}
			login := strings.Index(body, `href="/assets/admin-signin.css"`)
			if login <= last {
				t.Fatal("login styles must load after the theme's, so they only lay the card out")
			}
		})
	}
}

func TestNativeAppearanceBootstrapOnPublicAdminAndLogin(t *testing.T) {
	s, _ := adminUploadFixture(t)
	for _, path := range []string{"/", "/admin", "/login"} {
		t.Run(path, func(t *testing.T) {
			r := httptest.NewRequest("GET", s.cfg.PublicURL+path, nil)
			r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			body := w.Body.String()
			lock := strings.Index(body, `<meta name="darkreader-lock">`)
			consent := strings.Index(body, `<script src="/assets/consent.js"></script>`)
			appearance := strings.Index(body, `<script src="/assets/color-mode.js"></script>`)
			styles := strings.Index(body, `<link rel="stylesheet"`)
			if w.Code != 200 || lock < 0 || consent <= lock || appearance <= consent || styles <= appearance {
				t.Fatal("native appearance lock and consent bootstrap must precede styles", w.Code)
			}
			if strings.Count(body, `<meta name="darkreader-lock">`) != 1 {
				t.Fatal("appearance lock must occur once")
			}
		})
	}
}
