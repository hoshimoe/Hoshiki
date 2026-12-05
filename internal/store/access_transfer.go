package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"

	"github.com/hoshimoe/hoshiki/internal/database"
)

const maxAccessExportBytes = 32 << 20
const maxAccessBindings = 100000

type accessBinding struct {
	MemberID string   `json:"member_id"`
	Revision int64    `json:"revision"`
	RoleIDs  []string `json:"role_ids"`
}

type accessBackup struct {
	Policy   AccessPolicy    `json:"policy"`
	Bindings []accessBinding `json:"bindings"`
}

func (s *Store) exportAccess(ctx context.Context, out *Snapshot) error {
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
	if !bindings {
		// Physical SQLite backups created before role support can still be restored.
		if policy.Revision != 1 {
			return ErrInvalid
		}
		return nil
	}
	backup := accessBackup{Policy: policy, Bindings: []accessBinding{}}
	byID := policy.index()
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
	if err := rows.Close(); err != nil {
		return err
	}
	if len(backup.Bindings) == 0 {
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

func prepareAccessImport(ctx context.Context, tx *database.Tx, snapshot Snapshot) (*accessBackup, error) {
	raw, present := snapshot.Settings[accessPolicyKey]
	if !present {
		return nil, nil
	}
	if snapshot.Source != "hoshiki-export" || len(raw) == 0 || len(raw) > maxAccessExportBytes {
		return nil, ErrInvalid
	}
	var existing int
	err := tx.QueryRowContext(ctx, "SELECT 1 WHERE EXISTS(SELECT 1 FROM members) OR EXISTS(SELECT 1 FROM settings WHERE key=?)", accessPolicyKey).Scan(&existing)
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
	if decoder.Decode(&backup) != nil || decoder.Decode(&extra) != io.EOF || len(backup.Bindings) > maxAccessBindings {
		return nil, ErrInvalid
	}
	backup.Policy, err = normalizeAccessPolicy(backup.Policy)
	if err != nil || backup.Policy.Revision == math.MaxInt64 {
		return nil, ErrInvalid
	}
	members := make(map[string]bool, len(snapshot.Members))
	for _, member := range snapshot.Members {
		if member.ID == "" || member.Issuer == "" || member.Subject == "" || members[member.ID] {
			return nil, ErrInvalid
		}
		members[member.ID] = true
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
	return nil
}
