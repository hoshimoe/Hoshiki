package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hoshimoe/hoshiki/permissions"
)

var photoPermissions = []permissions.Definition{{ID: "photos.read", Title: "查看相片"}, {ID: "photos.manage", Title: "管理相片"}}

func configurePhotoPermissions(t *testing.T, s *Store) {
	t.Helper()
	if err := s.ConfigurePermissions(photoPermissions); err != nil {
		t.Fatal(err)
	}
}

func addPhotoRoles(t *testing.T, s *Store) AccessPolicy {
	t.Helper()
	policy, err := s.AccessPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	roles := append(policy.Roles,
		AccessRole{ID: "photos", Name: "相片讀者", Permissions: []string{"photos.read"}},
		AccessRole{ID: "delegated", Name: "角色管理", Permissions: []string{PermissionAdminAccess, PermissionRolesManage}},
	)
	policy, err = s.SetAccessPolicy(t.Context(), "owner", policy.Revision, roles, policy.DefaultRoleIDs, ID(), true)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestPermissionCatalogIsolationImmutableAndConcurrentConfiguration(t *testing.T) {
	s := testStore(t)
	peer := WrapSQL(s.DB(), s.Driver())
	for _, defs := range [][]permissions.Definition{
		{{ID: "Upper.read", Title: "Bad"}},
		{{ID: "photos.read", Title: ""}},
		{{ID: "photos.read", Title: " padded "}},
		{{ID: "photos.read", Title: "line\nbreak"}},
		{{ID: "photos.read", Title: strings.Repeat("x", 201)}},
		{{ID: "photos.read", Title: string([]byte{0xff})}},
		{{ID: PermissionAdminAccess, Title: "Override"}},
		{{ID: "photos.read", Title: "First"}, {ID: "photos.read", Title: "Duplicate"}},
	} {
		if err := s.ConfigurePermissions(defs); !errors.Is(err, permissions.ErrInvalid) {
			t.Fatal("invalid catalog accepted", defs, err)
		}
	}
	input := slices.Clone(photoPermissions)
	if err := s.ConfigurePermissions(input); err != nil {
		t.Fatal(err)
	}
	input[0].ID = "mutated"
	var group sync.WaitGroup
	results := make(chan error, 8)
	for range 8 {
		group.Go(func() {
			results <- s.ConfigurePermissions([]permissions.Definition{photoPermissions[1], photoPermissions[0]})
		})
	}
	group.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal("same catalog is not idempotent", err)
		}
	}
	catalog := s.PermissionCatalog()
	if len(catalog) != len(PermissionCatalog())+2 || catalog[len(catalog)-1].ID != "photos.read" {
		t.Fatal("custom catalog missing or unordered", catalog)
	}
	catalog[0].ID = "mutated"
	if s.PermissionCatalog()[0].ID != PermissionAdminAccess {
		t.Fatal("returned catalog aliases internal memory")
	}
	if err := peer.ConfigurePermissions([]permissions.Definition{{ID: "notes.write", Title: "寫筆記"}}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(peer.activePermissionIDs(), "photos.read") || slices.Contains(s.activePermissionIDs(), "notes.write") {
		t.Fatal("permission catalogs leaked between instances sharing one SQL pool")
	}
	if err := s.ConfigurePermissions(nil); !errors.Is(err, permissions.ErrConflict) {
		t.Fatal("active catalog changed after configuration", err)
	}
	if len(PermissionCatalog()) != 15 {
		t.Fatal("legacy built-in catalog was changed")
	}
}

func TestCustomPermissionsGrantDormancyReactivationAndNoEscalation(t *testing.T) {
	s := testStore(t)
	configurePhotoPermissions(t, s)
	policy := addPhotoRoles(t, s)
	reader := addAccessMember(t, s, "photo-reader")
	manager := addAccessMember(t, s, "role-manager")
	assignmentKey := ID()
	if _, err := s.SetMemberRoles(t.Context(), "owner", reader, 0, []string{"photos"}, assignmentKey, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMemberRoles(t.Context(), "owner", manager, 0, []string{"delegated"}, ID(), true); err != nil {
		t.Fatal(err)
	}
	access, err := s.MemberAccess(t.Context(), reader)
	if err != nil || !access.Has("photos.read") {
		t.Fatal("registered permission did not become effective", access, err)
	}
	unknown := append(slices.Clone(policy.Roles), AccessRole{ID: "unknown", Name: "Unknown", Permissions: []string{"unregistered.read"}})
	if _, err := s.SetAccessPolicy(t.Context(), "owner", policy.Revision, unknown, policy.DefaultRoleIDs, ID(), true); !errors.Is(err, ErrInvalid) {
		t.Fatal("unregistered new grant accepted", err)
	}
	if _, err := s.SetMemberRoles(t.Context(), manager, manager, 1, []string{"delegated", "photos"}, ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatal("delegated manager acquired a permission they lack", err)
	}
	selfGrant := make([]AccessRole, len(policy.Roles))
	copy(selfGrant, policy.Roles)
	for i := range selfGrant {
		if selfGrant[i].ID == "delegated" {
			selfGrant[i].Permissions = append(slices.Clone(selfGrant[i].Permissions), "photos.read")
		}
	}
	if _, err := s.SetAccessPolicy(t.Context(), manager, policy.Revision, selfGrant, policy.DefaultRoleIDs, ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatal("delegated manager added a custom permission to their own role", err)
	}
	// A distinct store models restarting with the photo module disabled. The
	// database and role grants survive, but its active catalog excludes photos.
	dormant := WrapSQL(s.DB(), s.Driver())
	if err := dormant.ConfigurePermissions(nil); err != nil {
		t.Fatal(err)
	}
	access, err = dormant.MemberAccess(t.Context(), reader)
	if err != nil || access.Has("photos.read") || !slices.Equal(access.RoleIDs, []string{"photos"}) {
		t.Fatal("disabled permission remains effective or membership lost", access, err)
	}
	listed, _, err := dormant.ListMembers(t.Context(), 1, 100, "", "photos")
	if err != nil || len(listed) != 1 || listed[0].Has("photos.read") {
		t.Fatal("member list exposed a dormant permission as active", listed, err)
	}
	replayed, err := dormant.SetMemberRoles(t.Context(), "owner", reader, 0, []string{"photos"}, assignmentKey, true)
	if err != nil || replayed.Has("photos.read") {
		t.Fatal("assignment receipt resurrected a dormant permission", replayed, err)
	}
	retained, err := dormant.AccessPolicy(t.Context())
	if err != nil || !slices.Contains(retained.index()["photos"].Permissions, "photos.read") {
		t.Fatal("stopping a module erased role grants", retained, err)
	}
	for i := range retained.Roles {
		if retained.Roles[i].ID == "photos" {
			retained.Roles[i].Name = "保留的相片角色"
		}
	}
	if _, err := dormant.SetAccessPolicy(t.Context(), "owner", retained.Revision, retained.Roles, retained.DefaultRoleIDs, ID(), true); err != nil {
		t.Fatal("owner could not save a role retaining dormant grants", err)
	}
	if _, err := dormant.SetMemberRoles(t.Context(), manager, manager, 1, []string{"delegated", "photos"}, ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatal("delegated manager staged a dormant grant for later reactivation", err)
	}
	retained, _ = dormant.AccessPolicy(t.Context())
	copyGrant := append(slices.Clone(retained.Roles), AccessRole{ID: "copied", Name: "Copied", Permissions: []string{"photos.read"}})
	if _, err := dormant.SetAccessPolicy(t.Context(), "owner", retained.Revision, copyGrant, retained.DefaultRoleIDs, ID(), true); !errors.Is(err, ErrInvalid) {
		t.Fatal("dormant grant copied into a new role", err)
	}
	if _, err := dormant.SetAccessPolicy(t.Context(), manager, retained.Revision, retained.Roles, []string{"photos"}, ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatal("delegated manager staged dormant default privileges", err)
	}
	reenabled := WrapSQL(s.DB(), s.Driver())
	configurePhotoPermissions(t, reenabled)
	access, err = reenabled.MemberAccess(t.Context(), reader)
	if err != nil || !access.Has("photos.read") {
		t.Fatal("reactivation did not restore retained grants", access, err)
	}
}

func TestCustomPermissionBackupPreservesUnknownInactiveGrants(t *testing.T) {
	s := testStore(t)
	configurePhotoPermissions(t, s)
	addPhotoRoles(t, s)
	member := addAccessMember(t, s, "archive-reader")
	if _, err := s.SetMemberRoles(t.Context(), "owner", member, 0, []string{"photos"}, ID(), true); err != nil {
		t.Fatal(err)
	}
	backup, err := s.ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var archived accessBackup
	if err := json.Unmarshal(backup.Settings[accessPolicyKey], &archived); err != nil {
		t.Fatal(err)
	}
	for i := range archived.Policy.Roles {
		if archived.Policy.Roles[i].ID == "photos" {
			archived.Policy.Roles[i].Permissions = append(archived.Policy.Roles[i].Permissions, "future.read")
		}
	}
	backup.Settings[accessPolicyKey], err = json.Marshal(archived)
	if err != nil {
		t.Fatal(err)
	}
	target := testStore(t)
	if err := target.ConfigurePermissions(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := target.ImportSnapshot(t.Context(), backup); err != nil {
		t.Fatal("portable import discarded or rejected inactive grants", err)
	}
	policy, err := target.AccessPolicy(t.Context())
	if err != nil || !slices.Equal(policy.index()["photos"].Permissions, []string{"future.read", "photos.read"}) {
		t.Fatal("unknown syntax-valid grant lost", policy, err)
	}
	access, err := target.MemberAccess(t.Context(), member)
	if err != nil || len(access.Permissions) != 0 {
		t.Fatal("import activated unregistered permissions", access, err)
	}
	again, err := target.ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var preserved accessBackup
	if err := json.Unmarshal(again.Settings[accessPolicyKey], &preserved); err != nil || !reflect.DeepEqual(policy, preserved.Policy) {
		t.Fatal("re-export changed inactive grants", err)
	}
	reenabled := WrapSQL(target.DB(), target.Driver())
	if err := reenabled.ConfigurePermissions(append(slices.Clone(photoPermissions), permissions.Definition{ID: "future.read", Title: "Future reader"})); err != nil {
		t.Fatal(err)
	}
	access, err = reenabled.MemberAccess(t.Context(), member)
	if err != nil || !access.Has("photos.read") || !access.Has("future.read") {
		t.Fatal("installing definitions did not reactivate preserved imported grants", access, err)
	}
	for i := range archived.Policy.Roles {
		if archived.Policy.Roles[i].ID == "photos" {
			archived.Policy.Roles[i].Permissions = []string{"Not valid!"}
		}
	}
	backup.Settings[accessPolicyKey], _ = json.Marshal(archived)
	malformedTarget := testStore(t)
	if _, err := malformedTarget.ImportSnapshot(t.Context(), backup); !errors.Is(err, ErrInvalid) {
		t.Fatal("malformed grant imported", err)
	}
	if _, err := malformedTarget.MemberAccess(t.Context(), member); !errors.Is(err, ErrNotFound) {
		t.Fatal("failed import partially committed members", err)
	}
}

func TestCustomPermissionWithTxAndExplicitBindSQLCatalog(t *testing.T) {
	s := testStore(t)
	configurePhotoPermissions(t, s)
	addPhotoRoles(t, s)
	member := addAccessMember(t, s, "bound-reader")
	outer, err := s.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	bound := s.WithTx(outer)
	if !reflect.DeepEqual(bound.PermissionCatalog(), s.PermissionCatalog()) {
		t.Fatal("WithTx lost the configured catalog")
	}
	if err := bound.ConfigurePermissions(nil); !errors.Is(err, permissions.ErrConflict) {
		t.Fatal("bound store changed inherited catalog", err)
	}
	if _, err := bound.SetMemberRoles(t.Context(), "owner", member, 0, []string{"photos"}, ID(), true); err != nil {
		t.Fatal(err)
	}
	access, err := bound.MemberAccess(t.Context(), member)
	if err != nil || !access.Has("photos.read") {
		t.Fatal("bound transaction lost effective custom permissions", access, err)
	}
	explicit := BindSQL(outer, s.Driver())
	configurePhotoPermissions(t, explicit)
	access, err = explicit.MemberAccess(t.Context(), member)
	if err != nil || !access.Has("photos.read") {
		t.Fatal("explicitly configured BindSQL lost catalog", access, err)
	}
	if err := outer.Rollback(); err != nil {
		t.Fatal(err)
	}
	access, err = s.MemberAccess(t.Context(), member)
	if err != nil || access.Has("photos.read") || access.Revision != 0 {
		t.Fatal("bound assignment committed outside caller transaction", access, err)
	}
}
