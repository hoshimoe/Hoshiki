package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/database"
)

const accessPolicyKey = "access_policy"

const accessSchema = `
CREATE TABLE IF NOT EXISTS access_member_bindings (
member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
revision INTEGER NOT NULL CHECK(revision > 0));
CREATE TABLE IF NOT EXISTS access_member_roles (
member_id TEXT NOT NULL REFERENCES access_member_bindings(member_id) ON DELETE CASCADE,
role_id TEXT NOT NULL, PRIMARY KEY(member_id,role_id));
CREATE INDEX IF NOT EXISTS access_roles_members ON access_member_roles(role_id,member_id);`

var _ AccessRepository = (*Store)(nil)

func (s *Store) AccessPolicy(ctx context.Context) (AccessPolicy, error) {
	return readAccessPolicy(ctx, s.db)
}

func readAccessPolicy(ctx context.Context, q querier) (AccessPolicy, error) {
	var value string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", accessPolicyKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAccessPolicy(), nil
	}
	if err != nil {
		return AccessPolicy{}, err
	}
	var policy AccessPolicy
	if err := json.Unmarshal([]byte(value), &policy); err != nil {
		return AccessPolicy{}, err
	}
	return normalizeAccessPolicy(policy)
}

func writeAccessPolicy(ctx context.Context, tx *database.Tx, policy AccessPolicy) error {
	value, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, accessPolicyKey, string(value))
	return err
}

const accessMembersFrom = ` FROM members m LEFT JOIN access_member_bindings b ON b.member_id=m.id`
const accessMembersFields = `SELECT m.id,m.issuer,m.subject,m.display_name,m.public_key,coalesce(b.revision,0)`

func scanAccessMember(row scanner) (MemberAccess, error) {
	var value MemberAccess
	m := &value.Member
	err := row.Scan(&m.ID, &m.Issuer, &m.Subject, &m.DisplayName, &m.PublicKey, &value.Revision)
	return value, notFound(err)
}

func (s *Store) MemberAccess(ctx context.Context, memberID string) (MemberAccess, error) {
	tx, err := s.db.BeginSnapshot(ctx)
	if err != nil {
		return MemberAccess{}, err
	}
	defer tx.Rollback()
	policy, err := readAccessPolicy(ctx, tx)
	if err != nil {
		return MemberAccess{}, err
	}
	result, err := memberAccess(ctx, tx, policy, memberID, s.activePermissionIDs())
	if err != nil {
		return MemberAccess{}, err
	}
	return result, tx.Commit()
}

func memberAccess(ctx context.Context, tx *database.Tx, policy AccessPolicy, memberID string, catalog []string) (MemberAccess, error) {
	value, err := scanAccessMember(tx.QueryRowContext(ctx, accessMembersFields+accessMembersFrom+" WHERE m.id=?", memberID))
	if err != nil {
		return MemberAccess{}, err
	}
	rows := []MemberAccess{value}
	err = hydrateMemberAccess(ctx, tx, policy, rows, catalog)
	return rows[0], err
}

func hydrateMemberAccess(ctx context.Context, tx *database.Tx, policy AccessPolicy, members []MemberAccess, catalog []string) error {
	roles := policy.index()
	indexed := make(map[string]*MemberAccess, len(members))
	args := make([]any, 0, len(members))
	for i := range members {
		member := &members[i]
		member.RoleIDs = []string{}
		member.PolicyRevision = policy.Revision
		if member.Revision == 0 {
			member.RoleIDs = append(member.RoleIDs, policy.DefaultRoleIDs...)
			continue
		}
		indexed[member.Member.ID] = member
		args = append(args, member.Member.ID)
	}
	if len(args) != 0 {
		placeholders := strings.Repeat("?,", len(args)-1) + "?"
		rows, err := tx.QueryContext(ctx, "SELECT member_id,role_id FROM access_member_roles WHERE member_id IN ("+placeholders+") ORDER BY member_id,role_id", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, role string
			if err = rows.Scan(&id, &role); err != nil {
				return err
			}
			if _, exists := roles[role]; !exists {
				return ErrInvalid
			}
			member := indexed[id]
			member.RoleIDs = append(member.RoleIDs, role)
		}
		if err = rows.Err(); err != nil {
			return err
		}
	}
	for i := range members {
		members[i].Permissions = roles.permissions(members[i].RoleIDs, catalog)
	}
	return nil
}

func (s *Store) ListMembers(ctx context.Context, page, limit int, query, role string) ([]MemberAccess, int, error) {
	if len(query) > 512 {
		return nil, 0, ErrInvalid
	}
	tx, err := s.db.BeginSnapshot(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	policy, err := readAccessPolicy(ctx, tx)
	if err != nil {
		return nil, 0, err
	}
	from := accessMembersFrom + " WHERE 1=1"
	args := []any{}
	if query = strings.TrimSpace(query); query != "" {
		from += " AND (m.id=? OR LOWER(m.display_name) LIKE LOWER(?) ESCAPE '!')"
		args = append(args, query, containing(query))
	}
	if role != "" {
		if _, exists := policy.index()[role]; !exists {
			return nil, 0, ErrInvalid
		}
		from += " AND (EXISTS(SELECT 1 FROM access_member_roles r WHERE r.member_id=m.id AND r.role_id=?)"
		args = append(args, role)
		if slices.Contains(policy.DefaultRoleIDs, role) {
			from += " OR b.member_id IS NULL"
		}
		from += ")"
	}
	var total int
	if err = tx.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	page, limit = boundedPage(page, limit)
	rows, err := tx.QueryContext(ctx, accessMembersFields+from+" ORDER BY LOWER(m.display_name),m.id LIMIT ? OFFSET ?", append(args, limit, (page-1)*limit)...)
	if err != nil {
		return nil, 0, err
	}
	result := []MemberAccess{}
	for rows.Next() {
		member, err := scanAccessMember(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		result = append(result, member)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, 0, err
	}
	if err = hydrateMemberAccess(ctx, tx, policy, result, s.activePermissionIDs()); err != nil {
		return nil, 0, err
	}
	return result, total, tx.Commit()
}

func validateAccessActor(ctx context.Context, tx *database.Tx, policy AccessPolicy, actor string, owner bool, catalog []string) ([]string, error) {
	if actor == "" {
		return nil, ErrForbidden
	}
	if owner {
		return catalog, nil
	}
	member, err := memberAccess(ctx, tx, policy, actor, catalog)
	if errors.Is(err, ErrNotFound) || (err == nil && !roleManager(member.Permissions)) {
		return nil, ErrForbidden
	}
	return member.Permissions, err
}

func mayEditAccessRoles(previous, updated accessRoles, actor []string) bool {
	for id, old := range previous {
		next, exists := updated[id]
		if exists && old.Name == next.Name && len(old.Permissions) == len(next.Permissions) && permissionSubset(old.Permissions, next.Permissions) {
			continue
		}
		if !permissionSubset(old.Permissions, actor) || !permissionSubset(next.Permissions, actor) {
			return false
		}
	}
	for id, next := range updated {
		if _, exists := previous[id]; !exists && !permissionSubset(next.Permissions, actor) {
			return false
		}
	}
	return true
}

func (s *Store) SetAccessPolicy(ctx context.Context, actor string, expectedRevision int64, roles []AccessRole, defaults []string, key string, owner bool) (AccessPolicy, error) {
	if expectedRevision < 1 || expectedRevision == math.MaxInt64 {
		return AccessPolicy{}, ErrInvalid
	}
	next, err := normalizeAccessPolicy(AccessPolicy{Revision: expectedRevision + 1, Roles: roles, DefaultRoleIDs: defaults})
	if err != nil {
		return AccessPolicy{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AccessPolicy{}, err
	}
	defer tx.Rollback()
	current, err := readAccessPolicy(ctx, tx)
	if err != nil {
		return AccessPolicy{}, err
	}
	catalog := s.activePermissionIDs()
	actorPermissions, err := validateAccessActor(ctx, tx, current, actor, owner, catalog)
	if err != nil {
		return AccessPolicy{}, err
	}
	var saved AccessPolicy
	if found, err := replay(ctx, tx, actor, "access.policy", key, next, &saved); err != nil || found {
		return saved, err
	}
	if current.Revision != expectedRevision {
		return AccessPolicy{}, ErrConflict
	}
	oldRoles, newRoles := current.index(), next.index()
	if !validNewPermissionGrants(oldRoles, newRoles, catalog) {
		return AccessPolicy{}, ErrInvalid
	}
	if !owner && !mayEditAccessRoles(oldRoles, newRoles, actorPermissions) {
		return AccessPolicy{}, ErrForbidden
	}
	if !owner && !slices.Equal(current.DefaultRoleIDs, next.DefaultRoleIDs) &&
		(!permissionSubset(oldRoles.grants(current.DefaultRoleIDs), actorPermissions) ||
			!permissionSubset(newRoles.grants(next.DefaultRoleIDs), actorPermissions)) {
		return AccessPolicy{}, ErrForbidden
	}
	if err = preserveAccessManager(ctx, tx, current, next); err != nil {
		return AccessPolicy{}, err
	}
	if err = writeAccessPolicy(ctx, tx, next); err != nil {
		return AccessPolicy{}, err
	}
	if err = audit(ctx, tx, actor, "access.policy", "site", ""); err != nil {
		return AccessPolicy{}, err
	}
	if err = remember(ctx, tx, actor, "access.policy", key, next, next); err != nil {
		return AccessPolicy{}, err
	}
	return next, tx.Commit()
}

func hasAccessManager(ctx context.Context, tx *database.Tx, policy AccessPolicy) (bool, error) {
	roles := policy.index()
	manager := false
	if roleManager(roles.permissions(policy.DefaultRoleIDs)) {
		var present int
		err := tx.QueryRowContext(ctx, "SELECT 1"+accessMembersFrom+" WHERE b.member_id IS NULL LIMIT 1").Scan(&present)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		manager = err == nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT member_id,role_id FROM access_member_roles ORDER BY member_id,role_id")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var prior string
	var access, manage bool
	for rows.Next() {
		var member, roleID string
		if err = rows.Scan(&member, &roleID); err != nil {
			return false, err
		}
		role, exists := roles[roleID]
		if !exists {
			return false, ErrConflict
		}
		if member != prior {
			prior, access, manage = member, false, false
		}
		access = access || slices.Contains(role.Permissions, PermissionAdminAccess)
		manage = manage || slices.Contains(role.Permissions, PermissionRolesManage)
		manager = manager || (access && manage)
	}
	return manager, rows.Err()
}

func preserveAccessManager(ctx context.Context, tx *database.Tx, before, after AccessPolicy) error {
	oldManager, err := hasAccessManager(ctx, tx, before)
	if err != nil {
		return err
	}
	newManager, err := hasAccessManager(ctx, tx, after)
	if err == nil && oldManager && !newManager {
		return ErrConflict
	}
	return err
}

func writeMemberRoles(ctx context.Context, tx *database.Tx, memberID string, revision int64, roles []string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO access_member_bindings(member_id,revision) VALUES(?,?) ON CONFLICT(member_id) DO UPDATE SET revision=excluded.revision`, memberID, revision); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM access_member_roles WHERE member_id=?", memberID); err != nil {
		return err
	}
	for _, role := range roles {
		if _, err := tx.ExecContext(ctx, "INSERT INTO access_member_roles(member_id,role_id) VALUES(?,?)", memberID, role); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SetMemberRoles(ctx context.Context, actor, memberID string, expectedRevision int64, roleIDs []string, key string, owner bool) (MemberAccess, error) {
	if expectedRevision < 0 || expectedRevision == math.MaxInt64 || memberID == "" {
		return MemberAccess{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MemberAccess{}, err
	}
	defer tx.Rollback()
	policy, err := readAccessPolicy(ctx, tx)
	if err != nil {
		return MemberAccess{}, err
	}
	catalog := s.activePermissionIDs()
	actorPermissions, err := validateAccessActor(ctx, tx, policy, actor, owner, catalog)
	if err != nil {
		return MemberAccess{}, err
	}
	roles := policy.index()
	ids, err := roles.normalizeIDs(roleIDs)
	if err != nil {
		return MemberAccess{}, err
	}
	input := struct {
		MemberID string
		Revision int64
		RoleIDs  []string
	}{memberID, expectedRevision, ids}
	var saved MemberAccess
	if found, err := replay(ctx, tx, actor, "access.member", key, input, &saved); err != nil || found {
		if found && err == nil {
			saved.Permissions = roles.permissions(saved.RoleIDs, catalog)
		}
		return saved, err
	}
	current, err := memberAccess(ctx, tx, policy, memberID, catalog)
	if err != nil {
		return MemberAccess{}, err
	}
	if current.Revision != expectedRevision {
		return MemberAccess{}, ErrConflict
	}
	permissions := roles.permissions(ids, catalog)
	if !owner && (!permissionSubset(roles.grants(current.RoleIDs), actorPermissions) || !permissionSubset(roles.grants(ids), actorPermissions)) {
		return MemberAccess{}, ErrForbidden
	}
	if err = writeMemberRoles(ctx, tx, memberID, expectedRevision+1, ids); err != nil {
		return MemberAccess{}, err
	}
	if roleManager(current.Permissions) && !roleManager(permissions) {
		manager, err := hasAccessManager(ctx, tx, policy)
		if err != nil {
			return MemberAccess{}, err
		}
		if !manager {
			return MemberAccess{}, ErrConflict
		}
	}
	current.Revision++
	current.RoleIDs, current.Permissions = ids, permissions
	if err = audit(ctx, tx, actor, "access.member", memberID, ""); err != nil {
		return MemberAccess{}, err
	}
	if err = remember(ctx, tx, actor, "access.member", key, input, current); err != nil {
		return MemberAccess{}, err
	}
	return current, tx.Commit()
}
