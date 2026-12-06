package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
)

const mediaGroupsSchema = `
CREATE TABLE IF NOT EXISTS media_groups (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS media_group_items (
	media_id TEXT PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
	group_id TEXT NOT NULL REFERENCES media_groups(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS media_group_items_group ON media_group_items(group_id);
`

type MediaGroup struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Count     int       `json:"count"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// MediaGroupRepository optionally organizes media library items into named groups.
// Deleting a group unassigns its items without deleting any underlying media files.
type MediaGroupRepository interface {
	ListMediaGroups(ctx context.Context) ([]MediaGroup, int, error)
	CreateMediaGroup(ctx context.Context, actor, name, key string) (MediaGroup, error)
	RenameMediaGroup(ctx context.Context, actor, id, name, key string) (MediaGroup, error)
	DeleteMediaGroup(ctx context.Context, actor, id, key string) error
	SetMediaGroup(ctx context.Context, actor string, mediaIDs []string, groupID, key string) error
}

var _ MediaGroupRepository = (*Store)(nil)

func validMediaGroupName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (s *Store) ListMediaGroups(ctx context.Context) ([]MediaGroup, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.name, g.sort_order, g.created_at, g.updated_at, COUNT(i.media_id)
FROM media_groups g
LEFT JOIN media_group_items i ON i.group_id = g.id
GROUP BY g.id, g.name, g.sort_order, g.created_at, g.updated_at
ORDER BY g.sort_order ASC, g.name ASC, g.id ASC`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	groups := []MediaGroup{}
	for rows.Next() {
		var g MediaGroup
		var created, updated string
		if err = rows.Scan(&g.ID, &g.Name, &g.SortOrder, &created, &updated, &g.Count); err != nil {
			return nil, 0, err
		}
		g.CreatedAt = parseTime(created)
		g.UpdatedAt = parseTime(updated)
		groups = append(groups, g)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	var ungrouped int
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM media m LEFT JOIN media_group_items i ON i.media_id=m.id WHERE i.media_id IS NULL`).Scan(&ungrouped); err != nil {
		return nil, 0, err
	}
	return groups, ungrouped, nil
}

func (s *Store) CreateMediaGroup(ctx context.Context, actor, name, key string) (MediaGroup, error) {
	name = strings.TrimSpace(name)
	if actor == "" || !validMediaGroupName(name) {
		return MediaGroup{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MediaGroup{}, err
	}
	defer tx.Rollback()
	var result MediaGroup
	if ok, err := replay(ctx, tx, actor, "media.group.create", key, name, &result); err != nil || ok {
		return result, err
	}
	var existing int
	if err = tx.QueryRowContext(ctx, `SELECT 1 FROM media_groups WHERE LOWER(name)=LOWER(?) LIMIT 1`, name).Scan(&existing); err == nil {
		return MediaGroup{}, ErrConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return MediaGroup{}, err
	}
	var maxOrder int
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) FROM media_groups`).Scan(&maxOrder)
	ts := time.Now().UTC()
	result = MediaGroup{ID: ID(), Name: name, SortOrder: maxOrder + 1, CreatedAt: ts, UpdatedAt: ts}
	if _, err = tx.ExecContext(ctx, `INSERT INTO media_groups(id,name,sort_order,created_at,updated_at) VALUES(?,?,?,?,?)`, result.ID, result.Name, result.SortOrder, stamp(ts), stamp(ts)); err != nil {
		return MediaGroup{}, constraint(err)
	}
	if err = remember(ctx, tx, actor, "media.group.create", key, name, result); err != nil {
		return MediaGroup{}, err
	}
	if err = audit(ctx, tx, actor, "media.group.create", result.ID, ""); err != nil {
		return MediaGroup{}, err
	}
	return result, tx.Commit()
}

func (s *Store) RenameMediaGroup(ctx context.Context, actor, id, name, key string) (MediaGroup, error) {
	name = strings.TrimSpace(name)
	if actor == "" || !mediaIDPattern.MatchString(id) || !validMediaGroupName(name) {
		return MediaGroup{}, ErrInvalid
	}
	payload := struct{ ID, Name string }{id, name}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MediaGroup{}, err
	}
	defer tx.Rollback()
	var result MediaGroup
	if ok, err := replay(ctx, tx, actor, "media.group.rename", key, payload, &result); err != nil || ok {
		return result, err
	}
	var created string
	if err = tx.QueryRowContext(ctx, `SELECT id,sort_order,created_at FROM media_groups WHERE id=?`, id).Scan(&result.ID, &result.SortOrder, &created); err != nil {
		return MediaGroup{}, notFound(err)
	}
	var clash int
	if err = tx.QueryRowContext(ctx, `SELECT 1 FROM media_groups WHERE LOWER(name)=LOWER(?) AND id<>? LIMIT 1`, name, id).Scan(&clash); err == nil {
		return MediaGroup{}, ErrConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return MediaGroup{}, err
	}
	ts := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `UPDATE media_groups SET name=?,updated_at=? WHERE id=?`, name, stamp(ts), id); err != nil {
		return MediaGroup{}, constraint(err)
	}
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_group_items WHERE group_id=?`, id).Scan(&result.Count)
	result.Name = name
	result.CreatedAt = parseTime(created)
	result.UpdatedAt = ts
	if err = remember(ctx, tx, actor, "media.group.rename", key, payload, result); err != nil {
		return MediaGroup{}, err
	}
	if err = audit(ctx, tx, actor, "media.group.rename", id, ""); err != nil {
		return MediaGroup{}, err
	}
	return result, tx.Commit()
}

func (s *Store) DeleteMediaGroup(ctx context.Context, actor, id, key string) error {
	if actor == "" || !mediaIDPattern.MatchString(id) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if ok, err := replay(ctx, tx, actor, "media.group.delete", key, id, &done); err != nil || ok {
		return err
	}
	var exists int
	if err = tx.QueryRowContext(ctx, `SELECT 1 FROM media_groups WHERE id=?`, id).Scan(&exists); err != nil {
		return notFound(err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM media_group_items WHERE group_id=?`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM media_groups WHERE id=?`, id); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "media.group.delete", key, id, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "media.group.delete", id, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetMediaGroup(ctx context.Context, actor string, mediaIDs []string, groupID, key string) error {
	if actor == "" || len(mediaIDs) == 0 || len(mediaIDs) > 200 {
		return ErrInvalid
	}
	groupID = strings.TrimSpace(groupID)
	if groupID != "" && !mediaIDPattern.MatchString(groupID) {
		return ErrInvalid
	}
	cleanIDs := make([]string, 0, len(mediaIDs))
	seen := map[string]bool{}
	for _, id := range mediaIDs {
		id = strings.TrimSpace(id)
		if !mediaIDPattern.MatchString(id) {
			return ErrInvalid
		}
		if !seen[id] {
			seen[id] = true
			cleanIDs = append(cleanIDs, id)
		}
	}
	payload := struct {
		MediaIDs []string
		GroupID  string
	}{cleanIDs, groupID}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if ok, err := replay(ctx, tx, actor, "media.group.assign", key, payload, &done); err != nil || ok {
		return err
	}
	if groupID != "" {
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT 1 FROM media_groups WHERE id=?`, groupID).Scan(&exists); err != nil {
			return notFound(err)
		}
	}
	for _, mid := range cleanIDs {
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT 1 FROM media WHERE id=?`, mid).Scan(&exists); err != nil {
			return notFound(err)
		}
		if groupID == "" {
			if _, err = tx.ExecContext(ctx, `DELETE FROM media_group_items WHERE media_id=?`, mid); err != nil {
				return err
			}
		} else {
			if _, err = tx.ExecContext(ctx, `INSERT INTO media_group_items(media_id,group_id) VALUES(?,?) ON CONFLICT(media_id) DO UPDATE SET group_id=excluded.group_id`, mid, groupID); err != nil {
				return err
			}
		}
	}
	if err = remember(ctx, tx, actor, "media.group.assign", key, payload, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "media.group.assign", groupID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) hydrateMediaGroups(ctx context.Context, items []Media) error {
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		var gid, gname string
		err := s.db.QueryRowContext(ctx, `SELECT g.id, g.name FROM media_group_items i JOIN media_groups g ON g.id=i.group_id WHERE i.media_id=?`, items[i].ID).Scan(&gid, &gname)
		if err == nil {
			items[i].GroupID = gid
			items[i].GroupName = gname
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}

func (s *Store) exportMediaGroups(ctx context.Context, public bool) ([]MediaGroup, map[string]string, error) {
	if public {
		return nil, nil, nil
	}
	groups, _, err := s.ListMediaGroups(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT media_id, group_id FROM media_group_items ORDER BY media_id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	assignments := map[string]string{}
	for rows.Next() {
		var mid, gid string
		if err = rows.Scan(&mid, &gid); err != nil {
			return nil, nil, err
		}
		assignments[mid] = gid
	}
	return groups, assignments, rows.Err()
}

func importMediaGroups(ctx context.Context, tx *database.Tx, groups []MediaGroup, assignments map[string]string) error {
	if len(groups) > 10000 || len(assignments) > 100000 {
		return ErrInvalid
	}
	for _, g := range groups {
		if !mediaIDPattern.MatchString(g.ID) || !validMediaGroupName(g.Name) {
			return ErrInvalid
		}
		created := g.CreatedAt
		if created.IsZero() {
			created = time.Now().UTC()
		}
		updated := g.UpdatedAt
		if updated.IsZero() {
			updated = created
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO media_groups(id,name,sort_order,created_at,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, g.ID, g.Name, g.SortOrder, stamp(created), stamp(updated)); err != nil {
			return constraint(err)
		}
	}
	for mid, gid := range assignments {
		if !mediaIDPattern.MatchString(mid) || !mediaIDPattern.MatchString(gid) {
			return ErrInvalid
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO media_group_items(media_id,group_id) VALUES(?,?) ON CONFLICT(media_id) DO NOTHING`, mid, gid); err != nil {
			return constraint(err)
		}
	}
	return nil
}
