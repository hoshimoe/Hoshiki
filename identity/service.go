// Package identity defines the authentication contract for Hoshiki applications.
// Providers own their login protocols and credentials; the site owns authorization.
package identity

import (
	"errors"
	"net/http"
)

var (
	// ErrUnauthenticated means no valid login remains. It may be wrapped.
	ErrUnauthenticated = errors.New("authentication required")
	// ErrUnavailable means the provider could not determine the login's validity.
	// A temporary failure must not be reported as a revoked or absent login.
	ErrUnavailable = errors.New("identity provider unavailable")
	// ErrCSRF means the request failed verification for the supplied identity.
	ErrCSRF = errors.New("request verification failed")
)

// Identity identifies an authenticated account using a stable provider namespace
// and subject, with its corresponding site member ID. Provider-supplied role and
// permission fields do not grant authority: Hoshiki resolves them on every request.
type Identity struct {
	MemberID      string   `json:"id"`
	Issuer        string   `json:"-"`
	Subject       string   `json:"-"`
	DisplayName   string   `json:"display_name"`
	Email         string   `json:"email,omitempty"`
	EmailVerified bool     `json:"email_verified,omitempty"`
	IsAdmin       bool     `json:"is_admin"`
	CSRFToken     string   `json:"csrf_token"`
	Permissions   []string `json:"permissions,omitempty"`
	Roles         []string `json:"roles,omitempty"`
	CanAdmin      bool     `json:"can_admin"`
}

// Service supplies authentication independently of the site's persistence and
// authorization. Implementations must support concurrent requests and honor each
// request's context. Current returns ErrUnauthenticated for missing or revoked
// logins and ErrUnavailable for temporary provider failures; errors may wrap these
// sentinels. With requireFresh, it must verify that upstream login remains valid.
// CheckCSRF verifies the request's origin and its binding to the supplied login,
// returning ErrCSRF on failure. Login, Callback and Logout own their HTTP responses
// and must validate site return destinations and avoid disclosing provider secrets.
type Service interface {
	Enabled() bool
	Login(http.ResponseWriter, *http.Request)
	Callback(http.ResponseWriter, *http.Request)
	Logout(http.ResponseWriter, *http.Request)
	Current(*http.Request, bool) (*Identity, error)
	CheckCSRF(*http.Request, *Identity) error
}
