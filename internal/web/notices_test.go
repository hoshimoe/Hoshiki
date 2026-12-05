package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

func TestSiteNoticesRenderBannerHeroFullscreenAndLinks(t *testing.T) {
	s, db, _ := fixture(t)
	ctx := t.Context()
	repo, err := notices.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Site-wide banner with CJK bare URL + Markdown relative link + CTA.
	banner, err := repo.Create(ctx, "owner", notices.Input{
		Title:       "站點升級",
		Body:        "詳見https://status.example.test/upgrade，並閱讀[隱私說明](/privacy)。",
		Kind:        notices.KindBanner,
		Tone:        notices.ToneAccent,
		Scope:       notices.ScopeAll,
		ActionLabel: "外部文件",
		ActionURL:   "https://docs.example.test/changelog",
		Dismissible: true,
		Enabled:     true,
		SortOrder:   1,
	}, "notice-banner-1")
	if err != nil {
		t.Fatal(err)
	}

	// 2. Home-only hero notice with Markdown link + XSS payload stripped.
	hero, err := repo.Create(ctx, "owner", notices.Input{
		Title:       "歡迎來到新版首頁",
		Body:        "請見[關於我們](/about)或[危險](javascript:alert(1))<script>alert(1)</script>",
		Kind:        notices.KindHero,
		Tone:        notices.ToneInfo,
		Scope:       notices.ScopeHome,
		Dismissible: true,
		Enabled:     true,
		SortOrder:   2,
	}, "notice-hero-1")
	if err != nil {
		t.Fatal(err)
	}

	// 3. Fullscreen confirmation notice linking to /privacy (must not trap on /privacy).
	fs, err := repo.Create(ctx, "owner", notices.Input{
		Title:        "服務條款更新確認",
		Body:         "繼續瀏覽前請先參閱[隱私說明](/privacy)或外部條款https://terms.example.test/v2。",
		Kind:         notices.KindFullscreen,
		Tone:         notices.ToneWarning,
		Scope:        notices.ScopeAll,
		ActionLabel:  "閱讀隱私說明",
		ActionURL:    "/privacy",
		ConfirmLabel: "我已閱讀並同意",
		Dismissible:  false,
		Enabled:      true,
		SortOrder:    3,
	}, "notice-fullscreen-1")
	if err != nil {
		t.Fatal(err)
	}

	// 4. Future scheduled and disabled notices must not appear.
	future := time.Now().UTC().Add(time.Hour)
	if _, err := repo.Create(ctx, "owner", notices.Input{
		Title:   "未來排程公告",
		Body:    "尚未生效",
		Kind:    notices.KindBanner,
		Enabled: true,
		StartAt: &future,
	}, "notice-future-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, "owner", notices.Input{
		Title:   "停用公告",
		Body:    "不應顯示",
		Kind:    notices.KindHero,
		Enabled: false,
	}, "notice-disabled-1"); err != nil {
		t.Fatal(err)
	}

	// Homepage renders all 3 active modes + links + assets, and omits scheduled/disabled/XSS.
	home := request(s, "GET", "/", "")
	if home.Code != http.StatusOK {
		t.Fatalf("GET / = %d", home.Code)
	}
	body := home.Body.String()
	for _, want := range []string{
		`/assets/notices.css`,
		`/assets/notices.js`,
		`data-notice-id="` + banner.ID + `"`,
		`data-notice-kind="banner"`,
		`href="https://status.example.test/upgrade"`,
		`noopener`,
		`noreferrer`,
		`href="/privacy"`,
		`href="https://docs.example.test/changelog"`,
		`data-notice-id="` + hero.ID + `"`,
		`data-notice-kind="hero"`,
		`href="/about"`,
		`data-notice-id="` + fs.ID + `"`,
		`data-notice-kind="fullscreen"`,
		`data-notice-dismissible="false"`,
		`href="https://terms.example.test/v2"`,
		`我已閱讀並同意`,
		`<noscript>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET / missing %q", want)
		}
	}
	for _, forbid := range []string{"未來排程公告", "停用公告", "javascript:alert", "<script>alert(1)"} {
		if strings.Contains(body, forbid) {
			t.Errorf("GET / unexpectedly contains %q", forbid)
		}
	}

	// Enabling open_external_new_tab adds target="_blank" to external notice links.
	openNewTab := true
	if _, err := db.SetReadingPolicy(ctx, "owner", store.ReadingPolicyPatch{OpenExternalNewTab: &openNewTab}, "notice-ext-tab-1", 7); err != nil {
		t.Fatal(err)
	}
	if extHome := request(s, "GET", "/", ""); !strings.Contains(extHome.Body.String(), `target="_blank"`) {
		t.Error("GET / with open_external_new_tab=true missing target=\"_blank\" on external notice links")
	}

	// Visiting /privacy shows site-wide banner, omits home-only hero, and auto-exempts the
	// fullscreen modal that links directly to /privacy so visitors can read /privacy freely.
	privacy := request(s, "GET", "/privacy", "")
	if privacy.Code != http.StatusOK {
		t.Fatalf("GET /privacy = %d", privacy.Code)
	}
	pBody := privacy.Body.String()
	if !strings.Contains(pBody, `data-notice-id="`+banner.ID+`"`) {
		t.Error("GET /privacy missing site-wide banner")
	}
	if strings.Contains(pBody, `data-notice-id="`+hero.ID+`"`) {
		t.Error("GET /privacy unexpectedly rendered home-only hero notice")
	}
	if strings.Contains(pBody, `data-notice-id="`+fs.ID+`"`) {
		t.Error("GET /privacy should exempt fullscreen notice linking to /privacy")
	}

	// Visiting /account (not linked by fullscreen notice) shows banner AND fullscreen modal.
	account := request(s, "GET", "/account", "")
	if account.Code != http.StatusOK {
		t.Fatalf("GET /account = %d", account.Code)
	}
	if !strings.Contains(account.Body.String(), `data-notice-id="`+fs.ID+`"`) {
		t.Error("GET /account missing site-wide fullscreen notice")
	}
}

func TestNoticesModuleOperationsAuthorizationPreviewAndDisable(t *testing.T) {
	site := newAdminSite(t)

	// Anonymous and non-settings users cannot list or create notices.
	for _, session := range []string{"", "reader", "moderator", "linker"} {
		w := site.get(session, "/api/v1/modules/notices/operations/list?input=%7B%7D")
		if w.Code == http.StatusOK {
			t.Fatalf("%s accessed notices list", session)
		}
	}

	// Owner creates a notice via module command API.
	w := site.send(t, "owner", http.MethodPost, "/api/v1/modules/notices/operations/create", map[string]any{
		"input": map[string]any{
			"title":   "API 建立公告",
			"body":    "請見[首頁](/)與https://example.test/api。",
			"kind":    "banner",
			"tone":    "info",
			"scope":   "paths",
			"paths":   []string{"/archives"},
			"enabled": true,
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create notice via module API: %d %s", w.Code, w.Body.String())
	}

	// Preview query renders links safely.
	previewInput, _ := json.Marshal(map[string]any{
		"title": "預覽標題",
		"body":  "詳見https://example.test/preview，或[隱私](/privacy)",
		"kind":  "hero",
		"tone":  "accent",
	})
	pw := site.get("owner", "/api/v1/modules/notices/operations/preview?input="+url.QueryEscape(string(previewInput)))
	if pw.Code != http.StatusOK || !strings.Contains(pw.Body.String(), `https://example.test/preview`) || !strings.Contains(pw.Body.String(), `/privacy`) {
		t.Fatalf("preview query failed: %d %s", pw.Code, pw.Body.String())
	}

	// Path-scoped notice appears on /archives/ and not on /.
	if arch := request(site.s, "GET", "/archives/", ""); !strings.Contains(arch.Body.String(), "API 建立公告") {
		t.Fatalf("path-scoped notice missing on /archives/")
	}
	if home := request(site.s, "GET", "/", ""); strings.Contains(home.Body.String(), "API 建立公告") {
		t.Fatalf("path-scoped notice leaked to /")
	}

	// Private export/import preserves notices while public export omits modules.
	priv, err := site.db.ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	hasNoticesSnapshot := false
	for _, m := range priv.Modules {
		if m.Definition.ID == notices.ModuleID && len(m.Records) == 1 && len(m.Events) == 1 {
			hasNoticesSnapshot = true
		}
	}
	if !hasNoticesSnapshot {
		t.Fatalf("private snapshot missing notices module records/events: %+v", priv.Modules)
	}
	pub, err := site.db.ExportSnapshot(t.Context(), true)
	if err != nil || len(pub.Modules) != 0 {
		t.Fatalf("public snapshot leaked module data: %d %v", len(pub.Modules), err)
	}

	target, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if err := target.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := target.ImportSnapshot(t.Context(), priv); err != nil {
		t.Fatalf("import notices snapshot: %v", err)
	}
	restoredRepo, err := notices.Open(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	restored, total, err := restoredRepo.List(t.Context(), 1, 10, "")
	if err != nil || total != 1 || restored[0].Title != "API 建立公告" {
		t.Fatalf("restored notices mismatch: total=%d items=%+v err=%v", total, restored, err)
	}

	// Disabling notices via explicit manifests hides both public banners and admin section.
	onlyFriends := []modules.Manifest{modules.Builtins()[0].Manifest}
	disabledServer, err := NewContextWithModules(t.Context(), site.s.cfg, site.db, site.s.auth, onlyFriends, false)
	if err != nil {
		t.Fatal(err)
	}
	if arch := request(disabledServer, "GET", "/archives/", ""); strings.Contains(arch.Body.String(), "API 建立公告") {
		t.Fatal("disabled notices module still rendered public notice")
	}
	if _, ok := disabledServer.adminContributions[notices.ModuleID]; ok {
		t.Fatal("disabled notices module kept admin contribution")
	}
}
