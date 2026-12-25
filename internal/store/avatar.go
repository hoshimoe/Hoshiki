package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const avatarSchema = `CREATE TABLE IF NOT EXISTS member_avatars(member_id TEXT PRIMARY KEY,enabled INTEGER NOT NULL,email_hash TEXT NOT NULL,updated_at TEXT NOT NULL);`

type AvatarPreferences struct {
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
	CanEnable bool   `json:"can_enable"`
	Effective bool   `json:"effective"`
	AvatarURL string `json:"avatar_url,omitempty"`
}

func gravatarHash(email string) string {
	return notificationDigest(strings.ToLower(strings.TrimSpace(email)))
}
func gravatarURL(hash string) string {
	return "https://www.gravatar.com/avatar/" + hash + "?s=80&d=404"
}

func avatarPreferences(ctx context.Context, q querier, memberID string) (AvatarPreferences, error) {
	policy, err := readingPolicy(ctx, q, 7)
	if err != nil {
		return AvatarPreferences{}, err
	}
	pref, err := readNotificationPreferences(ctx, q, memberID)
	if err != nil {
		return AvatarPreferences{}, err
	}
	result := AvatarPreferences{Available: policy.GravatarEnabled, CanEnable: pref.Verified && pref.Email != ""}
	var hash string
	err = q.QueryRowContext(ctx, "SELECT enabled,email_hash FROM member_avatars WHERE member_id=?", memberID).Scan(&result.Enabled, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		result.Enabled = true
		hash = gravatarHash(pref.Email)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	result.Effective = result.Available && result.Enabled && result.CanEnable && hash == gravatarHash(pref.Email)
	if result.Effective {
		result.AvatarURL = gravatarURL(hash)
	}
	return result, nil
}

func (s *Store) AvatarPreferences(ctx context.Context, memberID string) (AvatarPreferences, error) {
	return avatarPreferences(ctx, s.db, memberID)
}

func (s *Store) SetAvatarPreferences(ctx context.Context, memberID string, enabled bool, key string) (AvatarPreferences, error) {
	if memberID == "" {
		return AvatarPreferences{}, ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AvatarPreferences{}, err
	}
	defer tx.Rollback()
	var result AvatarPreferences
	if ok, err := replay(ctx, tx, memberID, "avatar.preferences", key, enabled, &result); err != nil || ok {
		return result, err
	}
	current, err := avatarPreferences(ctx, tx, memberID)
	if err != nil {
		return result, err
	}
	hash := ""
	if enabled {
		if !current.Available {
			return result, ErrForbidden
		}
		if !current.CanEnable {
			return result, ErrInvalid
		}
		pref, err := readNotificationPreferences(ctx, tx, memberID)
		if err != nil {
			return result, err
		}
		hash = gravatarHash(pref.Email)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO member_avatars VALUES(?,?,?,?) ON CONFLICT(member_id) DO UPDATE SET enabled=excluded.enabled,email_hash=excluded.email_hash,updated_at=excluded.updated_at", memberID, enabled, hash, now()); err != nil {
		return result, err
	}
	result, err = avatarPreferences(ctx, tx, memberID)
	if err != nil {
		return result, err
	}
	if err = audit(ctx, tx, memberID, "avatar.preferences", memberID, ""); err != nil {
		return result, err
	}
	if err = remember(ctx, tx, memberID, "avatar.preferences", key, enabled, result); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

// AvatarTokenRepository maps opaque public avatar tokens back to the underlying
// Gravatar email hash on the server side so clients never receive SHA-256(email).
type AvatarTokenRepository interface {
	ResolveAvatarEmailHash(ctx context.Context, token string, match func(emailHash string) bool) (string, error)
}

var _ AvatarTokenRepository = (*Store)(nil)

func (s *Store) ResolveAvatarEmailHash(ctx context.Context, token string, match func(emailHash string) bool) (string, error) {
	if token == "" || match == nil {
		return "", ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, "SELECT coalesce(a.email_hash,''),n.email FROM notification_preferences n LEFT JOIN member_avatars a ON n.member_id=a.member_id WHERE (a.member_id IS NULL OR a.enabled=1) AND n.verified=1 AND n.email<>''")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var storedHash, email string
		if err = rows.Scan(&storedHash, &email); err != nil {
			return "", err
		}
		computed := gravatarHash(email)
		if storedHash != "" && storedHash != computed {
			continue
		}
		if match(computed) {
			return computed, nil
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	return "", ErrNotFound
}

func (s *Store) avatarURLs(ctx context.Context, members []string) (map[string]string, error) {
	result := map[string]string{}
	if len(members) == 0 {
		return result, nil
	}
	arguments := make([]any, 0, len(members))
	for _, member := range members {
		arguments = append(arguments, member)
	}
	query := "SELECT n.member_id,coalesce(a.email_hash,''),n.email FROM notification_preferences n LEFT JOIN member_avatars a ON n.member_id=a.member_id WHERE (a.member_id IS NULL OR a.enabled=1) AND n.verified=1 AND n.member_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(members)), ",") + ")"
	rows, err := s.db.QueryContext(ctx, query, arguments...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var member, hash, email string
		if err = rows.Scan(&member, &hash, &email); err != nil {
			return result, err
		}
		if hash == "" || hash == gravatarHash(email) {
			result[member] = gravatarURL(gravatarHash(email))
		}
	}
	return result, rows.Err()
}
