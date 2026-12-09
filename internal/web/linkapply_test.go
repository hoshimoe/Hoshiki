package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/modules/linkapply"
)

func (a *adminSite) request(session, method, path string, body any) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, a.s.cfg.PublicURL+path, reader)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Origin", a.s.cfg.PublicURL)
		r.Header.Set("X-CSRF-Token", "fixture-csrf")
		r.Header.Set("Idempotency-Key", "test-key-"+store.ID())
	}
	switch session {
	case "":
	case "owner":
		r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
	default:
		r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: session})
	}
	w := httptest.NewRecorder()
	a.s.ServeHTTP(w, r)
	return w
}

func TestLinkApplyEndToEndWithProxyAndAdminWorkflow(t *testing.T) {
	site := newAdminSite(t)
	site.s.linkApplyAllowLoopback = true

	// Seed a public /links page so we can verify the top-layer modal CTA.
	site.seed(t, "owner", store.EntryInput{Kind: "page", Slug: "links", Title: "友人帳", PageTemplate: "builtin-friends"}, "published")

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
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

	targetBlog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/links-ok":
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Alice Links</title></head><body><a href="https://blog.hoshiki.moe/">Hoshi</a></body></html>`)
		case "/links-missing":
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>No Backlink</title></head><body><a href="https://somewhere.else/">Other</a></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer targetBlog.Close()

	// 1. Owner configures required targets & local HTTP proxy.
	cfgPayload := map[string]any{
		"revision":               0,
		"enabled":                true,
		"auto_approve":           true,
		"record_failed_attempts": true,
		"required_targets":       []string{"https://blog.hoshiki.moe", "https://hoshiki.moe"},
		"match_mode":             "host",
		"same_domain_mode":       "registrable",
		"reject_nofollow":        false,
		"default_category":       "friend",
		"default_visible":        true,
		"default_sort_order":     100,
		"append_from_param":      true,
		"site_name":              "Hoshiki",
		"site_url":               "https://blog.hoshiki.moe",
		"site_avatar":            "https://data.woo.moe/image/ico/bc76d4dcdaed6626f23a498f.jpg",
		"site_description":       "清夜澄明，以筆觀星",
		"guidelines":             "請先加入本站連結後申請",
		"proxy_url":              proxySrv.URL,
		"proxy_fallback_direct":  false,
		"timeout_seconds":        10,
		"max_redirects":          5,
		"cooldown_minutes":       0,
	}
	w := site.request("owner", http.MethodPut, "/api/v1/admin/link-apply-settings", cfgPayload)
	if w.Code != http.StatusOK {
		t.Fatalf("save linkapply settings failed: %d %s", w.Code, w.Body.String())
	}

	// Linker cannot access settings or test-fetch.
	if w = site.request("linker", http.MethodGet, "/api/v1/admin/link-apply-settings", nil); w.Code != http.StatusForbidden {
		t.Fatalf("linker unexpectedly read linkapply settings: %d", w.Code)
	}
	if w = site.request("linker", http.MethodPost, "/api/v1/admin/link-apply-settings/test-fetch", map[string]any{"url": targetBlog.URL + "/links-ok"}); w.Code != http.StatusForbidden {
		t.Fatalf("linker unexpectedly ran test-fetch: %d", w.Code)
	}

	// 2. Public config endpoint MUST NOT leak proxy_url.
	w = site.get("", "/api/v1/link-apply/config")
	if w.Code != http.StatusOK {
		t.Fatalf("public config status %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "proxy_url") || strings.Contains(w.Body.String(), proxySrv.URL) {
		t.Fatalf("public config leaked proxy_url: %s", w.Body.String())
	}

	// 3. Standalone /links/apply page & /links top-layer modal button render cleanly.
	w = site.get("", "/links/apply")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-link-apply-form") || !strings.Contains(w.Body.String(), "https://blog.hoshiki.moe") {
		t.Fatalf("GET /links/apply failed: %d", w.Code)
	}
	w = site.get("", "/links")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-link-apply-open") || !strings.Contains(w.Body.String(), `id="link-apply-dialog"`) {
		t.Fatalf("GET /links missing modal trigger/dialog: %d", w.Code)
	}

	// 4. Admin test-fetch runs through the proxy and succeeds.
	w = site.request("owner", http.MethodPost, "/api/v1/admin/link-apply-settings/test-fetch", map[string]any{
		"url": targetBlog.URL + "/links-ok",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("test-fetch failed: %d %s", w.Code, w.Body.String())
	}
	var testReport linkapply.CheckReport
	if err := json.Unmarshal(w.Body.Bytes(), &testReport); err != nil || !testReport.Verified || !testReport.ViaProxy {
		t.Fatalf("unexpected test-fetch report: %s", w.Body.String())
	}

	// 5. Public submission: honeypot rejected.
	w = site.request("", http.MethodPost, "/api/v1/link-apply", map[string]any{
		"name":       "Spam Bot",
		"url":        targetBlog.URL,
		"verify_url": targetBlog.URL + "/links-ok",
		"website":    "https://spam.example",
	})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("honeypot should reject with 422, got %d", w.Code)
	}

	// 6. Public submission: same-domain mismatch rejected.
	w = site.request("", http.MethodPost, "/api/v1/link-apply", map[string]any{
		"name":       "Mismatch Site",
		"url":        "https://alice.example.org",
		"verify_url": "https://bob.example.net/links",
	})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "same_domain_mismatch") {
		t.Fatalf("expected same_domain_mismatch 422, got %d %s", w.Code, w.Body.String())
	}

	// 7. Public submission: missing backlink -> 422 failed, recorded in admin.
	w = site.request("", http.MethodPost, "/api/v1/link-apply", map[string]any{
		"name":        "Alice Blog",
		"url":         targetBlog.URL,
		"verify_url":  targetBlog.URL + "/links-missing",
		"description": "A cozy blog",
	})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "link_not_found") {
		t.Fatalf("expected link_not_found 422, got %d %s", w.Code, w.Body.String())
	}
	// Public response must NOT leak via_proxy.
	if strings.Contains(w.Body.String(), "via_proxy") {
		t.Fatalf("public submission leaked via_proxy: %s", w.Body.String())
	}

	// 8. Public submission: valid backlink via proxy -> 201 auto_approved + added to /api/v1/links!
	w = site.request("", http.MethodPost, "/api/v1/link-apply", map[string]any{
		"name":          "Alice Blog",
		"url":           targetBlog.URL,
		"verify_url":    targetBlog.URL + "/links-ok",
		"description":   "A cozy blog",
		"avatar_url":    "https://example.com/alice.png",
		"contact_email": "alice@example.com",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 auto_approved, got %d %s", w.Code, w.Body.String())
	}
	var submitResp struct {
		OK            bool   `json:"ok"`
		Status        string `json:"status"`
		AutoApproved  bool   `json:"auto_approved"`
		ApplicationID string `json:"application_id"`
		FriendID      string `json:"friend_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &submitResp); err != nil || !submitResp.OK || !submitResp.AutoApproved || submitResp.Status != linkapply.StatusAutoApproved || submitResp.FriendID == "" {
		t.Fatalf("unexpected auto-approve response: %s", w.Body.String())
	}
	if proxyHits.Load() < 3 {
		t.Fatalf("expected requests to route through proxy, hits=%d", proxyHits.Load())
	}

	// Verify friend now appears publicly on /api/v1/links with ?from=...
	w = site.get("", "/api/v1/links")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Alice Blog") || !strings.Contains(w.Body.String(), "from=") {
		t.Fatalf("auto-approved friend missing from /api/v1/links: %d %s", w.Code, w.Body.String())
	}

	// 9. Duplicate submission for already-listed site returns 409.
	w = site.request("", http.MethodPost, "/api/v1/link-apply", map[string]any{
		"name":       "Alice Blog Again",
		"url":        targetBlog.URL,
		"verify_url": targetBlog.URL + "/links-ok",
	})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already_listed") {
		t.Fatalf("expected 409 already_listed, got %d %s", w.Code, w.Body.String())
	}

	// 10. Linker lists applications, sees both failed + auto_approved, rechecks, and revokes!
	w = site.request("linker", http.MethodGet, "/api/v1/admin/link-apply/applications", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("linker list applications failed: %d %s", w.Code, w.Body.String())
	}
	var listResp linkapply.ListResult
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || listResp.Total != 2 || listResp.Counts.AutoApproved != 1 || listResp.Counts.Failed != 1 {
		t.Fatalf("unexpected list result: %s", w.Body.String())
	}

	// Recheck the auto-approved application.
	w = site.request("linker", http.MethodPost, "/api/v1/admin/link-apply/applications/"+submitResp.ApplicationID+"/recheck", map[string]any{
		"revision": 1,
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"verified":true`) {
		t.Fatalf("recheck failed: %d %s", w.Code, w.Body.String())
	}

	// Revoke & remove friend from directory.
	w = site.request("linker", http.MethodPost, "/api/v1/admin/link-apply/applications/"+submitResp.ApplicationID+"/revoke", map[string]any{
		"revision":      2,
		"admin_note":    "revoked in test",
		"delete_friend": true,
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"friend_removed":true`) {
		t.Fatalf("revoke failed: %d %s", w.Code, w.Body.String())
	}

	// Confirm friend is gone from /api/v1/links.
	w = site.get("", "/api/v1/links")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Alice Blog") {
		t.Fatalf("revoked friend still visible on /api/v1/links: %s", w.Body.String())
	}
}

func TestLinkApplyDisabledModuleUnmountsRoutes(t *testing.T) {
	base, db, _ := fixture(t)
	var manifests []modules.Manifest
	for _, reg := range modules.Builtins() {
		if reg.Manifest.ID != linkapply.ModuleID {
			manifests = append(manifests, reg.Manifest)
		}
	}
	s, err := NewContextWithModules(t.Context(), base.cfg, db, base.auth, manifests, false)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/api/v1/link-apply/config", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled linkapply config returned %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, s.cfg.PublicURL+"/links/apply", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled /links/apply returned %d, want 404", w.Code)
	}
}
