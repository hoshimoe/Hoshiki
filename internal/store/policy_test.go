package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func policyPointer[T any](value T) *T { return &value }

func TestReadingPolicyPartialAllowlistAndGlobalCover(t *testing.T) {
	s := testStore(t)
	p, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{OpenExternalNewTab: policyPointer(true)}, ID(), 7)
	if err != nil || !p.OpenExternalNewTab || p.HomePageSize != 7 {
		t.Fatal(p, err)
	}
	p, err = s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{HomePageSize: policyPointer(5)}, ID(), 7)
	if err != nil || !p.OpenExternalNewTab || p.HomePageSize != 5 {
		t.Fatal("partial reset another field", p, err)
	}
	if _, err = s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{AllowedCommentOrders: policyPointer([]string{"oldest"})}, ID(), 7); !errors.Is(err, ErrInvalid) {
		t.Fatal("default outside allowlist accepted", err)
	}
	p, err = s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{CommentOrder: policyPointer("newest"), AllowedCommentOrders: policyPointer([]string{"newest"})}, ID(), 7)
	if err != nil || p.ResolveCommentOrder("oldest") != "newest" {
		t.Fatal(p, err)
	}
	imageID := ID()
	if err = s.AddMedia(testContext, "owner", Media{ID: imageID, StorageKey: imageID, Name: "cover.png", MIME: "image/png", Size: 1, Checksum: "image"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{DefaultCoverMediaID: &imageID}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	if public, err := s.MediaPublic(testContext, imageID); err != nil || !public {
		t.Fatal("global cover not public", public, err)
	}
	exported, err := s.ExportSnapshot(testContext, true)
	if err != nil || len(exported.Media) != 1 {
		t.Fatal("public export omitted global cover", len(exported.Media), err)
	}
	if _, err = s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{DefaultCoverMediaID: policyPointer("")}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	if public, err := s.MediaPublic(testContext, imageID); err != nil || public {
		t.Fatal("removed global cover stayed public", public, err)
	}
	if err = s.SetHomepagePageSize(testContext, "owner", 8, ID()); err != nil {
		t.Fatal(err)
	}
	if p, err = s.ReadingPolicy(testContext, 7); err != nil || p.HomePageSize != 8 || !p.OpenExternalNewTab {
		t.Fatal("legacy homepage setter desynchronized policy", p, err)
	}
}

func TestSecurityPolicyGlobalOffAndBanHide(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	if _, err := s.SetSecurityPolicy(testContext, "owner", SecurityPolicyPatch{CommentMinIntervalSeconds: policyPointer(0)}, ID()); !errors.Is(err, ErrInvalid) {
		t.Fatal("zero throttle accepted", err)
	}
	if _, err := s.SetSecurityPolicy(testContext, "owner", SecurityPolicyPatch{CommentMinIntervalSeconds: policyPointer(1), CommentWindowLimit: policyPointer(1)}, ID()); err != nil {
		t.Fatal(err)
	}
	key := ID()
	c, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "Visible"}, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE comments SET created_at=? WHERE id=?", stamp(time.Now().Add(-2*time.Second)), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "Limited"}, ID()); !errors.Is(err, ErrRateLimited) {
		t.Fatal("configured window not enforced", err)
	}
	hidden, err := s.RestrictMemberAndHide(testContext, "owner", "reader", "spam", time.Time{}, true)
	if err != nil || hidden != 1 {
		t.Fatal(hidden, err)
	}
	access, err := s.CanComment(testContext, "reader")
	if err != nil || access.CanComment || !access.Restricted || access.Reason != "spam" {
		t.Fatal(access, err)
	}
	if _, err = s.SetSecurityPolicy(testContext, "owner", SecurityPolicyPatch{GlobalCommentsEnabled: policyPointer(false)}, ID()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ListComments(testContext, e.ID, "", false, 1, 100); !errors.Is(err, ErrForbidden) {
		t.Fatal("global-off comments readable", err)
	}
	if _, err = s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "Visible"}, key); !errors.Is(err, ErrForbidden) {
		t.Fatal("global-off replay exposed comment", err)
	}
	if _, total, err := s.ListComments(testContext, e.ID, "", true, 1, 100); err != nil || total != 1 {
		t.Fatal("admin lost history", total, err)
	}
	exported, err := s.ExportSnapshot(testContext, true)
	if err != nil || len(exported.Comments) != 0 {
		t.Fatal("global-off public export exposed comments", err)
	}
}

func TestCommentIntervalCanExceedCountingWindow(t *testing.T) {
	s := testStore(t)
	entry := published(t, s)
	first, err := s.AddComment(testContext, "reader", CommentInput{EntryID: entry.ID, Body: "First comment"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE comments SET created_at=? WHERE id=?", stamp(time.Now().Add(-2*time.Minute)), first.ID); err != nil {
		t.Fatal(err)
	}
	settings := SecurityPolicyPatch{CommentWindowMinutes: policyPointer(1), CommentMinIntervalSeconds: policyPointer(600)}
	if _, err = s.SetSecurityPolicy(testContext, "owner", settings, ID()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddComment(testContext, "reader", CommentInput{EntryID: entry.ID, Body: "Next comment"}, ID()); !errors.Is(err, ErrRateLimited) {
		t.Fatal("minimum interval must apply outside the counting window", err)
	}
}

func TestGravatarVerifiedIndependentOptInAndOrder(t *testing.T) {
	s := testStore(t)
	if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{GravatarEnabled: policyPointer(true)}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetNotificationPreferences(testContext, "reader", "MyEmailAddress@example.com ", false, ID(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAvatarPreferences(testContext, "reader", true, ID()); !errors.Is(err, ErrInvalid) {
		t.Fatal("unverified avatar accepted", err)
	}
	if _, err := s.ResendNotificationVerification(testContext, "reader", ID(), true); err != nil {
		t.Fatal(err)
	}
	token := notificationTokenFor(t, s, "reader")
	prefs, err := s.VerifyNotificationEmail(testContext, token)
	if err != nil || !prefs.Verified || prefs.Replies {
		t.Fatal("verification enabled unwanted replies", prefs, err)
	}
	avatar, err := s.SetAvatarPreferences(testContext, "reader", true, ID())
	if err != nil || !avatar.Effective || !strings.Contains(avatar.AvatarURL, "84059b07d4be67b806386c0aad8070a23f18836bbaae342275dc0a83414c32ee") {
		t.Fatal(avatar, err)
	}
	e := published(t, s)
	first, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "First"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.AddComment(testContext, "other", CommentInput{EntryID: e.ID, Body: "Second"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	comments, _, err := s.ListCommentsOrdered(testContext, e.ID, "", false, 1, 100, "newest")
	if err != nil || len(comments) != 2 || comments[0].ID != second.ID || comments[1].ID != first.ID || comments[1].AvatarURL == "" || comments[1].MemberID != "" {
		t.Fatal(comments, err)
	}
	if _, err = s.SetNotificationPreferences(testContext, "reader", "other@example.test", false, ID(), true); err != nil {
		t.Fatal(err)
	}
	comments, _, err = s.ListCommentsOrdered(testContext, e.ID, "", false, 1, 100, "oldest")
	if err != nil || comments[0].AvatarURL != "" {
		t.Fatal("changed email retained avatar consent", comments, err)
	}
}
