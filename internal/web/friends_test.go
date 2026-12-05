package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func adminJSONRequest(t *testing.T, s *Server, method, path string, input any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, s.cfg.PublicURL+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", s.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", "fixture-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestFriendHTTPManagementAndPublicProjection(t *testing.T) {
	s, _ := adminUploadFixture(t)
	if response := request(s, "GET", "/api/v1/admin/links", ""); response.Code != 401 {
		t.Fatal("anonymous management exposed", response.Code)
	}
	in := store.FriendInput{Name: "Friend", URL: "https://example.test/", Category: "Personal", AvatarURL: "https://example.test/avatar.png", Description: "Configured preview", Visible: true}
	response := adminJSONRequest(t, s, "POST", "/api/v1/admin/links", in)
	if response.Code != 201 {
		t.Fatal(response.Code, response.Body.String())
	}
	var friend store.Friend
	if err := json.Unmarshal(response.Body.Bytes(), &friend); err != nil {
		t.Fatal(err)
	}
	hidden := in
	hidden.Name, hidden.Visible, hidden.Category = "Hidden friend", false, "Secret category"
	if response = adminJSONRequest(t, s, "POST", "/api/v1/admin/links", hidden); response.Code != 201 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = request(s, "GET", "/api/v1/links", "")
	if response.Code != 200 || strings.Contains(response.Body.String(), "Hidden friend") || strings.Contains(response.Body.String(), "Secret category") || strings.Contains(response.Body.String(), "legacy_") || strings.Contains(response.Body.String(), "revision") {
		t.Fatal("public projection leaked private information", response.Code, response.Body.String())
	}
	var list struct {
		Items []publicFriend `json:"items"`
		Total int            `json:"total"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0].AvatarURL != in.AvatarURL {
		t.Fatal(list, err)
	}
	in.Name, in.Visible = "Renamed", false
	update := struct {
		store.FriendInput
		Revision int64 `json:"revision"`
	}{in, friend.Revision}
	response = adminJSONRequest(t, s, "PUT", "/api/v1/admin/links/"+friend.ID, update)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if stale := adminJSONRequest(t, s, "PUT", "/api/v1/admin/links/"+friend.ID, update); stale.Code != 409 {
		t.Fatal("stale update succeeded", stale.Code)
	}
	response = request(s, "GET", "/api/v1/links", "")
	if strings.Contains(response.Body.String(), "Renamed") || !strings.Contains(response.Body.String(), `"total":0`) {
		t.Fatal("hidden update remained public", response.Body.String())
	}
	response = adminJSONRequest(t, s, "DELETE", "/api/v1/admin/links/"+friend.ID, map[string]int64{"revision": friend.Revision + 1})
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestFriendCardTemplatesAPIRenderAndValidation(t *testing.T) {
	s, _ := adminUploadFixture(t)
	linksPage := store.EntryInput{Kind: "page", Slug: "links", Title: "友人帳", Format: "markdown", Body: "歡迎交換友鏈。"}
	created := adminJSONRequest(t, s, "POST", "/api/v1/admin/entries", linksPage)
	if created.Code != 200 {
		t.Fatal(created.Code, created.Body.String())
	}
	var entry store.Entry
	if err := json.Unmarshal(created.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if pub := adminJSONRequest(t, s, "POST", "/api/v1/admin/entries/"+entry.ID+"/publish", map[string]int64{"revision": entry.Revision}); pub.Code != 200 {
		t.Fatal(pub.Code, pub.Body.String())
	}

	bad := store.FriendInput{Name: "Bad", URL: "https://bad.example/", CardTemplate: "evil", Visible: true}
	if res := adminJSONRequest(t, s, "POST", "/api/v1/admin/links", bad); res.Code != 422 {
		t.Fatalf("expected 422 for invalid card_template, got %d: %s", res.Code, res.Body.String())
	}

	samples := []store.FriendInput{
		{Name: "Hoshivel", URL: "https://www.hoshivel.com/", Category: "pin", Description: "Star sail", CardTemplate: "hoshivel", Visible: true, SortOrder: 1},
		{Name: "碎界", URL: "https://sr.hoshivel.com/", Category: "pin", Description: "Realms", CardTemplate: "shattered-realms", Visible: true, SortOrder: 2},
		{Name: "Star Friend", URL: "https://star.example/", Category: "friend", AvatarURL: "https://star.example/a.png", CardTemplate: "celestial-star", Visible: true, SortOrder: 3},
		{Name: "Aurora Friend", URL: "https://aurora.example/", Category: "friend", AvatarURL: "https://aurora.example/a.png", CardTemplate: "aurora-prism", Visible: true, SortOrder: 4},
	}
	var srID string
	for _, sample := range samples {
		res := adminJSONRequest(t, s, "POST", "/api/v1/admin/links", sample)
		if res.Code != 201 {
			t.Fatalf("create %s: %d %s", sample.Name, res.Code, res.Body.String())
		}
		var saved store.Friend
		if err := json.Unmarshal(res.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		if sample.CardTemplate == "shattered-realms" {
			srID = saved.ID
		}
	}

	apiRes := request(s, "GET", "/api/v1/links", "")
	if apiRes.Code != 200 || !strings.Contains(apiRes.Body.String(), `"card_template":"hoshivel"`) {
		t.Fatalf("public links JSON missing card_template: %d %s", apiRes.Code, apiRes.Body.String())
	}

	htmlRes := request(s, "GET", "/links", "")
	if htmlRes.Code != 200 {
		t.Fatalf("/links returned %d", htmlRes.Code)
	}
	html := htmlRes.Body.String()
	for _, want := range []string{
		`friend-card--special friend-card--hoshivel`,
		`friend-mark--hoshivel`,
		`friend-card--special friend-card--shattered-realms`,
		`friend-mark--sr`,
		`id="sr-mark-` + srID + `"`,
		`url(#sr-mark-` + srID + `)`,
		`friend-card--special friend-card--celestial-star`,
		`friend-orbit-ring`,
		`friend-card--special friend-card--aurora-prism`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("/links HTML missing %q", want)
		}
	}
	if strings.Contains(html, `fill="#080b15"`) || strings.Contains(html, `fill="#06070b"`) {
		t.Fatal("rendered friend SVG still has opaque dark <rect> background")
	}
}
