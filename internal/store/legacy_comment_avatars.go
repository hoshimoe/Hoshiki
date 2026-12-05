package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image/png"
	"regexp"
	"strings"
)

const legacyCommentAvatarSchema = `CREATE TABLE IF NOT EXISTS legacy_comment_avatars(
    comment_id TEXT PRIMARY KEY REFERENCES comments(id) ON DELETE CASCADE,
    png BLOB NOT NULL
);`

const legacyCommentAvatarPrefix = "/comment-avatars/"

var legacyCommentNumber = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func LegacyCommentAvatarURL(id string) string {
	return legacyCommentAvatarPrefix + id
}

func encodeLegacyCommentAvatar(data []byte) ([]byte, error) {
	if len(data) > 96<<10 {
		return nil, ErrInvalid
	}
	size, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || size.Width < 1 || size.Height < 1 || size.Width > 128 || size.Height > 128 {
		return nil, ErrInvalid
	}
	image, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrInvalid
	}
	var normalized bytes.Buffer
	if err = png.Encode(&normalized, image); err != nil {
		return nil, err
	}
	if normalized.Len() > 96<<10 {
		return nil, ErrInvalid
	}
	return normalized.Bytes(), nil
}

const saveLegacyCommentAvatar = `INSERT INTO legacy_comment_avatars(comment_id,png) VALUES(?,?)
ON CONFLICT(comment_id) DO UPDATE SET png=excluded.png`

// RestoreLegacyCommentAvatars takes a vetted mapping keyed by public Typecho
// comment number. Missing, non-public, and ambiguous matches are skipped.
func (s *Store) RestoreLegacyCommentAvatars(ctx context.Context, avatars map[string][]byte) (int, error) {
	if len(avatars) > 10000 {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var restored int
	for legacyID, data := range avatars {
		if !legacyCommentNumber.MatchString(legacyID) {
			return 0, ErrInvalid
		}
		var id string
		err = tx.QueryRowContext(ctx, `SELECT c.id FROM comments c
JOIN entries e ON e.id=c.entry_id JOIN entry_revisions r ON r.id=e.published_revision_id
WHERE c.legacy_id=? AND c.status='published' AND `+publicEntryCondition+
			` AND (SELECT count(*) FROM comments WHERE legacy_id=c.legacy_id)=1`, legacyID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		image, err := encodeLegacyCommentAvatar(data)
		if err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, saveLegacyCommentAvatar, id, image); err != nil {
			return 0, err
		}
		restored++
	}
	if err = audit(ctx, tx, "operator", "comments.restore_legacy_avatars", "site", ""); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return restored, nil
}

func (s *Store) LegacyCommentAvatar(ctx context.Context, id string) ([]byte, error) {
	if !mediaIDPattern.MatchString(id) {
		return nil, ErrNotFound
	}
	policy, err := s.SecurityPolicy(ctx)
	if err != nil {
		return nil, err
	}
	if !policy.GlobalCommentsEnabled {
		return nil, ErrNotFound
	}
	var image []byte
	err = s.db.QueryRowContext(ctx, `SELECT a.png FROM legacy_comment_avatars a
JOIN comments c ON c.id=a.comment_id JOIN entries e ON e.id=c.entry_id
JOIN entry_revisions r ON r.id=e.published_revision_id
WHERE c.id=? AND c.status='published' AND `+publicEntryCondition, id).Scan(&image)
	return image, notFound(err)
}

func (s *Store) projectLegacyCommentAvatars(ctx context.Context, comments []Comment) error {
	byID := make(map[string]*Comment)
	arguments := make([]any, 0, len(comments))
	for index := range comments {
		comment := &comments[index]
		if comment.LegacyID != "" && comment.Status == "published" {
			byID[comment.ID] = comment
			arguments = append(arguments, comment.ID)
		}
	}
	if len(arguments) == 0 {
		return nil
	}
	parameters := strings.TrimSuffix(strings.Repeat("?,", len(arguments)), ",")
	rows, err := s.db.QueryContext(ctx, `SELECT a.comment_id FROM legacy_comment_avatars a
JOIN comments c ON c.id=a.comment_id JOIN entries e ON e.id=c.entry_id
JOIN entry_revisions r ON r.id=e.published_revision_id
WHERE a.comment_id IN (`+parameters+`) AND c.status='published' AND `+publicEntryCondition, arguments...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		byID[id].AvatarURL = LegacyCommentAvatarURL(id)
	}
	return rows.Err()
}

func (s *Store) exportLegacyCommentAvatars(ctx context.Context, comments []Comment, publicOnly bool) (map[string][]byte, error) {
	included := make(map[string]bool)
	for _, comment := range comments {
		if comment.LegacyID != "" && (!publicOnly || comment.AvatarURL == LegacyCommentAvatarURL(comment.ID)) {
			included[comment.ID] = true
		}
	}
	if len(included) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT comment_id,png FROM legacy_comment_avatars")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	avatars := make(map[string][]byte)
	for rows.Next() {
		var id string
		var data []byte
		if err = rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		if included[id] {
			avatars[id] = data
		}
	}
	return avatars, rows.Err()
}
