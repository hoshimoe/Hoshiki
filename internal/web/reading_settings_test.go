package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestReadingSettingsAuthorizationAndRetries(t *testing.T) {
	s, _, _ := fixture(t)
	if w := request(s, "GET", "/api/v1/admin/reading-settings", ""); w.Code != 401 {
		t.Fatal("anonymous reading settings exposed", w.Code)
	}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: "owner", Issuer: "test", Subject: "owner"}}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "owner"}}
	if w := request(s, "GET", "/api/v1/admin/reading-settings", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"home_page_size":7`) {
		t.Fatal(w.Code, w.Body.String())
	}
	put := func(body, key string, csrf bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "http://localhost:26820/api/v1/admin/reading-settings", strings.NewReader(body))
		r.Header.Set("Idempotency-Key", key)
		if csrf {
			r.Header.Set("X-CSRF-Token", "test-csrf")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := put(`{"home_page_size":8}`, store.ID(), false); w.Code != 403 {
		t.Fatal("CSRF omitted", w.Code)
	}
	key := store.ID()
	if w := put(`{"home_page_size":8}`, key, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := put(`{"home_page_size":8}`, key, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := put(`{"home_page_size":9}`, key, true); w.Code != 409 {
		t.Fatal("different payload retry", w.Code)
	}
	for _, body := range []string{`{"home_page_size":0}`, `{"home_page_size":31}`, `{"home_page_size":7.5}`} {
		if w := put(body, store.ID(), true); w.Code != 422 {
			t.Fatal("invalid setting accepted", w.Code, w.Body.String())
		}
	}
}
