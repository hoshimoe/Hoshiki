package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/modules/circle"
)

func TestCircleEndToEndFourStatesProxyRobotsPrivacyAndAdmin(t *testing.T) {
	site := newAdminSite(t)
	site.s.circleAllowLoopback = true
	t.Cleanup(site.s.StopBackground)

	// Seed a public /links page to verify the Circle entry CTA button.
	site.seed(t, "owner", store.EntryInput{Kind: "page", Slug: "links", Title: "友人帳", PageTemplate: "builtin-friends"}, "published")

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		outReq.Header = r.Header.Clone()
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	nowRFC := time.Now().UTC().Format(time.RFC1123Z)

	// 1) Explicit RSS friend (via friend rss_url).
	siteExplicit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
		case "/custom-feed.xml":
			_, _ = io.WriteString(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Explicit Blog</title><item><title>Explicit Post Title</title><link>https://explicit.example.org/p1</link><description><![CDATA[<script>evil()</script><p>Clean excerpt from explicit feed</p>]]></description><pubDate>`+nowRFC+`</pubDate></item></channel></rss>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer siteExplicit.Close()

	// 2) Auto-guessed friend (no rss_url configured -> discovers /rss.xml -> transitions to fetchable).
	siteGuess := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/":
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Guess Blog</title></head><body>Hi</body></html>`)
		case "/rss.xml":
			_, _ = io.WriteString(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Guessed Blog</title><item><title>Auto Discovered Article</title><link>https://guess.example.org/post-2</link><description>Found via common path</description><pubDate>`+nowRFC+`</pubDate></item></channel></rss>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer siteGuess.Close()

	// 3) Explicitly disabled by robots.txt (Hoshiki-Bot: disallow).
	siteBlocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = io.WriteString(w, "User-agent: HoshikiBot\nHoshiki-Bot: disallow\n")
			return
		}
		_, _ = io.WriteString(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Secret</title><item><title>Must Never Appear</title><link>https://blocked.example.org/secret</link><pubDate>`+nowRFC+`</pubDate></item></channel></rss>`)
	}))
	defer siteBlocked.Close()

	// 4) No RSS anywhere -> remains auto_guess.
	siteNoFeed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Static Site</title></head><body>No feed</body></html>`)
			return
		}
		http.NotFound(w, r)
	}))
	defer siteNoFeed.Close()

	// Seed 4 visible friends.
	mustFriend := func(name, siteURL, rssURL string) store.Friend {
		f, err := site.db.CreateFriend(t.Context(), site.members["owner"], store.FriendInput{
			Name: name, URL: siteURL, Category: "friend", RSSURL: rssURL, Visible: true,
		}, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	fExplicit := mustFriend("Explicit Friend", siteExplicit.URL, siteExplicit.URL+"/custom-feed.xml")
	_ = mustFriend("Guess Friend", siteGuess.URL, "")
	_ = mustFriend("Blocked Friend", siteBlocked.URL, siteBlocked.URL+"/feed.xml")
	_ = mustFriend("NoFeed Friend", siteNoFeed.URL, "")

	// Configure circle settings with proxy.
	cfgBody := map[string]any{
		"revision":              0,
		"enabled":               true,
		"scheduler_enabled":     true,
		"respect_robots":        true,
		"allow_auto_guess":      true,
		"bot_name":              "HoshikiBot",
		"sync_interval_minutes": 60,
		"max_items_per_friend":  5,
		"max_total_items":       200,
		"max_item_age_days":     180,
		"concurrency":           2,
		"excluded_categories":   []string{"tobec"},
		"proxy_url":             proxySrv.URL,
		"proxy_fallback_direct": false,
		"timeout_seconds":       10,
		"max_redirects":         5,
		"page_title":            "朋友圈",
		"page_subtitle":         "匯聚友人帳最新動態，由伺服器定時聚合以保護訪客隱私",
		"show_bot_protocol":     true,
	}
	w := site.request("owner", http.MethodPut, "/api/v1/admin/circle-settings", cfgBody)
	if w.Code != http.StatusOK {
		t.Fatalf("save circle settings failed: %d %s", w.Code, w.Body.String())
	}

	// Linker cannot access settings or test-source, but CAN access sources & sync.
	if w = site.request("linker", http.MethodGet, "/api/v1/admin/circle-settings", nil); w.Code != http.StatusForbidden {
		t.Fatalf("linker should not read circle-settings: %d", w.Code)
	}
	if w = site.request("linker", http.MethodGet, "/api/v1/admin/circle/sources", nil); w.Code != http.StatusOK {
		t.Fatalf("linker should read circle sources: %d %s", w.Code, w.Body.String())
	}

	// Owner dry-runs test-source through proxy.
	w = site.request("owner", http.MethodPost, "/api/v1/admin/circle-settings/test-source", map[string]any{
		"url": siteGuess.URL,
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Auto Discovered Article") || strings.Contains(w.Body.String(), proxySrv.URL) {
		t.Fatalf("test-source unexpected response: %d %s", w.Code, w.Body.String())
	}

	// Trigger async full sync as linker and wait until done.
	w = site.request("linker", http.MethodPost, "/api/v1/admin/circle/sync", map[string]any{})
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 from sync trigger, got %d %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		stResp := site.request("linker", http.MethodGet, "/api/v1/admin/circle/status", nil)
		if stResp.Code != http.StatusOK {
			t.Fatalf("status failed: %d %s", stResp.Code, stResp.Body.String())
		}
		var st circleSyncStatus
		if err := json.Unmarshal(stResp.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if !st.Running && !st.FinishedAt.IsZero() {
			if st.TotalSources != 4 || st.Succeeded != 2 || st.Disabled != 1 || st.Failed != 1 || st.ItemsTotal != 2 {
				t.Fatalf("unexpected sync summary: %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sync timed out: %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if proxyHits.Load() < 5 {
		t.Fatalf("expected proxy to be used for crawling, hits=%d", proxyHits.Load())
	}

	// Verify 4-state counts in admin sources endpoint.
	w = site.request("linker", http.MethodGet, "/api/v1/admin/circle/sources", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("sources list failed: %d", w.Code)
	}
	var srcList circle.SourceListResult
	if err := json.Unmarshal(w.Body.Bytes(), &srcList); err != nil {
		t.Fatal(err)
	}
	if srcList.Counts.All != 4 || srcList.Counts.ExplicitRSS != 1 || srcList.Counts.Fetchable != 1 || srcList.Counts.Disabled != 1 || srcList.Counts.AutoGuess != 1 {
		t.Fatalf("expected exact 1/1/1/1 across 4 states, got %+v", srcList.Counts)
	}

	// Verify public /circle & /news pages + privacy & zero proxy leak.
	for _, pubPath := range []string{"/circle", "/news"} {
		pw := site.get("", pubPath)
		if pw.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", pubPath, pw.Code)
		}
		html := pw.Body.String()
		for _, want := range []string{"Explicit Post Title", "Auto Discovered Article", "Clean excerpt from explicit feed", "HoshikiBot/1.0", "id=\"hoshiki-bot\""} {
			if !strings.Contains(html, want) {
				t.Errorf("%s missing %q", pubPath, want)
			}
		}
		for _, forbid := range []string{"Must Never Appear", "evil()", proxySrv.URL} {
			if strings.Contains(html, forbid) {
				t.Errorf("%s must not contain %q", pubPath, forbid)
			}
		}
	}

	// Verify /links renders the Circle shortcut button.
	lw := site.get("", "/links")
	if lw.Code != http.StatusOK || !strings.Contains(lw.Body.String(), `href="/circle"`) {
		t.Fatalf("/links should include Circle link: %d", lw.Code)
	}

	// Verify public JSON endpoints never leak proxy_url.
	cfgW := site.get("", "/api/v1/circle/config")
	if cfgW.Code != http.StatusOK || strings.Contains(cfgW.Body.String(), proxySrv.URL) || strings.Contains(cfgW.Body.String(), "proxy_url") {
		t.Fatalf("public config leaked proxy or failed: %d %s", cfgW.Code, cfgW.Body.String())
	}
	apiW := site.get("", "/api/v1/circle")
	if apiW.Code != http.StatusOK || !strings.Contains(apiW.Body.String(), "Explicit Post Title") || strings.Contains(apiW.Body.String(), "Must Never Appear") || strings.Contains(apiW.Body.String(), proxySrv.URL) {
		t.Fatalf("public circle items unexpected: %d %s", apiW.Code, apiW.Body.String())
	}

	// Hide one item in admin -> disappears from public API, stays visible in admin list.
	itemsW := site.request("linker", http.MethodGet, "/api/v1/admin/circle/items", nil)
	var adminItems circle.ItemListResult
	if err := json.Unmarshal(itemsW.Body.Bytes(), &adminItems); err != nil || len(adminItems.Items) != 2 {
		t.Fatalf("admin items: %d %s", itemsW.Code, itemsW.Body.String())
	}
	firstItem := adminItems.Items[0]
	w = site.request("linker", http.MethodPut, "/api/v1/admin/circle/items/"+firstItem.ID, map[string]any{
		"revision": firstItem.Revision,
		"hidden":   true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("hide item failed: %d %s", w.Code, w.Body.String())
	}
	apiAfterHide := site.get("", "/api/v1/circle")
	if strings.Contains(apiAfterHide.Body.String(), firstItem.Title) {
		t.Fatalf("hidden item should not appear publicly: %s", apiAfterHide.Body.String())
	}

	// Admin disables explicit friend manually -> cached items cleared immediately!
	w = site.request("linker", http.MethodPut, "/api/v1/admin/circle/sources/"+fExplicit.ID, map[string]any{
		"policy_mode":      circle.StateDisabled,
		"override_rss_url": "",
		"admin_note":       "temporarily paused",
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"disabled"`) {
		t.Fatalf("disable source failed: %d %s", w.Code, w.Body.String())
	}
	apiAfterDisable := site.get("", "/api/v1/circle")
	if strings.Contains(apiAfterDisable.Body.String(), "Explicit Post Title") {
		t.Fatalf("disabled source items must be cleared: %s", apiAfterDisable.Body.String())
	}

	// Global disable toggle shuts off public API (403) and shows paused screen on /circle.
	var curCfg circle.Config
	_ = json.Unmarshal(site.request("owner", http.MethodGet, "/api/v1/admin/circle-settings", nil).Body.Bytes(), &curCfg)
	curCfg.Enabled = false
	disablePayload := struct {
		Revision int64 `json:"revision"`
		circle.ConfigInput
	}{Revision: curCfg.Revision, ConfigInput: curCfg.ConfigInput}
	if w = site.request("owner", http.MethodPut, "/api/v1/admin/circle-settings", disablePayload); w.Code != http.StatusOK {
		t.Fatalf("global disable failed: %d %s", w.Code, w.Body.String())
	}
	if w = site.get("", "/api/v1/circle"); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on public API when globally disabled, got %d %s", w.Code, w.Body.String())
	}
	disabledPage := site.get("", "/circle")
	if disabledPage.Code != http.StatusOK || !strings.Contains(disabledPage.Body.String(), "朋友圈暫停開放") || strings.Contains(disabledPage.Body.String(), "Auto Discovered Article") {
		t.Fatalf("disabled /circle page unexpected: %d", disabledPage.Code)
	}
}

func TestCircleDisabledModuleUnmountsRoutes(t *testing.T) {
	base, db, _ := fixture(t)
	var manifests []modules.Manifest
	for _, reg := range modules.Builtins() {
		if reg.Manifest.ID != circle.ModuleID {
			manifests = append(manifests, reg.Manifest)
		}
	}
	s, err := NewContextWithModules(t.Context(), base.cfg, db, base.auth, manifests, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/circle", "/news", "/api/v1/circle", "/api/v1/circle/config"} {
		r := httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+p, nil)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("disabled circle route %s returned %d, want 404", p, w.Code)
		}
	}
}
