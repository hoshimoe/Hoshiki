package store

import (
	"context"
	"errors"
	"strings"
)

// MediaUsage summarizes active references blocking permanent deletion of a media file.
type MediaUsage struct {
	Entries      int  `json:"entries"`
	Emotes       int  `json:"emotes"`
	DefaultCover bool `json:"default_cover"`
	Settings     int  `json:"settings"`
	Modules      int  `json:"modules"`
}

func (u MediaUsage) InUse() bool {
	return u.Entries > 0 || u.Emotes > 0 || u.DefaultCover || u.Settings > 0 || u.Modules > 0
}

// MediaInUseError is returned when deleting a media file would break active content.
type MediaInUseError struct {
	Usage MediaUsage
}

func (e *MediaInUseError) Error() string { return "media in use" }
func (e *MediaInUseError) Unwrap() error { return ErrConflict }

// MediaMissingError names the files that content for readers uses but that are
// deleted or damaged.
type MediaMissingError struct {
	IDs []string
}

func (e *MediaMissingError) Error() string {
	return "media missing or damaged: " + strings.Join(e.IDs, ", ")
}
func (e *MediaMissingError) Unwrap() error { return ErrInvalid }

// MediaDeletionRepository optionally removes unused media records permanently.
type MediaDeletionRepository interface {
	DeleteMedia(ctx context.Context, actor, id, key string) (Media, error)
}

var _ MediaDeletionRepository = (*Store)(nil)

func (s *Store) DeleteMedia(ctx context.Context, actor, id, key string) (Media, error) {
	if actor == "" {
		return Media{}, ErrForbidden
	}
	if !mediaIDPattern.MatchString(id) {
		return Media{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Media{}, err
	}
	defer tx.Rollback()
	var result Media
	if ok, err := replay(ctx, tx, actor, "media.delete", key, id, &result); err != nil || ok {
		return result, err
	}
	var t string
	err = tx.QueryRowContext(ctx, "SELECT id,storage_key,name,mime,size,checksum,created_at,created_by,legacy_path,legacy_id FROM media WHERE id=?", id).
		Scan(&result.ID, &result.StorageKey, &result.Name, &result.MIME, &result.Size, &result.Checksum, &t, &result.CreatedBy, &result.LegacyPath, &result.LegacyID)
	if err != nil {
		return Media{}, notFound(err)
	}
	result.CreatedAt = parseTime(t)

	pattern := containing(id)
	var usage MediaUsage
	if err = tx.QueryRowContext(ctx, `SELECT count(DISTINCT e.id) FROM media_refs r JOIN entries e ON (e.working_revision_id=r.revision_id OR e.published_revision_id=r.revision_id) WHERE r.media_id=?`, id).Scan(&usage.Entries); err != nil {
		return Media{}, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM emotes WHERE media_id=? AND status='active'`, id).Scan(&usage.Emotes); err != nil {
		return Media{}, err
	}
	var defaultCoverHits int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM settings WHERE key='reading_policy' AND value LIKE ? ESCAPE '!'`, pattern).Scan(&defaultCoverHits); err != nil {
		return Media{}, err
	}
	usage.DefaultCover = defaultCoverHits > 0
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM settings WHERE key<>'reading_policy' AND value LIKE ? ESCAPE '!'`, pattern).Scan(&usage.Settings); err != nil {
		return Media{}, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM module_records WHERE deleted=0 AND data LIKE ? ESCAPE '!'`, pattern).Scan(&usage.Modules); err != nil {
		return Media{}, err
	}
	if usage.InUse() {
		return Media{}, &MediaInUseError{Usage: usage}
	}

	if _, err = tx.ExecContext(ctx, `DELETE FROM emote_shared_pack_items WHERE emote_id IN (SELECT id FROM emotes WHERE media_id=? AND status<>'active')`, id); err != nil {
		return Media{}, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM emotes WHERE media_id=? AND status<>'active'`, id); err != nil {
		return Media{}, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM media_refs WHERE media_id=?`, id); err != nil {
		return Media{}, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM media_group_items WHERE media_id=?`, id); err != nil {
		return Media{}, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM media WHERE id=?`, id)
	if err != nil {
		return Media{}, err
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return Media{}, errors.Join(ErrNotFound)
	}
	if err = audit(ctx, tx, actor, "media.delete", id, result.Name); err != nil {
		return Media{}, err
	}
	if err = remember(ctx, tx, actor, "media.delete", key, id, result); err != nil {
		return Media{}, err
	}
	return result, tx.Commit()
}
