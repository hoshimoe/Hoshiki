package auth

import (
	"path/filepath"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestSetupAdministratorBindsVerifiedOIDCSubject(t *testing.T) {
	f := newFixture(t)
	if _, err := f.m.db.Exec(`CREATE TABLE settings(key TEXT PRIMARY KEY,value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	f.m.cfg.Setup.AdminEmail = "owner@example.test"
	f.m.cfg.OIDC.Scopes = append(f.m.cfg.OIDC.Scopes, "email")
	f.m.cfg.Admins = nil
	owner := userInfo{Sub: "subject-1", Name: "Owner", Email: "OWNER@example.test"}
	f.userProfile.Store(&owner)
	identity, err := f.m.Current(requestWithCookie(f.session(t)), true)
	if err != nil || identity.IsAdmin {
		t.Fatal("unverified email became administrator", err)
	}

	verified := owner
	verified.EmailVerified = true
	wrongSubject := verified
	wrongSubject.Sub = "wrong-subject"
	f.userProfile.Store(&wrongSubject)
	flow, state := f.begin(t)
	if callback := f.callback(t, flow, state); callback.Header().Get("Location") != "/login?login=failed&return=%2Farchives%2Fhello%23comments" {
		t.Fatal("callback accepted a UserInfo subject different from the ID token")
	}
	if allowed, err := IsSetupAdministrator(t.Context(), f.m.db, f.m.cfg, f.issuer.URL, wrongSubject.Sub); err != nil || allowed {
		t.Fatal("mismatched subject was bound", err)
	}

	f.userProfile.Store(&verified)
	identity, err = f.m.Current(requestWithCookie(f.session(t)), true)
	if err != nil || !identity.IsAdmin {
		t.Fatal("verified owner is not an administrator", err)
	}
	if err := f.m.bindSetupAdministrator(t.Context(), wrongSubject); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []struct{ issuer, subject string }{
		{f.issuer.URL, wrongSubject.Sub},
		{"https://other.example.test", verified.Sub},
	} {
		if allowed, err := IsSetupAdministrator(t.Context(), f.m.db, f.m.cfg, candidate.issuer, candidate.subject); err != nil || allowed {
			t.Fatal("a different identity replaced the owner", err)
		}
	}
	if allowed, err := IsSetupAdministrator(t.Context(), f.m.db, f.m.cfg, f.issuer.URL, verified.Sub); err != nil || !allowed {
		t.Fatal("the original owner binding was lost", err)
	}
	changedSetup := f.m.cfg
	changedSetup.Setup.AdminEmail = "replacement@example.test"
	if allowed, err := IsSetupAdministrator(t.Context(), f.m.db, changedSetup, f.issuer.URL, verified.Sub); err != nil || allowed {
		t.Fatal("changing setup retained the previous owner", err)
	}
}

func TestOIDCCallbackSyncsVerifiedEmailIntoIdentityAndStore(t *testing.T) {
	f := newFixture(t)
	s, err := store.Open(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	m, err := NewWithStore(s, f.m.cfg)
	if err != nil {
		t.Fatal(err)
	}
	m.client = f.m.client
	m.SetMemberResolver(s.ResolveMember)
	f.m = m

	profile := userInfo{Sub: "subject-1", Name: "Visitor", Email: "visitor@example.test", EmailVerified: true}
	f.userProfile.Store(&profile)
	cookie := f.session(t)
	id, err := m.Current(requestWithCookie(cookie), true)
	if err != nil || id.Email != "visitor@example.test" || !id.EmailVerified {
		t.Fatalf("identity email not preserved: %+v err=%v", id, err)
	}
	prefs, err := s.NotificationPreferences(t.Context(), id.MemberID)
	if err != nil || prefs.Email != "visitor@example.test" || !prefs.Verified || prefs.Replies {
		t.Fatalf("verified email not synced to notification_preferences: %+v err=%v", prefs, err)
	}
	avatar, err := s.AvatarPreferences(t.Context(), id.MemberID)
	if err != nil || !avatar.Effective || avatar.AvatarURL == "" {
		t.Fatalf("default gravatar not active after OIDC login: %+v err=%v", avatar, err)
	}
}
