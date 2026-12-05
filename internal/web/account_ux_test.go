package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestAccountPageEnrichedMeAndHeaderAccountEntry(t *testing.T) {
	s, db, _ := fixture(t)
	memberID, err := db.ResolveMember(t.Context(), "test", "visitor-1", "訪客小明")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SyncVerifiedEmail(t.Context(), memberID, "xiaoming@example.test"); err != nil {
		t.Fatal(err)
	}
	s.auth = &testIdentityService{
		Identity: &auth.Identity{
			MemberID:      memberID,
			Issuer:        "test",
			Subject:       "visitor-1",
			DisplayName:   "訪客小明",
			Email:         "xiaoming@example.test",
			EmailVerified: true,
			CSRFToken:     "test-csrf",
		},
	}

	w := request(s, "GET", "/account", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /account = %d", w.Code)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("account cache-control = %q", w.Header().Get("Cache-Control"))
	}
	body := w.Body.String()
	for _, marker := range []string{
		`<meta name="robots" content="noindex,nofollow">`,
		`id="account-page"`,
		`data-account-page`,
		`data-account-roles`,
		`data-account-standing-badge`,
		`data-account-notify-summary`,
		`class="icon-button header-account-link"`,
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("/account missing %q", marker)
		}
	}

	meResp := request(s, "GET", "/api/v1/me", "")
	if meResp.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me = %d %s", meResp.Code, meResp.Body.String())
	}
	var payload struct {
		Authenticated         bool     `json:"authenticated"`
		Email                 string   `json:"email"`
		EmailVerified         bool     `json:"email_verified"`
		AvatarURL             string   `json:"avatar_url"`
		RoleNames             []string `json:"role_names"`
		CanWrite              bool     `json:"can_write"`
		GlobalCommentsEnabled bool     `json:"global_comments_enabled"`
		CommentsPaused        bool     `json:"comments_paused"`
	}
	if err := json.Unmarshal(meResp.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Authenticated || payload.Email != "xiaoming@example.test" || !payload.EmailVerified {
		t.Fatalf("unexpected /api/v1/me identity fields: %+v", payload)
	}
	if !strings.HasPrefix(payload.AvatarURL, "/avatars/") {
		t.Fatalf("expected proxied /avatars/ URL in /api/v1/me, got %q", payload.AvatarURL)
	}
	if len(payload.RoleNames) == 0 || payload.CanWrite || !payload.GlobalCommentsEnabled || payload.CommentsPaused {
		t.Fatalf("unexpected /api/v1/me roles/standing: %+v", payload)
	}

	// Non-admin visiting /admin/ and /write receives a themed HTML 403 page.
	for _, path := range []string{"/admin", "/admin/", "/admin/entries", "/write"} {
		r := httptest.NewRequest("GET", s.cfg.PublicURL+path, nil)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
			t.Errorf("GET %s content-type = %q, want text/html", path, rec.Header().Get("Content-Type"))
		}
		htmlBody := rec.Body.String()
		for _, marker := range []string{`class="empty-state forbidden-state"`, `訪客小明`, `href="/account"`, `href="/"`} {
			if !strings.Contains(htmlBody, marker) {
				t.Errorf("GET %s 403 page missing %q", path, marker)
			}
		}
	}
}

func TestPrivacyCustomStandalonePageOverrideAndAccountSlugReserved(t *testing.T) {
	s, db, _ := fixture(t)

	// Built-in fallback renders concise copy without technical implementation details.
	fallback := request(s, "GET", "/privacy", "")
	if fallback.Code != http.StatusOK || !strings.Contains(fallback.Body.String(), `class="reading privacy-page"`) {
		t.Fatalf("built-in /privacy = %d", fallback.Code)
	}
	for _, forbidden := range []string{"SQLite", "token", "OIDC", "資料庫", "Hoshi ID"} {
		if strings.Contains(fallback.Body.String(), forbidden) {
			t.Fatalf("built-in /privacy exposed %q", forbidden)
		}
	}

	// Creating a page with slug "account" is rejected because /account is a built-in route.
	if _, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{
		Kind: "page", Slug: "account", Title: "Account", Body: "No", Format: "markdown", Visibility: "public",
	}, store.ID()); err != store.ErrInvalid {
		t.Fatalf("reserved slug 'account' was not rejected: %v", err)
	}

	// Publishing a custom page at slug "privacy" overrides both /privacy and /privacy/.
	custom, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{
		Kind: "page", Slug: "privacy", Title: "自訂隱私政策", Body: "這裡只收必要資訊，絕不廢話。", Format: "markdown", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "owner", custom.ID, custom.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/privacy", "/privacy/"} {
		w := request(s, "GET", path, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "自訂隱私政策") || !strings.Contains(w.Body.String(), "這裡只收必要資訊，絕不廢話。") {
			t.Fatalf("custom %s did not render published page: %d", path, w.Code)
		}
	}
}
