package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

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
		like := containing(query)
		from += " AND (m.id=? OR LOWER(m.display_name) LIKE LOWER(?) ESCAPE '!' OR LOWER(m.subject) LIKE LOWER(?) ESCAPE '!' OR EXISTS(SELECT 1 FROM notification_preferences np WHERE np.member_id=m.id AND LOWER(np.email) LIKE LOWER(?) ESCAPE '!'))"
		args = append(args, query, like, like, like)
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
			return MemberAccess{}, ErrLastRoleManager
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

var _ MemberManagementRepository = (*Store)(nil)

func (s *Store) MemberMetadata(ctx context.Context, memberIDs []string) (map[string]MemberAdminMeta, error) {
	result := make(map[string]MemberAdminMeta, len(memberIDs))
	if len(memberIDs) == 0 {
		return result, nil
	}
	args := make([]any, 0, len(memberIDs))
	for _, id := range memberIDs {
		if id != "" {
			args = append(args, id)
		}
	}
	if len(args) == 0 {
		return result, nil
	}
	placeholders := strings.Repeat("?,", len(args)-1) + "?"
	rows, err := s.db.QueryContext(ctx, `SELECT m.id,m.issuer,m.subject,m.created_at,coalesce(np.email,''),coalesce(np.verified,0),r.until_time
FROM members m
LEFT JOIN notification_preferences np ON np.member_id=m.id
LEFT JOIN restrictions r ON r.member_id=m.id
WHERE m.id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	currentTime := time.Now()
	for rows.Next() {
		var id, issuer, subject, created, email string
		var until sql.NullString
		var verified bool
		if err = rows.Scan(&id, &issuer, &subject, &created, &email, &verified, &until); err != nil {
			rows.Close()
			return nil, err
		}
		meta := MemberAdminMeta{
			Issuer:        issuer,
			Subject:       subject,
			Email:         email,
			EmailVerified: verified,
			CreatedAt:     parseTime(created),
		}
		meta.Restricted = until.Valid && restrictionActive(until.String, currentTime)
		result[id] = meta
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if entryRows, err := s.db.QueryContext(ctx, "SELECT author_id,count(*) FROM entries WHERE author_id IN ("+placeholders+") GROUP BY author_id", args...); err == nil {
		for entryRows.Next() {
			var id string
			var count int
			if entryRows.Scan(&id, &count) == nil {
				meta := result[id]
				meta.PostCount = count
				result[id] = meta
			}
		}
		_ = entryRows.Close()
	}
	if commentRows, err := s.db.QueryContext(ctx, "SELECT member_id,count(*) FROM comments WHERE member_id IN ("+placeholders+") GROUP BY member_id", args...); err == nil {
		for commentRows.Next() {
			var id string
			var count int
			if commentRows.Scan(&id, &count) == nil {
				meta := result[id]
				meta.CommentCount = count
				result[id] = meta
			}
		}
		_ = commentRows.Close()
	}
	return result, nil
}

// restrictionActive reads restrictions.until_time, where an empty value means the
// restriction has no end.
func restrictionActive(until string, at time.Time) bool {
	return until == "" || parseTime(until).After(at)
}

func (s *Store) DeleteMember(ctx context.Context, actor, targetID, transferToID, key string, owner, targetIsOwner bool) (MemberDeleteResult, error) {
	targetID = strings.TrimSpace(targetID)
	transferToID = strings.TrimSpace(transferToID)
	if targetID == "" {
		return MemberDeleteResult{}, ErrInvalid
	}
	if targetID == actor {
		return MemberDeleteResult{}, ErrSelfDelete
	}
	if targetIsOwner {
		return MemberDeleteResult{}, ErrOwnerProtected
	}
	if transferToID == targetID {
		return MemberDeleteResult{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MemberDeleteResult{}, err
	}
	defer tx.Rollback()
	policy, err := readAccessPolicy(ctx, tx)
	if err != nil {
		return MemberDeleteResult{}, err
	}
	catalog := s.activePermissionIDs()
	actorPermissions, err := validateAccessActor(ctx, tx, policy, actor, owner, catalog)
	if err != nil {
		return MemberDeleteResult{}, err
	}
	input := struct {
		TargetID     string
		TransferToID string
	}{targetID, transferToID}
	var saved MemberDeleteResult
	if found, err := replay(ctx, tx, actor, "access.member.delete", key, input, &saved); err != nil || found {
		return saved, err
	}
	target, err := memberAccess(ctx, tx, policy, targetID, catalog)
	if err != nil {
		return MemberDeleteResult{}, err
	}
	roles := policy.index()
	if !owner && !permissionSubset(roles.grants(target.RoleIDs), actorPermissions) {
		return MemberDeleteResult{}, ErrForbidden
	}
	// Signing in again creates a new member, so deleting this one would lift the
	// restriction. Whoever wants that has to lift it knowingly first.
	var until string
	err = tx.QueryRowContext(ctx, "SELECT until_time FROM restrictions WHERE member_id=?", targetID).Scan(&until)
	if err == nil && restrictionActive(until, time.Now()) {
		return MemberDeleteResult{}, ErrRestricted
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MemberDeleteResult{}, err
	}
	transferName := ""
	if transferToID != "" {
		err = tx.QueryRowContext(ctx, "SELECT display_name FROM members WHERE id=?", transferToID).Scan(&transferName)
		if err != nil {
			return MemberDeleteResult{}, notFound(err)
		}
	}
	res := MemberDeleteResult{ID: targetID, TransferredTo: transferToID}
	// Clean up member-scoped sessions, preferences, restrictions and notifications.
	for _, stmt := range []struct {
		query string
		arg   string
	}{
		{"DELETE FROM auth_sessions WHERE member_id=?", targetID},
		{"DELETE FROM restrictions WHERE member_id=?", targetID},
		{"DELETE FROM notification_requests WHERE member_id=?", targetID},
		{"UPDATE notification_outbox SET status='cancelled',token='',recipient='' WHERE member_id=? AND status IN ('pending','sending')", targetID},
		{"DELETE FROM notification_preferences WHERE member_id=?", targetID},
		{"DELETE FROM member_avatars WHERE member_id=?", targetID},
		{"DELETE FROM member_profile_preferences WHERE member_id=?", targetID},
		{"DELETE FROM emote_pack_names WHERE scope=?", "member:" + targetID},
	} {
		if _, err = tx.ExecContext(ctx, stmt.query, stmt.arg); err != nil {
			return MemberDeleteResult{}, err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE emotes SET status='deleted',owner_id='' WHERE owner_id=? AND site_owned=0", targetID); err != nil {
		return MemberDeleteResult{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE emotes SET owner_id='' WHERE owner_id=? AND site_owned=1", targetID); err != nil {
		return MemberDeleteResult{}, err
	}
	if transferToID != "" {
		if r, err := tx.ExecContext(ctx, "UPDATE entries SET author_id=?,author_name=? WHERE author_id=?", transferToID, transferName, targetID); err != nil {
			return MemberDeleteResult{}, err
		} else {
			res.EntriesAffected, _ = r.RowsAffected()
		}
		// Update author_name inside entry_revisions JSON belonging to entries transferred to transferToID.
		if revRows, err := tx.QueryContext(ctx, "SELECT id,input FROM entry_revisions WHERE author_id=?", targetID); err == nil {
			type revPatch struct {
				id, raw string
			}
			var patches []revPatch
			for revRows.Next() {
				var p revPatch
				if revRows.Scan(&p.id, &p.raw) == nil {
					patches = append(patches, p)
				}
			}
			_ = revRows.Close()
			for _, p := range patches {
				var doc map[string]any
				if json.Unmarshal([]byte(p.raw), &doc) == nil {
					doc["author_name"] = transferName
					if updated, err := json.Marshal(doc); err == nil {
						if _, err = tx.ExecContext(ctx, "UPDATE entry_revisions SET author_id=?,input=? WHERE id=?", transferToID, string(updated), p.id); err != nil {
							return MemberDeleteResult{}, err
						}
						continue
					}
				}
				if _, err = tx.ExecContext(ctx, "UPDATE entry_revisions SET author_id=? WHERE id=?", transferToID, p.id); err != nil {
					return MemberDeleteResult{}, err
				}
			}
		} else {
			return MemberDeleteResult{}, err
		}
		if r, err := tx.ExecContext(ctx, "UPDATE comments SET member_id=? WHERE member_id=?", transferToID, targetID); err != nil {
			return MemberDeleteResult{}, err
		} else {
			res.CommentsAffected, _ = r.RowsAffected()
		}
		if r, err := tx.ExecContext(ctx, "UPDATE media SET created_by=? WHERE created_by=?", transferToID, targetID); err != nil {
			return MemberDeleteResult{}, err
		} else {
			res.MediaAffected, _ = r.RowsAffected()
		}
	} else {
		if r, err := tx.ExecContext(ctx, "UPDATE entries SET author_id='' WHERE author_id=?", targetID); err != nil {
			return MemberDeleteResult{}, err
		} else {
			res.EntriesAffected, _ = r.RowsAffected()
		}
		if _, err = tx.ExecContext(ctx, "UPDATE entry_revisions SET author_id='' WHERE author_id=?", targetID); err != nil {
			return MemberDeleteResult{}, err
		}
		if r, err := tx.ExecContext(ctx, "UPDATE comments SET member_id='' WHERE member_id=?", targetID); err != nil {
			return MemberDeleteResult{}, err
		} else {
			res.CommentsAffected, _ = r.RowsAffected()
		}
		if r, err := tx.ExecContext(ctx, "UPDATE media SET created_by='' WHERE created_by=?", targetID); err != nil {
			return MemberDeleteResult{}, err
		} else {
			res.MediaAffected, _ = r.RowsAffected()
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM members WHERE id=?", targetID); err != nil {
		return MemberDeleteResult{}, err
	}
	if roleManager(target.Permissions) {
		manager, err := hasAccessManager(ctx, tx, policy)
		if err != nil {
			return MemberDeleteResult{}, err
		}
		if !manager {
			return MemberDeleteResult{}, ErrLastRoleManager
		}
	}
	if err = audit(ctx, tx, actor, "access.member.delete", targetID, transferToID); err != nil {
		return MemberDeleteResult{}, err
	}
	if err = remember(ctx, tx, actor, "access.member.delete", key, input, res); err != nil {
		return MemberDeleteResult{}, err
	}
	return res, tx.Commit()
}
