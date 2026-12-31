package store

import (
	"context"
	"strings"
)

// AdminQueryRepository is an optional capability for filtered management lists.
// Filters are applied before counting and paging, never to an already cut page.
type AdminQueryRepository interface {
	AdminComments(context.Context, AdminCommentOptions) ([]Comment, int, error)
	AdminMedia(context.Context, AdminMediaOptions) ([]Media, int, error)
}

// AuthorEntryRepository keeps the original ListOptions wire contract stable.
// It must filter ownership before counting or loading private entries.
type AuthorEntryRepository interface {
	ListEntriesByAuthor(context.Context, ListOptions, string) ([]Entry, int, error)
}

// AdminEntryCounts holds per-status entry totals for admin list tabs.
type AdminEntryCounts struct {
	Active    int
	Published int
	Scheduled int
	Draft     int
	Trash     int
}

// AdminEntryTallyRepository is an optional fast path combining status counts
// into one conditional aggregate query.
type AdminEntryTallyRepository interface {
	AdminEntryTally(ctx context.Context, kind, authorID string) (AdminEntryCounts, error)
}

func (s *Store) AdminEntryTally(ctx context.Context, kind, authorID string) (AdminEntryCounts, error) {
	where, args := "1=1", []any{}
	if kind != "" {
		where += " AND kind=?"
		args = append(args, kind)
	}
	if authorID != "" {
		where += " AND author_id=?"
		args = append(args, authorID)
	}
	var counts AdminEntryCounts
	query := `SELECT
		COALESCE(SUM(CASE WHEN status <> 'trash' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'published' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'scheduled' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'draft' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'trash' THEN 1 ELSE 0 END), 0)
		FROM entries WHERE ` + where
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&counts.Active, &counts.Published, &counts.Scheduled, &counts.Draft, &counts.Trash)
	return counts, err
}

type AdminCommentOptions struct {
	Page, Limit            int
	Status, EntryID, Query string
}
type AdminMediaOptions struct {
	Page, Limit          int
	Kind, Query, GroupID string
	ExcludeEmotes        bool
}

func (s *Store) AdminComments(ctx context.Context, o AdminCommentOptions) ([]Comment, int, error) {
	if len(o.Query) > 160 || (o.Status != "" && !contains([]string{"pending", "published", "hidden", "spam", "deleted"}, o.Status)) {
		return nil, 0, ErrInvalid
	}
	o.Page, o.Limit = boundedPage(o.Page, o.Limit)
	where, args := "1=1", []any{}
	if o.Status != "" {
		where += " AND status=?"
		args = append(args, o.Status)
	} else {
		where += " AND status<>'deleted'"
	}
	if o.EntryID != "" {
		where += " AND entry_id=?"
		args = append(args, o.EntryID)
	}
	if o.Query != "" {
		where += " AND (LOWER(body) LIKE LOWER(?) ESCAPE '!' OR LOWER(author_name) LIKE LOWER(?) ESCAPE '!')"
		args = append(args, containing(o.Query), containing(o.Query))
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM comments WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, commentSelect+" WHERE "+where+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", append(args, o.Limit, (o.Page-1)*o.Limit)...)
	if err != nil {
		return nil, 0, err
	}
	result := []Comment{}
	for rows.Next() {
		c, scanErr := scanComment(rows)
		if scanErr != nil {
			rows.Close()
			return nil, 0, scanErr
		}
		if c.Status == "deleted" {
			c.Body, c.AuthorName = "", ""
		}
		result = append(result, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	policy, err := s.ReadingPolicy(ctx, 7)
	if err != nil {
		return nil, 0, err
	}
	if err := s.hydrateComments(ctx, result, policy.GravatarEnabled, true); err != nil {
		return nil, 0, err
	}
	for index := range result {
		if result[index].Status == "deleted" {
			result[index].AvatarURL = ""
			result[index].AuthorKey = ""
		}
	}
	return result, total, nil
}

func (s *Store) AdminMedia(ctx context.Context, o AdminMediaOptions) ([]Media, int, error) {
	if len(o.Query) > 160 || !contains([]string{"", "image", "audio", "video", "document"}, o.Kind) {
		return nil, 0, ErrInvalid
	}
	groupFilter := strings.TrimSpace(o.GroupID)
	if groupFilter != "" && groupFilter != "ungrouped" && !mediaIDPattern.MatchString(groupFilter) {
		return nil, 0, ErrInvalid
	}
	o.Page, o.Limit = boundedPage(o.Page, o.Limit)
	where, args := "1=1", []any{}
	if o.Kind == "document" {
		where += " AND media.mime NOT LIKE 'image/%' AND media.mime NOT LIKE 'audio/%' AND media.mime NOT LIKE 'video/%'"
	} else if o.Kind != "" {
		where += " AND media.mime LIKE ?"
		args = append(args, o.Kind+"/%")
	}
	if strings.TrimSpace(o.Query) != "" {
		where += " AND LOWER(media.name) LIKE LOWER(?) ESCAPE '!'"
		args = append(args, containing(o.Query))
	}
	if groupFilter == "ungrouped" {
		where += " AND NOT EXISTS(SELECT 1 FROM media_group_items mg WHERE mg.media_id=media.id)"
	} else if groupFilter != "" {
		where += " AND EXISTS(SELECT 1 FROM media_group_items mg WHERE mg.media_id=media.id AND mg.group_id=?)"
		args = append(args, groupFilter)
	}
	if o.ExcludeEmotes {
		where += " AND NOT EXISTS(SELECT 1 FROM emotes e WHERE e.media_id=media.id)"
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM media WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,storage_key,name,mime,size,checksum,created_at,created_by,legacy_path,legacy_id FROM media WHERE "+where+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", append(args, o.Limit, (o.Page-1)*o.Limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result := []Media{}
	for rows.Next() {
		var m Media
		var t string
		if err := rows.Scan(&m.ID, &m.StorageKey, &m.Name, &m.MIME, &m.Size, &m.Checksum, &t, &m.CreatedBy, &m.LegacyPath, &m.LegacyID); err != nil {
			return nil, 0, err
		}
		m.CreatedAt = parseTime(t)
		result = append(result, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.hydrateMediaGroups(ctx, result); err != nil {
		return nil, 0, err
	}
	return result, total, nil
}
