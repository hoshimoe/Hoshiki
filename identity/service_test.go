package identity_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/identity"
	"github.com/hoshimoe/hoshiki/storage"
)

// This adapter uses only public packages, as a provider in another module does.
type provider struct {
	current func(*http.Request, bool) (*identity.Identity, error)
	csrf    error
}

var _ identity.Service = (*provider)(nil)
var _ app.IdentityService = (*provider)(nil)
var _ *identity.Identity = (*app.Identity)(nil)

func (*provider) Enabled() bool { return true }
func (*provider) Login(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
func (*provider) Callback(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
func (*provider) Logout(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
func (p *provider) Current(r *http.Request, fresh bool) (*identity.Identity, error) {
	return p.current(r, fresh)
}
func (p *provider) CheckCSRF(*http.Request, *identity.Identity) error { return p.csrf }

func repository(t *testing.T) *storage.SQL {
	t.Helper()
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestPublicProviderErrorContract(t *testing.T) {
	db := repository(t)
	for _, test := range []struct {
		name        string
		failure     error
		adminStatus int
		apiStatus   int
		loginStatus int
		meStatus    int
	}{
		{"missing login", identity.ErrUnauthenticated, 303, 401, 200, 200},
		{"wrapped missing login", fmt.Errorf("provider-secret-marker: %w", identity.ErrUnauthenticated), 303, 401, 200, 200},
		{"provider unavailable", identity.ErrUnavailable, 503, 503, 503, 503},
		{"wrapped provider unavailable", fmt.Errorf("provider-secret-marker: %w", identity.ErrUnavailable), 503, 503, 503, 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := app.Defaults()
			service := &provider{}
			var freshCalls, ordinaryCalls int
			service.current = func(_ *http.Request, fresh bool) (*identity.Identity, error) {
				if fresh {
					freshCalls++
				} else {
					ordinaryCalls++
				}
				return nil, test.failure
			}
			runtime, err := app.New(cfg, app.Components{Store: db, Identity: service})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = runtime.Close() })
			for _, route := range []struct {
				path   string
				status int
			}{
				{"/admin", test.adminStatus},
				{"/api/v1/admin/entries", test.apiStatus},
				{"/login", test.loginStatus},
				{"/api/v1/me", test.meStatus},
			} {
				response := httptest.NewRecorder()
				runtime.ServeHTTP(response, httptest.NewRequest(http.MethodGet, cfg.PublicURL+route.path, nil))
				if response.Code != route.status {
					t.Fatalf("%s: status %d, want %d", route.path, response.Code, route.status)
				}
				if strings.Contains(response.Body.String(), "provider-secret-marker") {
					t.Fatalf("%s disclosed provider error details", route.path)
				}
				if route.path == "/admin" && response.Code == http.StatusSeeOther && response.Header().Get("Location") != "/login?return=%2Fadmin" {
					t.Fatalf("missing login did not retain its local destination: %q", response.Header().Get("Location"))
				}
				if route.path == "/api/v1/me" && test.meStatus == http.StatusOK && !strings.Contains(response.Body.String(), `"authenticated":false`) {
					t.Fatal("missing login was not represented as anonymous")
				}
			}
			if freshCalls != 2 || ordinaryCalls != 2 {
				t.Fatalf("freshness contract changed: fresh=%d ordinary=%d", freshCalls, ordinaryCalls)
			}
		})
	}
}

func TestPublicProviderCSRFContract(t *testing.T) {
	db := repository(t)
	memberID, err := db.ResolveMember(t.Context(), "fixture", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	cfg := app.Defaults()
	cfg.Admins = []app.Administrator{{Issuer: "fixture", Subject: "owner"}}
	service := &provider{
		current: func(*http.Request, bool) (*identity.Identity, error) {
			return &identity.Identity{MemberID: memberID, Issuer: "fixture", Subject: "owner"}, nil
		},
		csrf: fmt.Errorf("provider-secret-marker: %w", identity.ErrCSRF),
	}
	if !errors.Is(service.csrf, identity.ErrCSRF) {
		t.Fatal("CSRF error wrapper lost its classification")
	}
	runtime, err := app.New(cfg, app.Components{Store: db, Identity: service})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, httptest.NewRequest(http.MethodPost, cfg.PublicURL+"/api/v1/admin/preview", strings.NewReader(`{}`)))
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), "provider-secret-marker") {
		t.Fatalf("public CSRF failure was not safely rejected: status=%d body=%s", response.Code, response.Body.String())
	}
}
