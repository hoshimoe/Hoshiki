package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func notificationTokenFor(t *testing.T, s *Store, member string) string {
	t.Helper()
	var token string
	if err := s.db.QueryRow("SELECT token FROM notification_outbox WHERE member_id=? AND kind='verify' ORDER BY created_at DESC,id LIMIT 1", member).Scan(&token); err != nil {
		t.Fatal(err)
	}
	return token
}

func verifiedNotifications(t *testing.T, s *Store, member string) string {
	t.Helper()
	if _, err := s.SetNotificationPreferences(testContext, member, member+"@example.test", true, ID(), true); err != nil {
		t.Fatal(err)
	}
	token := notificationTokenFor(t, s, member)
	if p, err := s.VerifyNotificationEmail(testContext, token); err != nil || !p.Verified {
		t.Fatalf("verification %#v %v", p, err)
	}
	var unsubscribe string
	if err := s.db.QueryRow("SELECT unsubscribe_token FROM notification_preferences WHERE member_id=?", member).Scan(&unsubscribe); err != nil {
		t.Fatal(err)
	}
	return unsubscribe
}

func TestNotificationOptInAndExportPrivacy(t *testing.T) {
	s := testStore(t)
	if err := s.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	key := ID()
	p, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, key, true)
	if err != nil || p.Verified || !p.PendingVerification {
		t.Fatalf("optin %#v %v", p, err)
	}
	if _, err = s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, key, true); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate verification %d %v", count, err)
	}
	token := notificationTokenFor(t, s, "reader")
	p, err = s.VerifyNotificationEmail(testContext, token)
	if err != nil || !p.Verified || p.PendingVerification {
		t.Fatalf("verify %#v %v", p, err)
	}
	if _, err = s.VerifyNotificationEmail(testContext, token); err != nil {
		t.Fatalf("verification retry %v", err)
	}
	if _, err = s.SetNotificationPreferences(testContext, "another", "reader@example.test", true, ID(), true); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("cleared outbox address bypassed recipient limit: %v", err)
	}
	for _, public := range []bool{false, true} {
		snapshot, err := s.ExportSnapshot(testContext, public)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(snapshot)
		if strings.Contains(string(data), "reader@example.test") || strings.Contains(string(data), token) {
			t.Fatal("notification email or token leaked to portable export")
		}
	}
	if _, err = s.SetNotificationPreferences(testContext, "reader", "", false, ID(), false); err != nil {
		t.Fatal("disabled SMTP prevented removal", err)
	}
	p, err = s.NotificationPreferences(testContext, "reader")
	if err != nil || p.Email != "" || p.Replies || p.Verified {
		t.Fatalf("removal %#v %v", p, err)
	}
	var retained int
	if err = s.db.QueryRow("SELECT count(*) FROM idempotency WHERE actor='reader' AND result LIKE '%reader@example.test%'").Scan(&retained); err != nil || retained != 0 {
		t.Fatalf("removal retained email in retry result %d %v", retained, err)
	}
	if err = s.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE recipient<>''").Scan(&retained); err != nil || retained != 0 {
		t.Fatalf("terminal outbox retained recipient %d %v", retained, err)
	}
}

func TestCommentsQueueOnlyVerifiedPublishedReplies(t *testing.T) {
	s := testStore(t)
	if err := s.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	unsubscribe := verifiedNotifications(t, s, "reader")
	e := published(t, s)
	parent, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "Parent message"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetCommentPolicy(testContext, "admin", CommentPolicy{Moderated: true}); err != nil {
		t.Fatal(err)
	}
	reply, err := s.AddComment(testContext, "writer", CommentInput{EntryID: e.ID, ParentID: parent.ID, Body: "A new reply"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='reply'").Scan(&count); err != nil || count != 0 {
		t.Fatal("pending reply notification queued", count, err)
	}
	key := ID()
	reply, err = s.ChangeComment(testContext, "admin", reply.ID, reply.Revision, "published", key, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='reply'").Scan(&count); err != nil || count != 1 {
		t.Fatal("approved reply missing", count, err)
	}
	if err = s.UnsubscribeNotifications(testContext, unsubscribe); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow("SELECT count(*) FROM notification_outbox WHERE kind='reply' AND status='pending'").Scan(&count); err != nil || count != 0 {
		t.Fatal("unsubscribe kept queued delivery", count, err)
	}
	if err = s.UnsubscribeNotifications(testContext, unsubscribe); err != nil {
		t.Fatal("unsubscribe retry", err)
	}
}

func TestNotificationDisabledRetryLeaseAndRestore(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	if _, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "No SMTP configured"}, ID()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&count); err != nil || count != 0 {
		t.Fatal("disabled notification enqueued", count, err)
	}
	if _, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, ID(), false); !errors.Is(err, ErrNotificationsUnavailable) {
		t.Fatalf("disabled optin %v", err)
	}
	if err := s.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment(testContext, "writer", CommentInput{EntryID: e.ID, Body: "Notify owner"}, ID()); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimNotification(testContext, 10, 3)
	if err != nil || job == nil || job.Attempts != 1 {
		t.Fatalf("claim %#v %v", job, err)
	}
	if second, err := s.ClaimNotification(testContext, 10, 3); err != nil || second != nil {
		t.Fatalf("double claim %#v %v", second, err)
	}
	if err = s.FinishNotification(testContext, *job, "smtp_connect", false, 3); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE notification_outbox SET due_at=? WHERE id=?", time.Now().Unix()-1, job.ID); err != nil {
		t.Fatal(err)
	}
	retry, err := s.ClaimNotification(testContext, 10, 3)
	if err != nil || retry == nil || retry.Attempts != 2 || retry.Claim == job.Claim {
		t.Fatalf("retry %#v %v", retry, err)
	}
	if err = s.FinishNotification(testContext, *job, "", false, 3); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale lease completed %v", err)
	}
	if err = s.FinishNotification(testContext, *retry, "", false, 3); err != nil {
		t.Fatal(err)
	}
	var recipient, token string
	if err = s.db.QueryRow("SELECT recipient,token FROM notification_outbox WHERE id=?", retry.ID).Scan(&recipient, &token); err != nil || recipient != "" || token != "" {
		t.Fatal("sent outbox retained recipient or token", err)
	}
	verifiedNotifications(t, s, "retained")
	if err = s.CancelRestoredNotifications(testContext); err != nil {
		t.Fatal(err)
	}
	p, err := s.NotificationPreferences(testContext, "retained")
	if err != nil || p.Email != "retained@example.test" || !p.Verified {
		t.Fatalf("restore lost verified preferences %#v %v", p, err)
	}
	if job, err = s.ClaimNotification(testContext, 10, 3); err != nil || job != nil {
		t.Fatalf("restore replayed mail %#v %v", job, err)
	}
}

func TestNotificationCleanupAndOldBackup(t *testing.T) {
	s := testStore(t)
	if _, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, ID(), true); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if _, err := s.db.Exec("UPDATE notification_requests SET created_at=?", old.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE idempotency SET created_at=? WHERE operation='notifications.preferences'", stamp(old)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE notification_preferences SET verify_expiry=?", old.Unix()); err != nil {
		t.Fatal(err)
	}
	if err := s.CleanNotifications(testContext); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"notification_requests", "idempotency"} {
		var count int
		if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("cleanup %s count=%d err=%v", table, count, err)
		}
	}
	var hash string
	if err := s.db.QueryRow("SELECT verify_hash FROM notification_preferences").Scan(&hash); err != nil || hash != "" {
		t.Fatal("expired verification retained", err)
	}
	if _, err := s.db.Exec("DROP TABLE notification_outbox"); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelRestoredNotifications(testContext); err != nil {
		t.Fatal("old backup notification cleanup", err)
	}
}

func TestPermanentNotificationFailureClearsRecipient(t *testing.T) {
	s := testStore(t)
	if err := s.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	e := published(t, s)
	if _, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "A message"}, ID()); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimNotification(testContext, 10, 5)
	if err != nil || job == nil {
		t.Fatal(job, err)
	}
	if err = s.FinishNotification(testContext, *job, "smtp_auth", true, 5); err != nil {
		t.Fatal(err)
	}
	var status, recipient, token string
	if err = s.db.QueryRow("SELECT status,recipient,token FROM notification_outbox WHERE id=?", job.ID).Scan(&status, &recipient, &token); err != nil || status != "failed" || recipient != "" || token != "" {
		t.Fatalf("permanent failure state %s %q %q %v", status, recipient, token, err)
	}
	if next, err := s.ClaimNotification(testContext, 10, 5); err != nil || next != nil {
		t.Fatal("retried permanent SMTP rejection", next, err)
	}
}

func TestReenablingUnverifiedNotificationsQueuesFreshVerification(t *testing.T) {
	s := testStore(t)
	if _, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, ID(), true); err != nil {
		t.Fatal(err)
	}
	oldToken := notificationTokenFor(t, s, "reader")
	if _, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", false, ID(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, ID(), true); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("reenabling bypassed verification request limit: %v", err)
	}
	if p, err := s.NotificationPreferences(testContext, "reader"); err != nil || p.Replies {
		t.Fatalf("rate-limited reenabling changed preferences: %#v %v", p, err)
	}
	// Allow another request while the cancelled verification is still unexpired.
	if _, err := s.db.Exec("UPDATE notification_requests SET created_at=?", time.Now().Add(-2*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	p, err := s.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, ID(), true)
	if err != nil || !p.Replies || !p.PendingVerification || p.Verified {
		t.Fatalf("reenabled preferences %#v %v", p, err)
	}
	var token string
	if err = s.db.QueryRow("SELECT token FROM notification_outbox WHERE member_id='reader' AND kind='verify' AND status='pending'").Scan(&token); err != nil {
		t.Fatalf("reenabling did not queue verification: %v", err)
	}
	if token == "" || token == oldToken {
		t.Fatal("reenabling did not issue a fresh verification token")
	}
	if _, err = s.VerifyNotificationEmail(testContext, oldToken); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancelled verification remained valid: %v", err)
	}
	if p, err = s.VerifyNotificationEmail(testContext, token); err != nil || !p.Verified || !p.Replies {
		t.Fatalf("fresh verification %#v %v", p, err)
	}
}

func TestSyncVerifiedEmailUpsertsAndUpdatesAvatarHash(t *testing.T) {
	s := testStore(t)
	if err := s.SyncVerifiedEmail(testContext, "reader", "Reader@Example.TEST"); err != nil {
		t.Fatal(err)
	}
	prefs, err := s.NotificationPreferences(testContext, "reader")
	if err != nil || prefs.Email != "Reader@example.test" || !prefs.Verified || prefs.Replies {
		t.Fatalf("synced notification preferences = %+v, err=%v", prefs, err)
	}
	avatar, err := s.AvatarPreferences(testContext, "reader")
	if err != nil || !avatar.Available || !avatar.Enabled || !avatar.CanEnable || !avatar.Effective || avatar.AvatarURL == "" {
		t.Fatalf("default gravatar after sync = %+v, err=%v", avatar, err)
	}
	// A subsequent login with an updated verified email keeps the store synchronized
	// with the identity provider and updates the cached avatar email hash.
	if _, err := s.SetAvatarPreferences(testContext, "reader", true, ID()); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncVerifiedEmail(testContext, "reader", "updated@example.test"); err != nil {
		t.Fatal(err)
	}
	prefs, err = s.NotificationPreferences(testContext, "reader")
	if err != nil || prefs.Email != "updated@example.test" || !prefs.Verified {
		t.Fatalf("sync did not update verified email: %+v, err=%v", prefs, err)
	}
	avatar, err = s.AvatarPreferences(testContext, "reader")
	if err != nil || !avatar.Effective || avatar.AvatarURL != gravatarURL(gravatarHash("updated@example.test")) {
		t.Fatalf("avatar hash did not follow synced email: %+v, err=%v", avatar, err)
	}
	if err := s.SyncVerifiedEmail(testContext, "reader", "not-an-email"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid email accepted: %v", err)
	}
}

func TestClaimNotificationFailsFuturePendingJobAtMaxAttempts(t *testing.T) {
	s := testStore(t)
	if err := s.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	nowUnix := time.Now().Unix()
	if _, err := s.db.Exec(`INSERT INTO notification_outbox
		(id, event_key, kind, comment_id, member_id, recipient, token, created_at, due_at, attempts, status, lease_until, claim, last_error)
		VALUES ('future-job', 'ev-future', 'owner', '', '', 'owner@example.test', '', ?, ?, 0, 'pending', 0, '', '')`,
		nowUnix, nowUnix+3600); err != nil {
		t.Fatal(err)
	}
	if job, err := s.ClaimNotification(testContext, 60, 5); err != nil || job != nil {
		t.Fatalf("future pending job should stay unclaimed: %#v %v", job, err)
	}
	var status string
	if err := s.db.QueryRow(`SELECT status FROM notification_outbox WHERE id='future-job'`).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("expected pending before maxAttempts=0, got %q (%v)", status, err)
	}
	if job, err := s.ClaimNotification(testContext, 60, 0); err != nil || job != nil {
		t.Fatalf("maxAttempts=0 claim should return nil: %#v %v", job, err)
	}
	if err := s.db.QueryRow(`SELECT status FROM notification_outbox WHERE id='future-job'`).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("expected failed after maxAttempts=0, got %q (%v)", status, err)
	}
}
