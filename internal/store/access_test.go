package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func addAccessMember(t *testing.T, s *Store, name string) string {
	t.Helper()
	id, err := s.ResolveMember(t.Context(), "https://id.example", name, name)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAccessUnionDefaultAndExplicitEmpty(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	alice := addAccessMember(t, s, "Alice")
	bob := addAccessMember(t, s, "Bob")
	policy, err := s.AccessPolicy(ctx)
	if err != nil || policy.Revision != 1 || !slices.Equal(policy.DefaultRoleIDs, []string{"member"}) {
		t.Fatalf("default policy: %#v %v", policy, err)
	}
	reader, err := s.MemberAccess(ctx, alice)
	if err != nil || reader.Revision != 0 || !reader.Has(PermissionCommentsReply) || reader.Has(PermissionAdminAccess) {
		t.Fatalf("default access: %#v %v", reader, err)
	}
	if _, err := s.MemberAccess(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("phantom member access: %v", err)
	}
	roles := append(policy.Roles, AccessRole{ID: "自訂 發文", Name: "投稿", Permissions: []string{PermissionEntriesCreate}})
	next, err := s.SetAccessPolicy(ctx, "owner", policy.Revision, roles, policy.DefaultRoleIDs, "policy-v2", true)
	if err != nil || next.Revision != 2 {
		t.Fatalf("write policy: %#v %v", next, err)
	}
	if _, err = s.SetMemberRoles(ctx, alice, alice, 0, []string{"admin"}, "self-promote", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member granted themselves admin: %v", err)
	}
	assigned, err := s.SetMemberRoles(ctx, "owner", alice, 0, []string{"自訂 發文", "member", "none"}, "assign-multi", true)
	if err != nil || assigned.Revision != 1 || !assigned.Has(PermissionEntriesCreate) || !assigned.Has(PermissionCommentsReply) || assigned.Has(PermissionAdminAccess) {
		t.Fatalf("role union: %#v %v", assigned, err)
	}
	replayed, err := s.SetMemberRoles(ctx, "owner", alice, 0, []string{"none", "member", "自訂 發文"}, "assign-multi", true)
	if err != nil || replayed.Revision != assigned.Revision || !slices.Equal(replayed.RoleIDs, assigned.RoleIDs) {
		t.Fatalf("order-independent idempotency: %#v %v", replayed, err)
	}
	if _, err = s.SetMemberRoles(ctx, "owner", alice, 0, []string{}, "assign-multi", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("idempotency key allowed a different payload: %v", err)
	}
	empty, err := s.SetMemberRoles(ctx, "owner", bob, 0, []string{}, "assign-empty", true)
	if err != nil || empty.Revision != 1 || len(empty.RoleIDs) != 0 || len(empty.Permissions) != 0 {
		t.Fatalf("explicit empty role binding: %#v %v", empty, err)
	}
	listed, count, err := s.ListMembers(ctx, 1, 20, "", "member")
	if err != nil || count != 1 || len(listed) != 1 || listed[0].Member.ID != alice {
		t.Fatalf("filtered members: %#v %d %v", listed, count, err)
	}
	if _, err = s.SetAccessPolicy(ctx, "owner", 2, policy.Roles, policy.DefaultRoleIDs, "drop-active-role", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("policy removed an assigned role: %v", err)
	}
}

func TestAccessProtectsLastImplicitAndExplicitManager(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	alice := addAccessMember(t, s, "Alice")
	bob := addAccessMember(t, s, "Bob")
	roles := append(DefaultAccessPolicy().Roles,
		AccessRole{ID: "panel", Name: "後臺", Permissions: []string{PermissionAdminAccess}},
		AccessRole{ID: "assigner", Name: "指派", Permissions: []string{PermissionRolesManage}})
	if _, err := s.SetAccessPolicy(ctx, "owner", 1, roles, []string{"assigner", "panel"}, "implicit-managers", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMemberRoles(ctx, alice, alice, 0, []string{}, "remove-one-manager", false); err != nil {
		t.Fatalf("a second implicit manager should remain: %v", err)
	}
	if _, err := s.SetMemberRoles(ctx, "owner", bob, 0, []string{}, "remove-last-manager", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("last implicit manager removed by assignment: %v", err)
	}
	if _, err := s.SetAccessPolicy(ctx, "owner", 2, roles, []string{"member"}, "remove-implicit-policy", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("last implicit manager removed by policy: %v", err)
	}
	if _, err := s.SetMemberRoles(ctx, bob, alice, 1, []string{"admin"}, "over-grant", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated manager over-granted: %v", err)
	}
	if _, err := s.SetMemberRoles(ctx, "owner", alice, 1, []string{"panel", "assigner"}, "explicit-manager", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetAccessPolicy(ctx, "owner", 2, roles, []string{"member"}, "switch-default-back", true); err != nil {
		t.Fatal(err)
	}
	roles[len(roles)-1].Name = "指派管理"
	if _, err := s.SetAccessPolicy(ctx, alice, 3, roles, []string{"member"}, "rename-assignment-role", false); err != nil {
		t.Fatalf("unchanged reader defaults blocked delegated role edits: %v", err)
	}
	if _, err := s.SetAccessPolicy(ctx, alice, 4, roles, []string{"none"}, "remove-reader-default", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegated manager removed defaults outside their authority: %v", err)
	}
	if _, err := s.SetMemberRoles(ctx, "owner", alice, 2, []string{"panel"}, "remove-explicit-manager", true); !errors.Is(err, ErrConflict) {
		t.Fatalf("last explicit union manager removed: %v", err)
	}
}

func TestAccessPrivateSnapshotPreservesBindings(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	alice := addAccessMember(t, s, "Alice")
	bob := addAccessMember(t, s, "Bob")
	if _, err := s.SetMemberRoles(ctx, "owner", alice, 0, []string{"admin"}, "assign-admin", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMemberRoles(ctx, "owner", bob, 0, []string{}, "assign-no-roles", true); err != nil {
		t.Fatal(err)
	}
	public, err := s.ExportSnapshot(ctx, true)
	if err != nil || len(public.Settings[accessPolicyKey]) != 0 || len(public.Members) != 0 {
		t.Fatalf("public snapshot exposed access data: %#v %v", public.Settings, err)
	}
	private, err := s.ExportSnapshot(ctx, false)
	if err != nil || len(private.Settings[accessPolicyKey]) == 0 {
		t.Fatalf("private snapshot access missing: %#v %v", private.Settings, err)
	}
	if _, err = s.ImportSnapshot(ctx, private); !errors.Is(err, ErrConflict) {
		t.Fatalf("populated site let snapshot overwrite roles: %v", err)
	}
	copy := testStore(t)
	if _, err := copy.ImportSnapshot(ctx, private); err != nil {
		t.Fatal(err)
	}
	if _, err := copy.ImportSnapshot(ctx, private); err != nil {
		t.Fatalf("access snapshot replay: %v", err)
	}
	for _, id := range []string{alice, bob} {
		original, err := s.MemberAccess(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := copy.MemberAccess(ctx, id)
		if err != nil || original.Revision != restored.Revision || !slices.Equal(original.RoleIDs, restored.RoleIDs) || !slices.Equal(original.Permissions, restored.Permissions) {
			t.Fatalf("lost access binding: %#v %v", restored, err)
		}
	}
}

func TestDeleteMemberKeepsAnActiveRestriction(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	for name, until := range map[string]time.Time{"Forever": {}, "Tomorrow": time.Now().Add(24 * time.Hour)} {
		id := addAccessMember(t, s, name)
		if err := s.RestrictMember(ctx, "owner", id, "spam", until); err != nil {
			t.Fatal(err)
		}
		if meta, err := s.MemberMetadata(ctx, []string{id}); err != nil || !meta[id].Restricted {
			t.Errorf("%s: not listed as restricted: %+v %v", name, meta[id], err)
		}
		if _, err := s.DeleteMember(ctx, "owner", id, "", ID(), true, false); !errors.Is(err, ErrRestricted) {
			t.Errorf("%s: deleting lifted the restriction: %v", name, err)
		}
		if err := s.UnrestrictMember(ctx, "owner", id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteMember(ctx, "owner", id, "", ID(), true, false); err != nil {
			t.Errorf("%s: deleting after lifting it: %v", name, err)
		}
	}

	past := addAccessMember(t, s, "Past")
	if err := s.RestrictMember(ctx, "owner", past, "spam", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE restrictions SET until_time=? WHERE member_id=?", stamp(time.Now().Add(-time.Hour)), past); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMember(ctx, "owner", past, "", ID(), true, false); err != nil {
		t.Errorf("an expired restriction blocked deletion: %v", err)
	}
}
