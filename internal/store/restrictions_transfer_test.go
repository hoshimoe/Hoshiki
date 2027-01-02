package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestPrivateSnapshotKeepsRestrictionDeadlines(t *testing.T) {
	src, dst := testStore(t), testStore(t)
	ctx := t.Context()
	timed := addAccessMember(t, src, "timed")
	expired := addAccessMember(t, src, "expired")
	until := time.Now().UTC().Add(24 * time.Hour)
	past := until.Add(-48 * time.Hour)
	if _, err := src.SetMemberRoles(ctx, "owner", timed, 0, []string{"member"}, ID(), true); err != nil {
		t.Fatal(err)
	}
	before, err := src.ExportSnapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{timed, expired} {
		if err := src.RestrictMember(ctx, "former-moderator", id, "reason", until); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.db.ExecContext(ctx, "UPDATE restrictions SET until_time=? WHERE member_id=?", stamp(past), expired); err != nil {
		t.Fatal(err)
	}
	private, err := src.ExportSnapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if private.Checksum == before.Checksum {
		t.Error("restriction changes did not change the snapshot fingerprint")
	}
	if _, err := dst.ImportSnapshot(ctx, private); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]time.Time{timed: until, expired: past} {
		access, err := dst.CanComment(ctx, id)
		if err != nil || access.Restricted != (id == timed) || access.CanComment != (id == expired) {
			t.Errorf("unexpected comment status for %s: %+v %v", id, access, err)
		}
		var actor, when, reason string
		err = dst.db.QueryRowContext(ctx, "SELECT actor,until_time,reason FROM restrictions WHERE member_id=?", id).Scan(&actor, &when, &reason)
		if err != nil || actor != "former-moderator" || when != stamp(want) || reason != "reason" {
			t.Errorf("restriction %s: %q %q %q %v", id, actor, when, reason, err)
		}
	}
	if _, err := src.ImportSnapshot(ctx, private); !errors.Is(err, ErrConflict) {
		t.Fatalf("import into existing members: %v", err)
	}
	if err := dst.UnrestrictMember(ctx, "owner", timed); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.ImportSnapshot(ctx, private); err != nil {
		t.Fatal(err)
	}
	if got, err := dst.CanComment(ctx, timed); err != nil || got.Restricted {
		t.Fatalf("replayed an already lifted restriction: %+v %v", got, err)
	}
}

func TestPrivateSnapshotChecksRestrictionTargets(t *testing.T) {
	ctx := t.Context()
	src, dst := testStore(t), testStore(t)
	member := addAccessMember(t, src, "reader")
	if err := src.RestrictMember(ctx, "moderator", member, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := src.ExportSnapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	original := snapshot.Settings[accessPolicyKey]
	for _, tc := range []struct {
		name   string
		modify func(*accessBackup)
	}{
		{"unknown target", func(b *accessBackup) { b.Restrictions[0].MemberID = "absent" }},
		{"duplicate", func(b *accessBackup) { b.Restrictions = append(b.Restrictions, b.Restrictions[0]) }},
		{"missing deadline", func(b *accessBackup) { b.Restrictions[0].Until = nil }},
		{"invalid deadline", func(b *accessBackup) { v := "not-a-time"; b.Restrictions[0].Until = &v }},
		{"missing actor", func(b *accessBackup) { b.Restrictions[0].Actor = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b accessBackup
			if err := json.Unmarshal(original, &b); err != nil || len(b.Restrictions) != 1 {
				t.Fatalf("private restriction: %v", err)
			}
			tc.modify(&b)
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			snapshot.Settings[accessPolicyKey] = raw
			if _, err := dst.ImportSnapshot(ctx, snapshot); !errors.Is(err, ErrInvalid) {
				t.Fatalf("bad restriction accepted: %v", err)
			}
			if _, err := dst.MemberAccess(ctx, member); !errors.Is(err, ErrNotFound) {
				t.Fatalf("partial import: %v", err)
			}
		})
	}
	snapshot.Settings[accessPolicyKey] = original
	if _, err := dst.ImportSnapshot(ctx, snapshot); err != nil {
		t.Fatalf("valid retry: %v", err)
	}
}
