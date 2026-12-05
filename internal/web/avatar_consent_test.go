package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestAvatarAPIsAlwaysUseLocalProxy(t *testing.T) {
	s, db, _ := fixture(t)
	on := true
	if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{GravatarEnabled: &on}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetNotificationPreferences(t.Context(), "reader", "reader@example.test", true, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	var token string
	if err := db.DB().QueryRow("SELECT token FROM notification_outbox WHERE kind='verify'").Scan(&token); err != nil {
		t.Fatal(err)
	}
	if _, err := db.VerifyNotificationEmail(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetAvatarPreferences(t.Context(), "reader", true, store.ID()); err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Slug: "consent", Title: "Consent", Body: "body", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(t.Context(), "owner", entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AddComment(t.Context(), "reader", store.CommentInput{EntryID: entry.ID, Body: "A comment"}, store.ID()); err != nil {
		t.Fatal(err)
	}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "reader"}}
	for _, path := range []string{"/api/v1/avatar-preferences", "/api/v1/admin/comments", "/api/v1/entries/" + entry.ID + "/comments"} {
		for _, consent := range []bool{false, true} {
			r := httptest.NewRequest("GET", "http://localhost:26820"+path, nil)
			if consent {
				r.AddCookie(&http.Cookie{Name: "hoshiki.consent", Value: url.PathEscape(`{"third_party_avatars":true}`)})
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("%s status %d", path, w.Code)
			}
			if strings.Contains(w.Body.String(), "gravatar.com/avatar/") || !strings.Contains(w.Body.String(), "/avatars/") {
				t.Fatalf("%s consent=%v must only expose a local avatar URL", path, consent)
			}
		}
	}
}
