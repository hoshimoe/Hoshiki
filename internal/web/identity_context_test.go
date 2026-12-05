package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
)

type identityContextService struct {
	testIdentityService
	observed context.Context
}

func (s *identityContextService) Current(r *http.Request, _ bool) (*auth.Identity, error) {
	s.observed = r.Context()
	return nil, auth.ErrUnauthenticated
}

func TestIdentityChecksUseRequestDeadline(t *testing.T) {
	s, _, cfg := fixture(t)
	type contextKey struct{}
	for _, route := range []struct {
		path   string
		status int
	}{
		{"/admin", http.StatusSeeOther},
		{"/index.php/admin", http.StatusSeeOther},
		{"/api/v1/admin/entries", http.StatusUnauthorized},
		{"/api/v1/me", http.StatusOK},
	} {
		t.Run(route.path, func(t *testing.T) {
			for _, shorterParent := range []bool{false, true} {
				service := &identityContextService{}
				s.auth = service
				parent := context.WithValue(t.Context(), contextKey{}, "request-value")
				var parentDeadline time.Time
				if shorterParent {
					var cancel context.CancelFunc
					parentDeadline = time.Now().Add(5 * time.Second)
					parent, cancel = context.WithDeadline(parent, parentDeadline)
					defer cancel()
				}
				request := httptest.NewRequest(http.MethodGet, cfg.PublicURL+route.path, nil).WithContext(parent)
				response := httptest.NewRecorder()
				started := time.Now()
				s.ServeHTTP(response, request)
				if response.Code != route.status {
					t.Fatalf("status %d, want %d", response.Code, route.status)
				}
				if service.observed == nil {
					t.Fatal("request did not reach the identity provider")
				}
				deadline, ok := service.observed.Deadline()
				if !ok || deadline.After(started.Add(21*time.Second)) {
					t.Fatalf("identity provider received no bounded request deadline: deadline=%v present=%v", deadline, ok)
				}
				if shorterParent && !deadline.Equal(parentDeadline) {
					t.Fatalf("request extended caller deadline: got=%v want=%v", deadline, parentDeadline)
				}
				if service.observed.Value(contextKey{}) != "request-value" {
					t.Fatal("identity provider lost request context values")
				}
				if !errors.Is(service.observed.Err(), context.Canceled) || parent.Err() != nil {
					t.Fatalf("request completion did not cancel only its own context: identity=%v parent=%v", service.observed.Err(), parent.Err())
				}
			}
		})
	}
}
