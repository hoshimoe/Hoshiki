package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
)

// A second implementation proves that the HTTP layer is provider-independent.
type testIdentityService struct {
	Identity   *auth.Identity
	FreshError error
}

func (*testIdentityService) Enabled() bool                                   { return true }
func (*testIdentityService) Login(w http.ResponseWriter, r *http.Request)    { w.WriteHeader(204) }
func (*testIdentityService) Callback(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }
func (*testIdentityService) Logout(w http.ResponseWriter, r *http.Request)   { w.WriteHeader(204) }
func (s *testIdentityService) Current(r *http.Request, fresh bool) (*auth.Identity, error) {
	if fresh && s.FreshError != nil {
		return nil, s.FreshError
	}
	if s.Identity == nil {
		return nil, auth.ErrUnauthenticated
	}
	return s.Identity, nil
}
func (*testIdentityService) CheckCSRF(r *http.Request, identity *auth.Identity) error {
	if r.Header.Get("X-CSRF-Token") != "test-csrf" {
		return auth.ErrCSRF
	}
	return nil
}

func TestProviderIndependentIdentityAndHiddenAdmin(t *testing.T) {
	s, _, _ := fixture(t)
	service := &testIdentityService{}
	s.auth = service
	for _, identity := range []*auth.Identity{nil, {MemberID: "reader", Issuer: "custom:identity", Subject: "reader", IsAdmin: true}} {
		service.Identity = identity
		for _, path := range []string{"/admin", "/admin/", "/admin/anything", "/api/v1/admin/entries", "/api/v1/admin/unknown", "/index.php/admin"} {
			for _, method := range []string{"GET", "POST", "OPTIONS"} {
				w := request(s, method, path, "")
				want := 403
				if identity == nil {
					want = 303
					if strings.HasPrefix(path, "/api/") {
						want = 401
					}
				}
				if w.Code != want {
					t.Fatalf("protected admin %s %s = %d", method, path, w.Code)
				}
				if strings.Contains(w.Body.String(), "管理文章") {
					t.Fatal("admin HTML leaked")
				}
			}
		}
	}
	s.cfg.Admins = []config.Admin{{Issuer: "custom:identity", Subject: "owner"}}
	service.Identity = &auth.Identity{MemberID: "owner", Issuer: "custom:identity", Subject: "owner", IsAdmin: true, CSRFToken: "test-csrf"}
	if w := request(s, "GET", "/admin", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "id=\"editor\"") {
		t.Fatal("authorized admin unavailable", w.Code)
	}
	if w := request(s, "GET", "/api/v1/admin/themes", ""); w.Code != 200 {
		t.Fatal("authorized API unavailable", w.Code)
	}
	service.FreshError = auth.ErrUnavailable
	if w := request(s, "GET", "/admin", ""); w.Code != 503 {
		t.Fatal("admin upstream failure not reported", w.Code)
	}
	service.FreshError = auth.ErrUnauthenticated
	if w := request(s, "GET", "/admin", ""); w.Code != 303 {
		t.Fatal("revoked admin route was revealed", w.Code)
	}
	if w := request(s, "GET", "/login?return=/admin", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `id="hoshi-id-login"`) {
		t.Fatal("revoked admin cannot use the public sign-in page", w.Code)
	}
}

func TestPublicNavigationAndPrivacyCopy(t *testing.T) {
	s, db, _ := fixture(t)
	for _, theme := range []string{"paper", "midnight", "lumen"} {
		if err := db.SetTheme(t.Context(), "operator", theme, "test-theme-"+theme); err != nil {
			t.Fatal(err)
		}
		w := request(s, "GET", "/", "")
		if w.Code != 200 {
			t.Fatal(theme, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), `href="/admin"`) {
			t.Fatal("admin linked in public navigation", theme)
		}
		if !strings.Contains(w.Body.String(), "color-mode.js") {
			t.Fatal("color mode interface absent", theme)
		}
		w = request(s, "GET", "/privacy", "")
		for _, technical := range []string{"SQLite", "token", "OIDC", "資料庫", "Hoshi ID"} {
			if strings.Contains(w.Body.String(), technical) {
				t.Fatal("privacy exposes implementation detail", technical)
			}
		}
	}
}

func TestLoggedOutReturnsOnlyToPublicLocalPages(t *testing.T) {
	s, _, _ := fixture(t)
	for state, want := range map[string]string{
		"":                          "/",
		"/archives/hello#comments":  "/archives/hello#comments",
		"/settings":                 "/settings",
		"https://attacker.invalid/": "/",
		"//attacker.invalid/x":      "/",
		"/%2F%2Fattacker.invalid":   "/",
		"/login?return=/admin":      "/",
		"/auth/login":               "/",
		"/admin/entries":            "/",
		"/index.php/admin":          "/",
		"/api/v1/admin/entries":     "/",
		"/archives/x\\y":            "/",
	} {
		w := request(s, "GET", auth.LoggedOutPath+"?state="+url.QueryEscape(state), "")
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Fatalf("state %q: %d %q, want %q", state, w.Code, w.Header().Get("Location"), want)
		}
		if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("state %q: cacheable or referring landing", state)
		}
	}
}
