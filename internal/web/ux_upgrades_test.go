package web

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func tinyPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 37, G: 99, B: 235, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Guard against Go module zipping silently stripping any directory named "vendor"
// inside embedded frontend assets (which previously broke OpenCC on downstream builds).
func TestEmbeddedAssetsExcludeVendorAndServeOpenCC(t *testing.T) {
	err := fs.WalkDir(assets, "assets", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "vendor" {
			t.Fatalf("embedded asset directory %q must not be named 'vendor' (go mod strips vendor/ directories)", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s, _, _ := fixture(t)
	for _, path := range []string{"/assets/lib/opencc/1.4.2/t2cn.js", "/assets/lib/opencc/1.4.2/cn2t.js", "/assets/forum.css"} {
		w := request(s, "GET", path, "")
		if w.Code != 200 || w.Body.Len() < 100 {
			t.Fatalf("GET %s: status=%d len=%d", path, w.Code, w.Body.Len())
		}
	}
}

func TestAutoSlugModesAndArchivesPrefixRouting(t *testing.T) {
	s, db, _ := fixture(t)
	// Configure CID auto-slug + /archives/ prefix.
	prefix := "archives"
	mode := "cid"
	if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{PostURLPrefix: &prefix, PostSlugMode: &mode}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	// Create post with EMPTY slug -> auto-generates "1".
	e1, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "post", Title: "First Auto Post", Body: "Hello auto slug", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if e1.Slug != "1" {
		t.Fatalf("expected cid auto-slug '1', got %q", e1.Slug)
	}
	e1, err = db.PublishEntry(t.Context(), "owner", e1.ID, e1.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	// Accessible at BOTH /archives/1 and /posts/1, and canonical URL uses /archives/1.
	w := request(s, "GET", "/archives/1", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "First Auto Post") || !strings.Contains(w.Body.String(), `href="`+s.cfg.PublicURL+`/archives/1"`) {
		t.Fatalf("GET /archives/1 failed: status=%d", w.Code)
	}
	w2 := request(s, "GET", "/posts/1", "")
	if w2.Code != 200 || !strings.Contains(w2.Body.String(), "First Auto Post") {
		t.Fatalf("GET /posts/1 failed: status=%d", w2.Code)
	}
	// Second post auto-generates "2" without conflict.
	e2, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "post", Title: "Second Auto Post", Body: "Hello 2", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if e2.Slug != "2" {
		t.Fatalf("expected cid auto-slug '2', got %q", e2.Slug)
	}
}

func TestMultiGroupEmotePacksAndMediaGroups(t *testing.T) {
	s, db, _ := fixture(t)
	// Ensure owner has admin role.
	if _, err := db.DB().Exec("INSERT OR IGNORE INTO members VALUES('owner','test','owner','Owner','public-owner',?)", "2026-12-06T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	// 1. Multi-pack stickers
	pack2, err := db.CreateEmotePack(t.Context(), "owner", true, "星穹貼圖組", store.ID())
	if err != nil {
		t.Fatal(err)
	}
	pngData := tinyPNGBytes(t)
	mediaID := store.ID()
	if err := s.blobs.Put(t.Context(), mediaID+".png", pngData); err != nil {
		t.Fatal(err)
	}
	emote, err := db.AddEmote(t.Context(), "owner", true, "Wave", store.Media{
		ID: mediaID, StorageKey: mediaID + ".png", Name: "wave.png", MIME: "image/png",
		Size: int64(len(pngData)), Checksum: checksum(pngData),
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetEmotePack(t.Context(), "owner", true, emote.ID, pack2.ID, store.ID()); err != nil {
		t.Fatal(err)
	}
	packs, err := db.ListEmotePacks(t.Context(), "owner", true)
	if err != nil || len(packs) != 2 {
		t.Fatalf("ListEmotePacks got %+v err=%v", packs, err)
	}
	// Public catalog exposes the named pack as its own group.
	catW := request(s, "GET", "/api/v1/emotes", "")
	if catW.Code != 200 || !strings.Contains(catW.Body.String(), "星穹貼圖組") {
		t.Fatalf("GET /api/v1/emotes missing custom pack: %d %s", catW.Code, catW.Body.String())
	}
	// Deleting pack2 moves sticker back to default without losing the sticker!
	if err := db.DeleteEmotePack(t.Context(), "owner", true, pack2.ID, store.ID()); err != nil {
		t.Fatal(err)
	}
	_, defaultItems, defaultTotal, err := db.EmotePack(t.Context(), "owner", true, 1, 20)
	if err != nil || defaultTotal != 1 || len(defaultItems) != 1 {
		t.Fatalf("expected emote moved back to default pack, got total=%d err=%v", defaultTotal, err)
	}

	// 2. Media Library Groups (create, assign, filter, delete preserves files)
	grp, err := db.CreateMediaGroup(t.Context(), "owner", "教學截圖", store.ID())
	if err != nil {
		t.Fatal(err)
	}
	m2ID := store.ID()
	if _, err := db.SaveMedia(t.Context(), "owner", store.Media{
		ID: m2ID, StorageKey: m2ID + ".png", Name: "guide.png", MIME: "image/png",
		Size: int64(len(pngData)), Checksum: checksum(pngData),
	}, store.ID()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMediaGroup(t.Context(), "owner", []string{m2ID}, grp.ID, store.ID()); err != nil {
		t.Fatal(err)
	}
	filtered, total, err := db.AdminMedia(t.Context(), store.AdminMediaOptions{Page: 1, Limit: 20, GroupID: grp.ID})
	if err != nil || total != 1 || len(filtered) != 1 || filtered[0].GroupID != grp.ID || filtered[0].GroupName != "教學截圖" {
		t.Fatalf("AdminMedia group filter failed: total=%d items=%+v err=%v", total, filtered, err)
	}
	if err := db.DeleteMediaGroup(t.Context(), "owner", grp.ID, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Media(t.Context(), m2ID); err != nil {
		t.Fatalf("deleting media group unexpectedly deleted media file: %v", err)
	}
}

func TestMultilingualEntryVersionsAndForumTheme(t *testing.T) {
	s, db, _ := fixture(t)
	// Apply forum theme + custom non-blog SiteLayout.
	if err := db.SetTheme(t.Context(), "owner", "forum", store.ID()); err != nil {
		t.Fatal(err)
	}
	layout := store.SiteLayout{
		Revision:      1,
		HeaderEnabled: true,
		HeaderTitle:   "Community Help",
		HeaderLinks:   []store.SiteLayoutLink{{Label: "討論區", URL: "/discussions"}, {Label: "常見問題", URL: "/faq"}},
		FooterEnabled: true,
		FooterText:    "© Community Help",
		FooterLinks:   []store.SiteLayoutLink{{Label: "隱私", URL: "/privacy"}},
		HeroKicker:    "官方幫助與支援中心",
		FeedHeading:   "最新討論",
		HideBrandSeal: true,
		HeroLinks:     []store.SiteLayoutLink{{Label: "討論區", URL: "/discussions"}, {Label: "常見問題", URL: "/faq"}},
	}
	if _, err := db.SetSiteLayout(t.Context(), "owner", 1, layout, store.ID()); err != nil {
		t.Fatal(err)
	}
	// Create a multilingual post (zh-Hant primary + en & ja translations).
	entry, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{
		Kind:       "post",
		Slug:       "welcome-help",
		Language:   "zh-Hant",
		Title:      "歡迎來到支援中心",
		Excerpt:    "繁體中文摘要",
		Body:       "這是繁體中文正文。",
		Visibility: "public",
		Translations: []store.EntryTranslation{
			{Lang: "en", Title: "Welcome to Help Center", Excerpt: "English summary", Body: "This is the English guide."},
			{Lang: "ja", Title: "ヘルプセンターへようこそ", Excerpt: "日本語の要約", Body: "これは日本語ガイドです。"},
		},
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "owner", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	// Home page uses forum theme, custom hero kicker, feed heading, NO hardcoded "的個人部落格" or red seal!
	homeW := request(s, "GET", "/", "")
	homeBody := homeW.Body.String()
	if homeW.Code != 200 || !strings.Contains(homeBody, `data-theme="forum"`) || !strings.Contains(homeBody, "官方幫助與支援中心") || !strings.Contains(homeBody, "最新討論") || strings.Contains(homeBody, "的個人部落格") {
		t.Fatalf("forum home rendering mismatch (status=%d)", homeW.Code)
	}

	// Default visit serves zh-Hant with hreflang links & switcher pills.
	zhW := request(s, "GET", "/posts/welcome-help", "")
	if zhW.Code != 200 || !strings.Contains(zhW.Body.String(), "歡迎來到支援中心") || !strings.Contains(zhW.Body.String(), `hreflang="en"`) || !strings.Contains(zhW.Body.String(), `data-entry-lang-link="ja"`) {
		t.Fatalf("default entry render missing multilingual controls (status=%d)", zhW.Code)
	}

	// Cookie hoshiki.translation=en automatically serves authored English version with zero external API!
	enReq := httptest.NewRequest("GET", s.cfg.PublicURL+"/posts/welcome-help", nil)
	enReq.AddCookie(&http.Cookie{Name: "hoshiki.translation", Value: "en"})
	enW := httptest.NewRecorder()
	s.ServeHTTP(enW, enReq)
	if enW.Code != 200 || !strings.Contains(enW.Body.String(), "Welcome to Help Center") || !strings.Contains(enW.Body.String(), "This is the English guide.") || !strings.Contains(enW.Body.String(), `data-authored-lang="en"`) {
		t.Fatalf("cookie-selected English version not auto-loaded (status=%d)", enW.Code)
	}

	// Explicit ?lang=ja serves Japanese version.
	jaW := request(s, "GET", "/posts/welcome-help?lang=ja", "")
	if jaW.Code != 200 || !strings.Contains(jaW.Body.String(), "ヘルプセンターへようこそ") || !strings.Contains(jaW.Body.String(), "これは日本語ガイドです。") {
		t.Fatalf("query-selected Japanese version failed (status=%d)", jaW.Code)
	}
}

func TestBuiltInThemesHeroLinksRecoveryAndFullI18n(t *testing.T) {
	s, db := adminUploadFixture(t)

	// 1. Built-in themes are strictly celestia (default) and forum; legacy IDs fall back to celestia.
	listed := s.themes.List()
	if len(listed) != 2 || listed[0].ID != "celestia" || listed[1].ID != "forum" {
		t.Fatalf("unexpected built-in theme list: %#v", listed)
	}
	for _, legacy := range []string{"paper", "midnight", "lumen"} {
		if err := db.SetTheme(t.Context(), "owner", legacy, store.ID()); err != nil {
			t.Fatal(err)
		}
		w := request(s, "GET", "/", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `data-theme="celestia"`) {
			t.Fatalf("legacy theme %q did not fall back to celestia (status=%d)", legacy, w.Code)
		}
	}

	// 2. Existing SiteLayout with revision > 0 and empty HeroLinks restores all 4 default hero buttons.
	layout := store.SiteLayout{
		SiteDescription: "自訂首頁標語：隨手記下程式與想法。",
		HeaderEnabled:   true,
		HeaderTitle:     "Hoshiki",
		HeaderLinks:     []store.SiteLayoutLink{{Label: "文章", URL: "/"}, {Label: "歸檔", URL: "/archives/"}, {Label: "關於", URL: "/about/"}},
		FooterEnabled:   true,
		FooterText:      "© Hoshiki",
		FooterLinks:     []store.SiteLayoutLink{{Label: "隱私", URL: "/privacy"}},
		Translations: map[string]store.SiteLayoutTranslation{
			"en": {SiteDescription: "Custom English tagline for coding and life."},
			"ja": {SiteDescription: "コードと日常のメモ。"},
		},
		UILabels: map[string]map[string]string{
			"en": {"sort_priority": "Featured & Pinned", "toc_title": "Outline"},
		},
		TaxonomyLabels: map[string]map[string]string{
			"tech": {"en": "Engineering"},
		},
	}
	savedLayout, err := db.SetSiteLayout(t.Context(), "owner", 1, layout, store.ID())
	if err != nil {
		t.Fatal(err)
	}

	post, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{
		Kind:       "post",
		Slug:       "i18n-toc-post",
		Title:      "測試文章",
		Body:       "## 第一節\n\n內文一。\n\n## 第二節\n\n內文二。",
		Visibility: "public",
		Taxonomies: []store.Taxonomy{{Kind: "category", Name: "技術", Slug: "tech"}},
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "owner", post.ID, post.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}

	// Default zh-Hant home shows custom tagline and restored 4 hero buttons.
	zhHome := request(s, "GET", "/", "")
	zhBody := zhHome.Body.String()
	for _, want := range []string{"自訂首頁標語：隨手記下程式與想法。", `class="masthead-links"`, "歸檔", "關於", "RSS", `data-i18n=`} {
		if !strings.Contains(zhBody, want) {
			t.Fatalf("zh-Hant home missing %q", want)
		}
	}

	// English cookie switches nav, hero chips, custom tagline, filter/sort bar, custom ui_labels & taxonomy_labels, and sets no-store + Vary: Cookie.
	enReq := httptest.NewRequest("GET", s.cfg.PublicURL+"/", nil)
	enReq.AddCookie(&http.Cookie{Name: "hoshiki.translation", Value: "en"})
	enHome := httptest.NewRecorder()
	s.ServeHTTP(enHome, enReq)
	enBody := enHome.Body.String()
	if enHome.Code != 200 {
		t.Fatalf("en home status = %d", enHome.Code)
	}
	if enHome.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(enHome.Header().Get("Vary"), "Cookie") {
		t.Fatalf("localized response missing safe cache headers: cc=%q vary=%q", enHome.Header().Get("Cache-Control"), enHome.Header().Get("Vary"))
	}
	for _, want := range []string{
		`<html lang="en"`,
		"Custom English tagline for coding and life.",
		"Posts", "Archives", "About", "RSS",
		"Show", "All posts", "Sort", "Featured &amp; Pinned",
		"Engineering",
		`&#34;_lang&#34;:&#34;en&#34;`,
	} {
		if !strings.Contains(enBody, want) {
			t.Fatalf("en home missing %q", want)
		}
	}

	// Article page in English uses overridden TOC title ("Outline").
	enPost := request(s, "GET", "/posts/i18n-toc-post?lang=en", "")
	if enPost.Code != 200 || !strings.Contains(enPost.Body.String(), "Outline") || !strings.Contains(enPost.Body.String(), "Engineering") {
		t.Fatalf("en post missing overridden TOC or taxonomy label (status=%d)", enPost.Code)
	}

	// Japanese via ?lang=ja switches UI and tagline natively.
	jaHome := request(s, "GET", "/?lang=ja", "")
	jaBody := jaHome.Body.String()
	for _, want := range []string{`<html lang="ja"`, "コードと日常のメモ。", "アーカイブ", "並び替え", "固定・優先度順"} {
		if !strings.Contains(jaBody, want) {
			t.Fatalf("ja home missing %q", want)
		}
	}

	// Admin GET /api/v1/admin/site-layout returns defaults, ui_catalog, taxonomies, and pre-populated hero_links.
	adminReq := httptest.NewRequest("GET", s.cfg.PublicURL+"/api/v1/admin/site-layout", nil)
	adminReq.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
	adminW := httptest.NewRecorder()
	s.ServeHTTP(adminW, adminReq)
	if adminW.Code != 200 {
		t.Fatalf("admin site-layout status = %d", adminW.Code)
	}
	adminJSON := adminW.Body.String()
	for _, want := range []string{`"defaults"`, `"ui_catalog"`, `"taxonomies"`, `"common_labels"`, `"languages"`, `"hero_links"`, `"icon":"search"`} {
		if !strings.Contains(adminJSON, want) {
			t.Fatalf("admin site-layout JSON missing %s", want)
		}
	}

	// Disabling hero_links_enabled hides .masthead-links cleanly.
	disabled := false
	savedLayout.HeroLinksEnabled = &disabled
	if _, err := db.SetSiteLayout(t.Context(), "owner", savedLayout.Revision, savedLayout, store.ID()); err != nil {
		t.Fatal(err)
	}
	hiddenHome := request(s, "GET", "/", "")
	if strings.Contains(hiddenHome.Body.String(), `class="masthead-links"`) {
		t.Fatal("hero links rendered even when hero_links_enabled=false")
	}
}
