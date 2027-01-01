package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/config"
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

func TestFirstVisitLanguagePromptAndBCP47(t *testing.T) {
	// All 5 built-in languages must carry non-empty prompt strings.
	for _, lang := range supportedUILanguages {
		msgs := defaultUIStrings[lang]
		for _, key := range []string{"lang_prompt_label", "lang_prompt_message", "lang_prompt_switch", "lang_prompt_dismiss"} {
			if strings.TrimSpace(msgs[key]) == "" {
				t.Errorf("defaultUIStrings[%q][%q] is empty", lang, key)
			}
		}
	}

	// BCP-47 normalization and Accept-Language look-ahead.
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"zh-MY", "zh"},
		{"zh_CN", "zh"},
		{"zh-Hans-TW", "zh"},
		{"zh-Hant-CN", "zh-Hant"},
	} {
		if got := store.NormalizeLanguageTag(tc.raw); got != tc.want {
			t.Errorf("NormalizeLanguageTag(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	for _, tc := range []struct {
		header string
		want   string
	}{
		{"zh, zh-TW;q=0.9", "zh-Hant"},
		{"zh, zh-CN;q=0.9", "zh"},
		{"en;q=0, ja;q=0.8", "ja"},
		{"zh_HK, en;q=0.5", "zh-Hant"},
		{"zh-Hans-TW", "zh"},
		{"zh-Hant-CN", "zh-Hant"},
		{"zh-MY", "zh"},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://blog.example/", nil)
		req.Header.Set("Accept-Language", tc.header)
		got, explicit := preferredLanguage(req)
		if got != tc.want || explicit {
			t.Errorf("preferredLanguage(%q) = (%q, %v), want (%q, false)", tc.header, got, explicit, tc.want)
		}
	}

	s, db, _ := fixture(t)
	owner, err := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	post, err := db.CreateEntry(t.Context(), owner, store.EntryInput{
		Kind:          "post",
		Slug:          "bilingual-prompt-post",
		Language:      "zh-Hant",
		Title:         "繁體標題",
		Excerpt:       "繁體摘要",
		Body:          "繁體內文",
		Format:        "markdown",
		Visibility:    "public",
		AllowComments: true,
		AllowFeed:     true,
		Translations: []store.EntryTranslation{{
			Lang:    "en",
			Title:   "English Title",
			Excerpt: "English Excerpt",
			Body:    "English Body",
			Format:  "markdown",
		}},
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), owner, post.ID, post.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	// First visit without cookie or ?lang= emits hidden, empty, non-translated prompt element with all 5 languages.
	w := request(s, http.MethodGet, "/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET / status=%d", w.Code)
	}
	body := w.Body.String()
	asideRe := regexp.MustCompile(`<aside class="lang-prompt" data-lang-prompt data-current="([^"]+)" data-copy="([^"]+)" hidden translate="no"></aside>`)
	m := asideRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("GET / missing expected hidden data-lang-prompt aside")
	}
	if m[1] != "zh-Hant" {
		t.Fatalf("data-current = %q, want zh-Hant", m[1])
	}
	var copyMap map[string]langPromptEntry
	if err := json.Unmarshal([]byte(html.UnescapeString(m[2])), &copyMap); err != nil {
		t.Fatalf("invalid data-copy JSON: %v", err)
	}
	for _, lang := range supportedUILanguages {
		entry, ok := copyMap[lang]
		if !ok || entry.Message == "" || entry.SwitchLabel == "" || entry.DismissLabel == "" || entry.HTMLLang == "" {
			t.Errorf("data-copy[%q] incomplete: %+v", lang, entry)
		}
	}

	// Explicit ?lang= or hoshiki.translation cookie omits the prompt.
	w = request(s, http.MethodGet, "/?lang=en", "")
	if strings.Contains(w.Body.String(), "data-lang-prompt") {
		t.Fatalf("GET /?lang=en should omit data-lang-prompt")
	}
	reqCookie := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/", nil)
	reqCookie.AddCookie(&http.Cookie{Name: "hoshiki.translation", Value: "ja"})
	w = httptest.NewRecorder()
	s.ServeHTTP(w, reqCookie)
	if strings.Contains(w.Body.String(), "data-lang-prompt") {
		t.Fatalf("GET / with hoshiki.translation cookie should omit data-lang-prompt")
	}

	// /admin omits the prompt.
	w = request(s, http.MethodGet, "/admin", "")
	if strings.Contains(w.Body.String(), "data-lang-prompt") {
		t.Fatalf("GET /admin should omit data-lang-prompt")
	}

	// Multilingual post matched via Accept-Language sets data-current to the matched language.
	reqEN := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/posts/bilingual-prompt-post", nil)
	reqEN.Header.Set("Accept-Language", "en-US,en;q=0.9")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, reqEN)
	if w.Code != http.StatusOK {
		t.Fatalf("GET multilingual post status=%d", w.Code)
	}
	m = asideRe.FindStringSubmatch(w.Body.String())
	if m == nil || m[1] != "en" {
		t.Fatalf("multilingual post with Accept-Language: en-US expected data-current=en, got match=%v", m)
	}
}

func TestSharedPreferencesValidationAndConsentGating(t *testing.T) {
	// Invalid configs are rejected.
	for _, tc := range []config.SharedPreferences{
		{LanguageCookie: "bad name"},
		{ConsentCookie: "site_consent"},
		{ConsentCookie: "site_consent", ConsentAllowed: "same", ConsentEssential: "same"},
		{CookieDomain: "localhost"},
		{CookieDomain: "-bad.example"},
	} {
		if err := tc.Validate(); err == nil {
			t.Errorf("expected Validate() error for %+v", tc)
		}
	}

	valid := config.SharedPreferences{
		CookieDomain:         "example.test",
		LanguageCookie:       "site_lang",
		ThemeCookie:          "site_theme",
		ConsentCookie:        "site_consent",
		ConsentAllowed:       "pref-v1",
		ConsentEssential:     "ess-v1",
		DisableConsentBanner: true,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid SharedPreferences rejected: %v", err)
	}

	s, _, _ := fixture(t)
	s.cfg.SharedPreferences = valid

	// Renders data-shared-prefs on <html>.
	w := request(s, http.MethodGet, "/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET / status=%d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `data-shared-prefs="`) {
		t.Fatalf("GET / missing data-shared-prefs attribute")
	}

	// Unconsented site_lang cookie is ignored; prompt still renders and Cache-Control is private, no-store.
	reqUnconsented := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/", nil)
	reqUnconsented.AddCookie(&http.Cookie{Name: "site_lang", Value: "ja"})
	w = httptest.NewRecorder()
	s.ServeHTTP(w, reqUnconsented)
	if !strings.Contains(w.Body.String(), `lang="zh-Hant"`) || !strings.Contains(w.Body.String(), "data-lang-prompt") {
		t.Fatalf("unconsented shared language cookie must be ignored")
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if !strings.Contains(w.Header().Get("Vary"), "Cookie") {
		t.Fatalf("Vary header missing Cookie: %q", w.Header().Get("Vary"))
	}

	// Consented site_lang cookie switches UI language and suppresses prompt.
	reqConsented := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/", nil)
	reqConsented.AddCookie(&http.Cookie{Name: "site_consent", Value: "pref-v1"})
	reqConsented.AddCookie(&http.Cookie{Name: "site_lang", Value: "ja"})
	w = httptest.NewRecorder()
	s.ServeHTTP(w, reqConsented)
	if !strings.Contains(w.Body.String(), `lang="ja"`) {
		t.Fatalf("consented shared language cookie did not switch html lang to ja")
	}
	if strings.Contains(w.Body.String(), "data-lang-prompt") {
		t.Fatalf("consented shared language cookie should suppress data-lang-prompt")
	}

	// Essential-only consent ignores both shared language and fallback hoshiki.translation cookie.
	reqEssential := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/", nil)
	reqEssential.AddCookie(&http.Cookie{Name: "site_consent", Value: "ess-v1"})
	reqEssential.AddCookie(&http.Cookie{Name: "site_lang", Value: "en"})
	reqEssential.AddCookie(&http.Cookie{Name: "hoshiki.translation", Value: "ja"})
	w = httptest.NewRecorder()
	s.ServeHTTP(w, reqEssential)
	if !strings.Contains(w.Body.String(), `lang="zh-Hant"`) {
		t.Fatalf("essential consent must ignore language cookies")
	}
	if c := visitorConsentWith(reqEssential, valid); c.Preferences || c.ThirdPartyAvatars {
		t.Fatalf("essential consent returned %+v", c)
	}
}
