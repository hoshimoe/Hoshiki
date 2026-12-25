package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestManagedSectionAndArchiveListLocalization(t *testing.T) {
	s, db, _ := fixture(t)
	owner, err := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}

	post, err := db.CreateEntry(t.Context(), owner, store.EntryInput{
		Kind:          "post",
		Slug:          "how-to-get-support",
		Language:      "zh-Hant",
		Title:         "如何提交問題回報",
		Excerpt:       "中文摘要說明。",
		Body:          "中文內文。",
		Format:        "markdown",
		Visibility:    "public",
		AllowComments: true,
		AllowFeed:     true,
		Taxonomies:    []store.Taxonomy{{Kind: "category", Name: "Support", Slug: "support"}},
		Translations: []store.EntryTranslation{{
			Lang:    "en",
			Title:   "How to Get Support",
			Excerpt: "English support summary",
			Body:    "English body",
			Format:  "markdown",
		}},
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), owner, post.ID, post.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	section, err := db.CreateEntry(t.Context(), owner, store.EntryInput{
		Kind:          "page",
		Slug:          "support",
		PageTemplate:  "builtin-section",
		Language:      "zh-Hant",
		Title:         "支援",
		Body:          "",
		Format:        "markdown",
		Visibility:    "public",
		AllowComments: false,
		AllowFeed:     false,
		Taxonomies:    []store.Taxonomy{{Kind: "category", Name: "Support", Slug: "support"}},
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), owner, section.ID, section.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	// Accept-Language header on builtin-section page.
	req := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/support", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /support status=%d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "How to Get Support") || !strings.Contains(body, "English support summary") {
		t.Fatalf("GET /support (Accept-Language: en) did not localize post title/excerpt")
	}
	if strings.Contains(body, "如何提交問題回報") || strings.Contains(body, "中文摘要說明。") {
		t.Fatalf("GET /support (Accept-Language: en) leaked Chinese title/excerpt")
	}

	// Explicit ?lang=en on builtin-section page.
	w = request(s, http.MethodGet, "/support?lang=en", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "How to Get Support") || !strings.Contains(w.Body.String(), "English support summary") {
		t.Fatalf("GET /support?lang=en did not localize post title/excerpt (code=%d)", w.Code)
	}

	// Explicit ?lang=en on /archives/.
	w = request(s, http.MethodGet, "/archives/?lang=en", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "How to Get Support") {
		t.Fatalf("GET /archives/?lang=en did not localize post title (code=%d)", w.Code)
	}
}
