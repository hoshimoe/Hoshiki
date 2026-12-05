package store

import "testing"

func TestVerifiedAvatarDefaultAndExplicitOptOut(t *testing.T) {
	s := testStore(t)
	verifiedNotifications(t, s, "reader")
	pref, err := s.AvatarPreferences(testContext, "reader")
	if err != nil || !pref.Available || !pref.Enabled || !pref.Effective || pref.AvatarURL == "" {
		t.Fatal("verified avatar did not use the site default", pref, err)
	}
	if _, err := s.SetAvatarPreferences(testContext, "reader", false, ID()); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	pref, err = s.AvatarPreferences(testContext, "reader")
	if err != nil || pref.Enabled || pref.Effective || pref.AvatarURL != "" {
		t.Fatal("explicit avatar opt-out lost", pref, err)
	}
}
