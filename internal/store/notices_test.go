package store

import (
	"errors"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

func TestNoticeRepositoryCRUDRetryCASAndValidation(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()

	valid := NoticeInput{
		Title:       "系統維護通知",
		Body:        "詳見 [狀態頁](https://status.example.test)。",
		Kind:        notices.KindBanner,
		Tone:        notices.ToneWarning,
		Scope:       notices.ScopeAll,
		Dismissible: true,
		Enabled:     true,
		SortOrder:   5,
	}

	if _, err := s.CreateNotice(ctx, "", valid, "notice-create-key-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("empty actor: got %v, want ErrForbidden", err)
	}
	if _, err := s.CreateNotice(ctx, "admin-1", valid, "short"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short key: got %v, want ErrInvalid", err)
	}
	bad := valid
	bad.Kind = "invalid"
	if _, err := s.CreateNotice(ctx, "admin-1", bad, "notice-create-key-2"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad kind: got %v, want ErrInvalid", err)
	}

	created, err := s.CreateNotice(ctx, "admin-1", valid, "notice-create-key-3")
	if err != nil {
		t.Fatalf("CreateNotice: %v", err)
	}
	if created.ID == "" || created.Revision != 1 || created.AckVersion != 1 {
		t.Fatalf("unexpected created notice: %+v", created)
	}

	// Idempotent replay returns exact same notice.
	replayed, err := s.CreateNotice(ctx, "admin-1", valid, "notice-create-key-3")
	if err != nil || replayed.ID != created.ID || replayed.Revision != 1 {
		t.Fatalf("replay mismatch: %+v err=%v", replayed, err)
	}

	// Reusing key with different payload yields ErrConflict.
	different := valid
	different.Title = "不同標題"
	if _, err := s.CreateNotice(ctx, "admin-1", different, "notice-create-key-3"); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting replay: got %v, want ErrConflict", err)
	}

	got, err := s.Notice(ctx, created.ID)
	if err != nil || got.Title != valid.Title {
		t.Fatalf("Notice: %+v err=%v", got, err)
	}
	if _, err := s.Notice(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty id: got %v, want ErrInvalid", err)
	}

	items, total, err := s.ListNotices(ctx, 1, 20, notices.KindBanner)
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("ListNotices(banner): len=%d total=%d err=%v", len(items), total, err)
	}
	items, total, err = s.ListNotices(ctx, 1, 20, notices.KindHero)
	if err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("ListNotices(hero): len=%d total=%d err=%v", len(items), total, err)
	}
	if _, _, err := s.ListNotices(ctx, 1, 20, "bogus"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListNotices(bogus): got %v, want ErrInvalid", err)
	}

	// Update with reprompt increments both Revision and AckVersion.
	updatedIn := valid
	updatedIn.Title = "更新後維護通知"
	updated, err := s.UpdateNotice(ctx, "admin-1", created.ID, 1, updatedIn, true, "notice-update-key-1")
	if err != nil || updated.Revision != 2 || updated.AckVersion != 2 || updated.Title != updatedIn.Title {
		t.Fatalf("UpdateNotice: %+v err=%v", updated, err)
	}
	if _, err := s.UpdateNotice(ctx, "admin-1", created.ID, 1, updatedIn, false, "notice-update-key-2"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale UpdateNotice: got %v, want ErrConflict", err)
	}

	// Delete enforces CAS revision and clears active result.
	if err := s.DeleteNotice(ctx, "admin-1", created.ID, 1, "notice-delete-key-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale DeleteNotice: got %v, want ErrConflict", err)
	}
	if err := s.DeleteNotice(ctx, "admin-1", created.ID, 2, "notice-delete-key-2"); err != nil {
		t.Fatalf("DeleteNotice: %v", err)
	}
	if _, err := s.Notice(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted Notice: got %v, want ErrNotFound", err)
	}
}

func TestNoticeRepositoryLazyNamespaceBootstrapAndMismatchFailClosed(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()

	// Simulate an existing pre-notices database seeded only with friends.
	if _, err := s.db.ExecContext(ctx, "DELETE FROM module_namespaces WHERE namespace_id=?", notices.ModuleID); err != nil {
		t.Fatalf("drop notices namespace: %v", err)
	}

	if _, err := s.Notice(ctx, "missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Notice without namespace: got %v, want ErrNotFound", err)
	}
	if items, total, err := s.ListNotices(ctx, 1, 20, ""); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("ListNotices without namespace: items=%d total=%d err=%v", len(items), total, err)
	}
	if _, _, err := s.ListNotices(ctx, 1, 20, "invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListNotices invalid kind without namespace: got %v, want ErrInvalid", err)
	}
	if active, err := s.ActiveNotices(ctx, time.Now().UTC()); err != nil || len(active) != 0 {
		t.Fatalf("ActiveNotices without namespace: len=%d err=%v", len(active), err)
	}
	valid := NoticeInput{Title: "首則公告", Body: "內容", Kind: notices.KindBanner, Tone: notices.ToneInfo, Scope: notices.ScopeAll, Enabled: true}
	if _, err := s.UpdateNotice(ctx, "admin-1", "missing-id", 1, valid, false, "notice-upd-key-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateNotice without namespace: got %v, want ErrNotFound", err)
	}
	if err := s.DeleteNotice(ctx, "admin-1", "missing-id", 1, "notice-del-key-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteNotice without namespace: got %v, want ErrNotFound", err)
	}

	// Invalid CreateNotice must not bootstrap the namespace.
	if _, err := s.CreateNotice(ctx, "admin-1", NoticeInput{Kind: "bad"}, "notice-bad-key-1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid CreateNotice: got %v, want ErrInvalid", err)
	}
	var nsCount int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM module_namespaces WHERE namespace_id=?", notices.ModuleID).Scan(&nsCount); err != nil || nsCount != 0 {
		t.Fatalf("invalid CreateNotice mutated module_namespaces: count=%d err=%v", nsCount, err)
	}

	// Valid CreateNotice inside caller-owned transaction (BindSQL) atomically bootstraps namespace.
	outer, err := s.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	bound := BindSQL(outer, s.Driver())
	created, err := bound.CreateNotice(ctx, "admin-1", valid, "notice-boot-key-1")
	if err != nil {
		outer.Rollback()
		t.Fatalf("BindSQL CreateNotice: %v", err)
	}
	if err := outer.Commit(); err != nil {
		t.Fatalf("commit outer tx: %v", err)
	}
	active, err := s.ActiveNotices(ctx, time.Now().UTC())
	if err != nil || len(active) != 1 || active[0].ID != created.ID {
		t.Fatalf("ActiveNotices after bootstrap: %+v err=%v", active, err)
	}

	// Corrupted/incompatible namespace definition must fail closed with ErrNotReady.
	if _, err := s.db.ExecContext(ctx, "UPDATE module_namespaces SET version=99 WHERE namespace_id=?", notices.ModuleID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActiveNotices(ctx, time.Now().UTC()); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatalf("mismatched namespace ActiveNotices: got %v, want ErrNotReady", err)
	}
	if _, _, err := s.ListNotices(ctx, 1, 20, ""); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatalf("mismatched namespace ListNotices: got %v, want ErrNotReady", err)
	}
	if _, err := s.CreateNotice(ctx, "admin-1", valid, "notice-boot-key-2"); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatalf("mismatched namespace CreateNotice: got %v, want ErrNotReady", err)
	}
}

func TestNoticePublicAndPrivateSnapshotRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	now := time.Now().UTC()
	future := now.Add(2 * time.Hour)
	past := now.Add(-2 * time.Hour)

	activeNotice, err := s.CreateNotice(ctx, "admin-1", NoticeInput{
		Title: "生效公告", Body: "請閱讀 [說明](/help)", Kind: notices.KindBanner, Tone: notices.ToneAccent, Scope: notices.ScopeAll, Enabled: true, Dismissible: true,
	}, "snap-notice-active")
	if err != nil {
		t.Fatal(err)
	}
	activeNotice, err = s.UpdateNotice(ctx, "admin-1", activeNotice.ID, 1, activeNotice.Input, true, "snap-notice-reprompt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNotice(ctx, "admin-1", NoticeInput{
		Title: "停用公告", Body: "不應公開", Kind: notices.KindBanner, Tone: notices.ToneInfo, Scope: notices.ScopeAll, Enabled: false,
	}, "snap-notice-disabled"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNotice(ctx, "admin-1", NoticeInput{
		Title: "未來公告", Body: "尚未生效", Kind: notices.KindHero, Tone: notices.ToneInfo, Scope: notices.ScopeHome, Enabled: true, StartAt: &future,
	}, "snap-notice-future"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNotice(ctx, "admin-1", NoticeInput{
		Title: "過期公告", Body: "已結束", Kind: notices.KindBanner, Tone: notices.ToneInfo, Scope: notices.ScopeAll, Enabled: true, EndAt: &past,
	}, "snap-notice-expired"); err != nil {
		t.Fatal(err)
	}

	pub, err := s.ExportSnapshot(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(pub.Modules) != 0 {
		t.Fatalf("public snapshot leaked modules: %+v", pub.Modules)
	}
	if len(pub.Notices) != 1 || pub.Notices[0].ID != activeNotice.ID || pub.Notices[0].AckVersion != 2 || pub.Notices[0].Revision != 2 {
		t.Fatalf("public snapshot notices mismatch: %+v", pub.Notices)
	}

	// Import public snapshot into a fresh store lacking the notices namespace row.
	target := testStore(t)
	if _, err := target.db.ExecContext(ctx, "DELETE FROM module_namespaces WHERE namespace_id=?", notices.ModuleID); err != nil {
		t.Fatal(err)
	}
	if _, err := target.ImportSnapshot(ctx, pub); err != nil {
		t.Fatalf("ImportSnapshot(public): %v", err)
	}
	restored, err := target.ActiveNotices(ctx, time.Now().UTC())
	if err != nil || len(restored) != 1 || restored[0].ID != activeNotice.ID || restored[0].AckVersion != 2 {
		t.Fatalf("restored public notices mismatch: %+v err=%v", restored, err)
	}

	// Reject duplicate notice IDs in snapshot.Notices.
	dup := pub
	dup.Source = "dup-test"
	dup.Notices = []Notice{activeNotice, activeNotice}
	dup.Checksum = ContentFingerprint(dup)
	if _, err := testStore(t).ImportSnapshot(ctx, dup); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate notice snapshot: got %v, want ErrInvalid", err)
	}

	// Private export keeps lossless notices in snapshot.Modules and omits snapshot.Notices.
	priv, err := s.ExportSnapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(priv.Notices) != 0 {
		t.Fatalf("private snapshot should store notices in Modules, got %d top-level", len(priv.Notices))
	}
	foundModule := false
	for _, m := range priv.Modules {
		if m.Definition.ID == notices.ModuleID {
			foundModule = true
			if len(m.Records) != 4 {
				t.Fatalf("private notices records = %d, want 4", len(m.Records))
			}
		}
	}
	if !foundModule {
		t.Fatal("private snapshot missing notices module")
	}

	// Reject ambiguous snapshot containing both snapshot.Notices and notices module records.
	ambiguous := priv
	ambiguous.Source = "ambiguous-test"
	ambiguous.Notices = []Notice{activeNotice}
	ambiguous.Checksum = ContentFingerprint(ambiguous)
	if _, err := testStore(t).ImportSnapshot(ctx, ambiguous); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ambiguous notice snapshot: got %v, want ErrInvalid", err)
	}
}
