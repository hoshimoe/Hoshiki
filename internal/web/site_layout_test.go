package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestSiteLayoutAndCategoryHTTPAuthorization(t *testing.T) {
	s, db, _ := fixture(t)
	if w := request(s, "GET", "/api/v1/admin/site-layout", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	identity := &testIdentityService{Identity: &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader", CSRFToken: "test-csrf"}}
	s.auth = identity
	if w := request(s, "GET", "/api/v1/admin/site-layout", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "reader"}}
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "http://localhost:26820"+path, strings.NewReader(string(raw)))
		r.Header.Set("X-CSRF-Token", "test-csrf")
		r.Header.Set("Idempotency-Key", store.ID())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	layout := store.DefaultSiteLayout()
	layout.HeaderTitle = "My site"
	layout.HeaderLinks = []store.SiteLayoutLink{}
	layout.FooterLinks = []store.SiteLayoutLink{}
	if w := call("PUT", "/api/v1/admin/site-layout", layout); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("PUT", "/api/v1/admin/site-layout", layout); w.Code != 409 {
		t.Fatal("stale revision accepted", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/v1/admin/categories", map[string]string{"name": "Development", "slug": "dev"}); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(s, "GET", "/api/v1/admin/categories", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Development") {
		t.Fatal(w.Code, w.Body.String())
	}
	private, err := db.CreateEntry(t.Context(), "reader", store.EntryInput{Kind: "page", Slug: "private-choice", Title: "Private choice", Visibility: "private"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "reader", private.ID, private.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	choices := request(s, "GET", "/api/v1/admin/page-options", "")
	var result struct {
		Items []struct {
			ID        string `json:"id"`
			Published bool   `json:"published"`
		} `json:"items"`
	}
	if choices.Code != 200 || json.Unmarshal(choices.Body.Bytes(), &result) != nil {
		t.Fatal(choices.Code, choices.Body.String())
	}
	found := false
	for _, item := range result.Items {
		if item.ID == private.ID {
			found = true
		}
		if item.ID == private.ID && item.Published {
			t.Fatal("private publication advertised as public")
		}
	}
	if !found {
		t.Fatal("private page missing from authenticated choices")
	}
}
