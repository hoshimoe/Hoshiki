package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
)

const maxAccessExportBytes = 32 << 20
const maxAccessBindings = 100000

type accessBinding struct {
	MemberID string   `json:"member_id"`
	Revision int64    `json:"revision"`
	RoleIDs  []string `json:"role_ids"`
}

// Keep this in the private access envelope: readers that predate
// restrictions reject unknown fields here instead of silently dropping them.
type accessRestriction struct {
	MemberID string `json:"member_id"`
	Reason   string `json:"reason"`
	Actor    string `json:"actor"`
	// An explicit empty value is permanent. A missing value is invalid.
	Until *string `json:"until_time"`
}

type accessBackup struct {
	Policy       AccessPolicy        `json:"policy"`
	Bindings     []accessBinding     `json:"bindings"`
	Restrictions []accessRestriction `json:"restrictions,omitempty"`
}

func (s *Store) exportAccess(ctx context.Context, out *Snapshot, includeRestrictions bool) error {
	bindings, err := s.db.TableExists(ctx, "access_member_bindings")
	if err != nil {
		return err
	}
	roles, err := s.db.TableExists(ctx, "access_member_roles")
	if err != nil {
		return err
	}
	if bindings != roles {
		return ErrInvalid
	}
	policy, err := readAccessPolicy(ctx, s.db)
	if err != nil {
		return err
	}
	// A physical backup can predate roles but still contain restrictions.
	backup := accessBackup{Policy: policy, Bindings: []accessBinding{}}
	if bindings {
		if err := s.exportRoleBindings(ctx, &backup); err != nil {
			return err
		}
	} else if policy.Revision != 1 {
		return ErrInvalid
	}
	if includeRestrictions {
		if err := s.exportRestrictions(ctx, &backup); err != nil {
			return err
		}
		if len(backup.Restrictions) != 0 {
			if _, err := backup.checkMembers(out.Members); err != nil {
				return err
			}
		}
	}
	if len(backup.Bindings) == 0 && len(backup.Restrictions) == 0 {
		var stored int
		err := s.db.QueryRowContext(ctx, "SELECT 1 FROM settings WHERE key=?", accessPolicyKey).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	raw, err := json.Marshal(backup)
	if err != nil {
		return err
	}
	if len(raw) > maxAccessExportBytes {
		return ErrInvalid
	}
	if out.Settings == nil {
		out.Settings = map[string]json.RawMessage{}
	}
	out.Settings[accessPolicyKey] = raw
	return nil
}

func (s *Store) exportRestrictions(ctx context.Context, backup *accessBackup) error {
	rows, err := s.db.QueryContext(ctx, "SELECT member_id,reason,actor,until_time FROM restrictions ORDER BY member_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(backup.Restrictions) == maxAccessBindings {
			return ErrInvalid
		}
		var restriction accessRestriction
		if err := rows.Scan(&restriction.MemberID, &restriction.Reason, &restriction.Actor, &restriction.Until); err != nil {
			return err
		}
		backup.Restrictions = append(backup.Restrictions, restriction)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func (s *Store) exportRoleBindings(ctx context.Context, backup *accessBackup) error {
	byID := backup.Policy.index()
	rows, err := s.db.QueryContext(ctx, `SELECT b.member_id,b.revision,r.role_id FROM access_member_bindings b
LEFT JOIN access_member_roles r ON r.member_id=b.member_id ORDER BY b.member_id,r.role_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var memberID string
		var revision int64
		var role sql.NullString
		if err := rows.Scan(&memberID, &revision, &role); err != nil {
			return err
		}
		if len(backup.Bindings) == 0 || backup.Bindings[len(backup.Bindings)-1].MemberID != memberID {
			if len(backup.Bindings) == maxAccessBindings {
				return ErrInvalid
			}
			backup.Bindings = append(backup.Bindings, accessBinding{memberID, revision, []string{}})
		}
		if role.Valid {
			if _, exists := byID[role.String]; !exists {
				return ErrInvalid
			}
			binding := &backup.Bindings[len(backup.Bindings)-1]
			binding.RoleIDs = append(binding.RoleIDs, role.String)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func prepareAccessImport(ctx context.Context, tx *database.Tx, snapshot Snapshot) (*accessBackup, error) {
	raw, present := snapshot.Settings[accessPolicyKey]
	if !present {
		return nil, nil
	}
	if snapshot.Source != "hoshiki-export" || len(raw) == 0 || len(raw) > maxAccessExportBytes {
		return nil, ErrInvalid
	}
	var existing int
	err := tx.QueryRowContext(ctx, "SELECT 1 WHERE EXISTS(SELECT 1 FROM members) OR EXISTS(SELECT 1 FROM restrictions) OR EXISTS(SELECT 1 FROM settings WHERE key=?)", accessPolicyKey).Scan(&existing)
	if err == nil {
		return nil, ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var backup accessBackup
	var extra any
	if decoder.Decode(&backup) != nil || decoder.Decode(&extra) != io.EOF || len(backup.Bindings) > maxAccessBindings || len(backup.Restrictions) > maxAccessBindings {
		return nil, ErrInvalid
	}
	backup.Policy, err = normalizeAccessPolicy(backup.Policy)
	if err != nil || backup.Policy.Revision == math.MaxInt64 {
		return nil, ErrInvalid
	}
	members, err := backup.checkMembers(snapshot.Members)
	if err != nil {
		return nil, err
	}
	roles := backup.Policy.index()
	for i := range backup.Bindings {
		binding := &backup.Bindings[i]
		if !members[binding.MemberID] || binding.Revision < 1 || binding.Revision == math.MaxInt64 {
			return nil, ErrInvalid
		}
		members[binding.MemberID] = false
		binding.RoleIDs, err = roles.normalizeIDs(binding.RoleIDs)
		if err != nil {
			return nil, err
		}
	}
	return &backup, nil
}

// checkMembers keeps a private export importable. A member can have
// both a restriction and a role binding, validated separately.
func (backup *accessBackup) checkMembers(exported []ExportMember) (map[string]bool, error) {
	members := make(map[string]bool, len(exported))
	for _, member := range exported {
		if member.ID == "" || member.Issuer == "" || member.Subject == "" || members[member.ID] {
			return nil, ErrInvalid
		}
		members[member.ID] = true
	}
	seen := make(map[string]bool, len(backup.Restrictions))
	for _, r := range backup.Restrictions {
		// The moderator may have left. Retain their original attribution.
		_, member := members[r.MemberID]
		if !member || seen[r.MemberID] || r.Actor == "" || len(r.Reason) > 2000 || r.Until == nil {
			return nil, fmt.Errorf("invalid member restriction: %w", ErrInvalid)
		}
		if *r.Until != "" {
			if _, err := time.Parse(time.RFC3339Nano, *r.Until); err != nil {
				return nil, fmt.Errorf("invalid member restriction: %w", ErrInvalid)
			}
		}
		seen[r.MemberID] = true
	}
	return members, nil
}

func restoreAccess(ctx context.Context, tx *database.Tx, backup *accessBackup) error {
	if backup == nil {
		return nil
	}
	if err := writeAccessPolicy(ctx, tx, backup.Policy); err != nil {
		return err
	}
	for _, binding := range backup.Bindings {
		if err := writeMemberRoles(ctx, tx, binding.MemberID, binding.Revision, binding.RoleIDs); err != nil {
			return err
		}
	}
	// Restore the original absolute deadlines, including elapsed ones.
	// Reapplying moderation would hide comments and change notifications.
	for _, r := range backup.Restrictions {
		if _, err := tx.ExecContext(ctx, "INSERT INTO restrictions(member_id,reason,until_time,actor) VALUES(?,?,?,?)", r.MemberID, r.Reason, *r.Until, r.Actor); err != nil {
			return constraint(err)
		}
	}
	return nil
}
