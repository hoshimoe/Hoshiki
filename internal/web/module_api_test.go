package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
)

func moduleRequest(t *testing.T, a *adminSite, session, method, path string, body any, key, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, a.s.cfg.PublicURL+path, bytes.NewReader(raw))
	if session == "owner" {
		session = "synthetic-admin-session"
	}
	if session != "" {
		r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: session})
	}
	r.Header.Set("Origin", a.s.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Idempotency-Key", key)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.s.ServeHTTP(w, r)
	return w
}

func TestModuleHTTPGuardsCatalogAndPublicQuery(t *testing.T) {
	a := newAdminSite(t)
	w := a.get("", "/api/v1/modules/friends")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var catalog struct {
		Operations []struct{ Name string }
		Events     any
	}
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Operations) != 1 || catalog.Operations[0].Name != "summary" || catalog.Events != nil || strings.Contains(w.Body.String(), `"collections"`) {
		t.Fatal("catalog disclosed private surface", w.Body.String())
	}
	for _, session := range []string{"", "reader", "writer"} {
		w = moduleRequest(t, a, session, "POST", "/api/v1/modules/friends/operations/create", map[string]any{"input": store.FriendInput{Name: "Denied", URL: "https://example.invalid", Visible: true}}, "denied-create", "fixture-csrf")
		if session == "" && w.Code != 401 || session != "" && w.Code != 403 {
			t.Fatal(session, w.Code, w.Body.String())
		}
	}
	w = moduleRequest(t, a, "owner", "POST", "/api/v1/modules/friends/operations/create", map[string]any{"input": map[string]any{"name": "No CSRF", "url": "https://example.invalid"}}, "csrf-create", "wrong")
	if w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	w = moduleRequest(t, a, "owner", "POST", "/api/v1/modules/friends/operations/create", map[string]any{"input": store.FriendInput{Name: "Spoof", URL: "https://example.invalid"}, "principal": map[string]string{"member_id": "other"}}, "spoof-create", "fixture-csrf")
	if w.Code != 422 {
		t.Fatal("request-controlled principal accepted", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/v1/modules/friends/operations/summary?input={bad}", "/api/v1/modules/friends/operations/summary?input={}&input={}", "/api/v1/modules/friends/operations/summary?actor=owner"} {
		if w = a.get("", path); w.Code != 422 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	w = a.get("owner", "/api/v1/modules/friends/operations/create")
	if w.Code != 405 || w.Header().Get("Allow") != "POST" {
		t.Fatal("method boundary", w.Code, w.Header())
	}
	w = a.get("", "/api/v1/modules/friends/operations/summary")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("module response must not be publicly cached")
	}
}

func TestModuleHTTPLegacyRetryAndEventsAreOneTransaction(t *testing.T) {
	a := newAdminSite(t)
	input := store.FriendInput{Name: " Module friend ", URL: "https://example.invalid/feed", Visible: true}
	w := moduleRequest(t, a, "owner", "POST", "/api/v1/modules/friends/operations/create", map[string]any{"input": input}, "shared-create", "fixture-csrf")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct{ Result store.Friend }
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	w = moduleRequest(t, a, "owner", "POST", "/api/v1/admin/links", input, "shared-create", "fixture-csrf")
	var retried store.Friend
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &retried) != nil || retried.ID != created.Result.ID {
		t.Fatal("retry through legacy endpoint created another record", w.Code, w.Body.String())
	}
	if _, total, err := a.db.ListFriends(t.Context(), 1, 20, false); err != nil || total != 1 {
		t.Fatal(total, err)
	}
	w = a.get("owner", "/api/v1/modules/friends/events?after=0&limit=1")
	var page moduledata.EventPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Next != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	if page.Items[0].Topic != "friend.created" || page.Items[0].Actor != a.members["owner"] || strings.Contains(string(page.Items[0].Data), "Module friend") {
		t.Fatal("event identity or minimized payload", page)
	}
	for _, session := range []string{"", "reader", "writer"} {
		if w = a.get(session, "/api/v1/modules/friends/events"); w.Code == 200 {
			t.Fatal("private event disclosure", session)
		}
	}
	if w = a.get("owner", "/api/v1/modules/friends/events?after=-1"); w.Code != 422 {
		t.Fatal(w.Code)
	}
	update := map[string]any{"id": created.Result.ID, "revision": int64(0), "input": input}
	w = moduleRequest(t, a, "owner", "POST", "/api/v1/modules/friends/operations/update", map[string]any{"input": update}, "stale-update", "fixture-csrf")
	if w.Code != 409 {
		t.Fatal("CAS missing", w.Code, w.Body.String())
	}
	w = a.get("owner", "/api/v1/modules/friends/events?after=1")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal("failed mutation emitted an event", w.Body.String())
	}
	get := "/api/v1/modules/friends/operations/get?input=" + url.QueryEscape(`{"id":"`+created.Result.ID+`"}`)
	if w = a.get("owner", get); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	deleteInput := map[string]any{"id": created.Result.ID, "revision": int64(1)}
	w = moduleRequest(t, a, "owner", "POST", "/api/v1/modules/friends/operations/delete", map[string]any{"input": deleteInput}, "delete-once", "fixture-csrf")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = a.get("owner", "/api/v1/modules/friends/events?after=1")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].Topic != "friend.deleted" || page.Next != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestModulePublicReadOnlyOnlyAllowsDeclaredQueries(t *testing.T) {
	a := newAdminSite(t)
	r, err := NewPublicReadOnly(a.s.cfg, a.db, a.s.auth)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method, path string
		status       int
	}{{"GET", "/api/v1/modules/friends/operations/summary", 200}, {"GET", "/api/v1/modules/friends/operations/list", 503}, {"GET", "/api/v1/modules/friends/events", 503}, {"POST", "/api/v1/modules/friends/operations/create", 503}} {
		w := request(r, test.method, test.path, "")
		if w.Code != test.status {
			t.Fatal(test, w.Code, w.Body.String())
		}
	}
}
