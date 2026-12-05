package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func notificationRequest(s *Server, method, path, body, origin string, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:26820"+path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	r.Header.Set("Idempotency-Key", store.ID())
	if csrf {
		r.Header.Set("X-CSRF-Token", "test-csrf")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestNotificationPreferencesArePrivateAndDisabledSafe(t *testing.T) {
	s, db, _ := fixture(t)
	service := &testIdentityService{Identity: &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}}
	s.auth = service
	response := request(s, "GET", "/api/v1/notifications/preferences", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"available":false`) {
		t.Fatal(response.Code, response.Body.String())
	}
	response = notificationRequest(s, "PUT", "/api/v1/notifications/preferences", `{"email":"reader@example.test","replies":true}`, "http://localhost:26820", false)
	if response.Code != 403 {
		t.Fatal("preferences mutation omitted CSRF", response.Code)
	}
	response = notificationRequest(s, "PUT", "/api/v1/notifications/preferences", `{"email":"reader@example.test","replies":true}`, "http://localhost:26820", true)
	if response.Code != 503 {
		t.Fatal("disabled SMTP accepted a subscription", response.Code)
	}
	if _, err := db.SetNotificationPreferences(t.Context(), "reader", "reader@example.test", true, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	response = request(s, "GET", "/api/v1/notifications/preferences", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "reader@example.test") {
		t.Fatal("owner cannot read preferences", response.Code)
	}
	service.Identity = &auth.Identity{MemberID: "other", Issuer: "test", Subject: "other"}
	response = request(s, "GET", "/api/v1/notifications/preferences", "")
	if response.Code != 200 || strings.Contains(response.Body.String(), "reader@example.test") {
		t.Fatal("another reader saw email", response.Code)
	}
	service.Identity = &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}
	response = notificationRequest(s, "PUT", "/api/v1/notifications/preferences", `{"email":"","replies":false}`, "http://localhost:26820", true)
	if response.Code != 200 {
		t.Fatal("disabled SMTP blocked removal", response.Code, response.Body.String())
	}
	service.Identity = nil
	if response = request(s, "GET", "/api/v1/notifications/preferences", ""); response.Code != 401 {
		t.Fatal("anonymous email preferences accessible", response.Code)
	}
}

func TestEmailTokenActionsAndLandingCSP(t *testing.T) {
	s, db, _ := fixture(t)
	if _, err := db.SetNotificationPreferences(t.Context(), "reader", "reader@example.test", true, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	var token, unsubscribe string
	if err := db.DB().QueryRow("SELECT token FROM notification_outbox WHERE kind='verify'").Scan(&token); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow("SELECT unsubscribe_token FROM notification_preferences WHERE member_id='reader'").Scan(&unsubscribe); err != nil {
		t.Fatal(err)
	}
	response := notificationRequest(s, "POST", "/api/v1/notifications/verify", `{"token":"`+token+`"}`, "https://other.example", false)
	if response.Code != 403 {
		t.Fatal("foreign origin verified email", response.Code)
	}
	response = notificationRequest(s, "POST", "/api/v1/notifications/verify", `{"token":"`+token+`"}`, "http://localhost:26820", false)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"verified":true`) {
		t.Fatal("token verification failed", response.Code, response.Body.String())
	}
	response = notificationRequest(s, "POST", "/api/v1/notifications/unsubscribe", `{"token":"`+unsubscribe+`"}`, "http://localhost:26820", false)
	if response.Code != 200 {
		t.Fatal("token unsubscribe failed", response.Code, response.Body.String())
	}
	for _, path := range []string{"/notifications/verify", "/notifications/unsubscribe"} {
		response = request(s, "GET", path, "")
		if response.Code != 200 || strings.Contains(response.Header().Get("Content-Security-Policy"), "cloudflareinsights") || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") || response.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("notification token landing headers %s: %d %#v", path, response.Code, response.Header())
		}
	}
}
