package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

type typedNoticeOnlyStore struct {
	store.Repository
	store.NoticeRepository
	store.AccessRepository
}

type minimalCoreOnlyStore struct {
	store.Repository
}

func TestNoticesTypedRepositoryWithoutModuleDataProvider(t *testing.T) {
	base := newAdminSite(t)
	provider := typedNoticeOnlyStore{
		Repository:       base.db,
		NoticeRepository: base.db,
		AccessRepository: base.db,
	}
	if _, ok := any(provider).(moduledata.Provider); ok {
		t.Fatal("test accidentally exposes moduledata.Provider")
	}
	handler, err := New(base.s.cfg, provider, base.s.auth)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if handler.moduleRuntime != nil {
		t.Fatal("expected nil moduleRuntime for non-moduledata store")
	}
	if _, ok := handler.adminContributions[notices.ModuleID]; !ok {
		t.Fatal("expected notices admin contribution when store implements NoticeRepository")
	}
	site := &adminSite{s: handler, db: base.db, members: base.members}

	// Anonymous catalog exposes only public active operation.
	w := site.get("", "/api/v1/modules/notices")
	if w.Code != http.StatusOK {
		t.Fatalf("anon catalog: %d %s", w.Code, w.Body.String())
	}
	var catalog struct {
		ID         string `json:"id"`
		Operations []struct {
			Name string `json:"name"`
		} `json:"operations"`
		Events any `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.ID != notices.ModuleID || len(catalog.Operations) != 1 || catalog.Operations[0].Name != "active" || catalog.Events != nil {
		t.Fatalf("unexpected anon catalog: %+v", catalog)
	}

	// Authorization guards: anon -> 401, writer -> 403.
	if w = site.get("", "/api/v1/modules/notices/operations/list?input=%7B%7D"); w.Code != http.StatusUnauthorized {
		t.Fatalf("anon list: got %d, want 401", w.Code)
	}
	if w = site.get("writer", "/api/v1/modules/notices/operations/list?input=%7B%7D"); w.Code != http.StatusForbidden {
		t.Fatalf("writer list: got %d, want 403", w.Code)
	}

	// Events endpoint enforces auth first (401/403), then 503 unsupported for authorized admin.
	if w = site.get("", "/api/v1/modules/notices/events"); w.Code != http.StatusUnauthorized {
		t.Fatalf("anon events: got %d, want 401", w.Code)
	}
	if w = site.get("writer", "/api/v1/modules/notices/events"); w.Code != http.StatusForbidden {
		t.Fatalf("writer events: got %d, want 403", w.Code)
	}
	if w = site.get("owner", "/api/v1/modules/notices/events"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("owner events: got %d, want 503", w.Code)
	}

	// Owner creates a banner notice through the standard module command API.
	createPayload := map[string]any{
		"input": map[string]any{
			"title":       "系統維護公告",
			"body":        "詳見 [狀態頁](https://status.example.test)。",
			"kind":        "banner",
			"tone":        "warning",
			"scope":       "all",
			"dismissible": true,
			"enabled":     true,
			"sort_order":  1,
		},
	}
	w = site.send(t, "owner", http.MethodPost, "/api/v1/modules/notices/operations/create", createPayload)
	if w.Code != http.StatusOK {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var createdResp struct {
		Result store.Notice `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createdResp); err != nil || createdResp.Result.ID == "" {
		t.Fatalf("decode create: %s err=%v", w.Body.String(), err)
	}
	created := createdResp.Result

	// Public SSR page & public active API render the created notice.
	home := site.get("", "/")
	if home.Code != http.StatusOK || !strings.Contains(home.Body.String(), "系統維護公告") || !strings.Contains(home.Body.String(), `href="https://status.example.test"`) {
		t.Fatalf("SSR banner missing: %d", home.Code)
	}
	active := site.get("", "/api/v1/modules/notices/operations/active?input="+url.QueryEscape(`{"path":"/","is_home":true}`))
	if active.Code != http.StatusOK || !strings.Contains(active.Body.String(), created.ID) {
		t.Fatalf("public active API failed: %d %s", active.Code, active.Body.String())
	}
	if !handler.modulePublicReadRequest(newTestRequest(http.MethodGet, "/api/v1/modules/notices/operations/active")) {
		t.Fatal("modulePublicReadRequest must allow typed notices active query")
	}

	// Preview, list, get, update (with reprompt + stale 409), and delete.
	prev := site.get("owner", "/api/v1/modules/notices/operations/preview?input="+url.QueryEscape(`{"title":"預覽","body":"[連結](/privacy)","kind":"banner","tone":"info"}`))
	if prev.Code != http.StatusOK || !strings.Contains(prev.Body.String(), `href=\"/privacy\"`) {
		t.Fatalf("preview: %d %s", prev.Code, prev.Body.String())
	}
	listed := site.get("owner", "/api/v1/modules/notices/operations/list?input=%7B%7D")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), created.ID) {
		t.Fatalf("list: %d %s", listed.Code, listed.Body.String())
	}
	fetched := site.get("owner", "/api/v1/modules/notices/operations/get?input="+url.QueryEscape(`{"id":"`+created.ID+`"}`))
	if fetched.Code != http.StatusOK || !strings.Contains(fetched.Body.String(), "系統維護公告") {
		t.Fatalf("get: %d %s", fetched.Code, fetched.Body.String())
	}
	updatePayload := map[string]any{
		"input": map[string]any{
			"id":       created.ID,
			"revision": 1,
			"reprompt": true,
			"input": map[string]any{
				"title":       "服務已恢復",
				"body":        "正常運作中",
				"kind":        "banner",
				"tone":        "info",
				"scope":       "all",
				"dismissible": true,
				"enabled":     true,
				"sort_order":  1,
			},
		},
	}
	w = site.send(t, "owner", http.MethodPost, "/api/v1/modules/notices/operations/update", updatePayload)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ack_version":2`) {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	w = site.send(t, "owner", http.MethodPost, "/api/v1/modules/notices/operations/update", updatePayload)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale update: got %d, want 409", w.Code)
	}
	delPayload := map[string]any{"input": map[string]any{"id": created.ID, "revision": 2}}
	w = site.send(t, "owner", http.MethodPost, "/api/v1/modules/notices/operations/delete", delPayload)
	if w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if w = site.get("", "/"); strings.Contains(w.Body.String(), "服務已恢復") {
		t.Fatal("deleted notice still rendered on homepage")
	}
}

func TestNoticesAdminContributionHiddenWhenRepositoryUnsupported(t *testing.T) {
	s, db, _ := fixture(t)
	minimal := minimalCoreOnlyStore{Repository: db}
	handler, err := New(s.cfg, minimal, s.auth)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := handler.adminContributions[notices.ModuleID]; ok {
		t.Fatal("notices admin contribution should be omitted when store lacks NoticeRepository")
	}
	if w := request(handler, http.MethodGet, "/api/v1/modules/notices", ""); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unsupported notices catalog, got %d", w.Code)
	}
	if w := request(handler, http.MethodGet, "/", ""); w.Code != http.StatusOK {
		t.Fatalf("homepage should still render cleanly without notices: %d", w.Code)
	}
}

func newTestRequest(method, target string) *http.Request {
	req, _ := http.NewRequest(method, target, nil)
	return req
}
