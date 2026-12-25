package store

import (
	"errors"
	"testing"
)

func TestPurgeCommentsReparentsRepliesAndRemovesRows(t *testing.T) {
	s := testStore(t)
	e := published(t, s)

	a, err := s.AddComment(testContext, "alice", CommentInput{EntryID: e.ID, Body: "root A"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddComment(testContext, "bob", CommentInput{EntryID: e.ID, ParentID: a.ID, Body: "reply B"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.AddComment(testContext, "carol", CommentInput{EntryID: e.ID, ParentID: b.ID, Body: "reply C"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	legacyDeleted, err := s.AddComment(testContext, "dave", CommentInput{EntryID: e.ID, Body: "legacy tombstone"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeComment(testContext, "admin", legacyDeleted.ID, legacyDeleted.Revision, "deleted", ID(), true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(testContext, saveLegacyCommentAvatar, b.ID, []byte("png")); err != nil {
		t.Fatal(err)
	}

	// Empty status filter in AdminComments hides legacy deleted tombstones.
	adminRows, adminTotal, err := s.AdminComments(testContext, AdminCommentOptions{})
	if err != nil || adminTotal != 3 {
		t.Fatalf("expected 3 non-deleted comments, got total=%d rows=%d err=%v", adminTotal, len(adminRows), err)
	}

	// Non-owner without admin is forbidden.
	if err = s.PurgeComment(testContext, "stranger", b.ID, b.Revision, ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	// Stale revision returns ErrConflict.
	if err = s.PurgeComment(testContext, "bob", b.ID, b.Revision+1, ID(), false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// Purging B removes B, its avatar row, writes audit, and reparents C to A.
	purgeKey := ID()
	if err = s.PurgeComment(testContext, "bob", b.ID, b.Revision, purgeKey, false); err != nil {
		t.Fatalf("purge B failed: %v", err)
	}
	// Replaying with the same idempotency key succeeds cleanly.
	if err = s.PurgeComment(testContext, "bob", b.ID, b.Revision, purgeKey, false); err != nil {
		t.Fatalf("replayed purge B failed: %v", err)
	}
	if _, err = s.Comment(testContext, b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected B deleted, got %v", err)
	}
	var avatarCount, auditCount int
	if err = s.db.QueryRowContext(testContext, "SELECT count(*) FROM legacy_comment_avatars WHERE comment_id=?", b.ID).Scan(&avatarCount); err != nil || avatarCount != 0 {
		t.Fatalf("expected avatar row removed, got %d err=%v", avatarCount, err)
	}
	if err = s.db.QueryRowContext(testContext, "SELECT count(*) FROM audit WHERE operation='comment.purge' AND target=?", b.ID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected 1 comment.purge audit row, got %d err=%v", auditCount, err)
	}
	gotC, err := s.Comment(testContext, c.ID)
	if err != nil || gotC.ParentID != a.ID {
		t.Fatalf("expected C reparented to A (%s), got %#v err=%v", a.ID, gotC, err)
	}

	// Purging root A via PurgeComments makes C top-level.
	res, err := s.PurgeComments(testContext, "admin", []string{a.ID, "missing-id"})
	if err != nil || len(res) != 2 || !res[0].OK || res[1].OK {
		t.Fatalf("unexpected PurgeComments result: %+v err=%v", res, err)
	}
	gotC, err = s.Comment(testContext, c.ID)
	if err != nil || gotC.ParentID != "" {
		t.Fatalf("expected C promoted to top-level, got %#v err=%v", gotC, err)
	}
}
