package store

import (
	"context"
	"encoding/json"
)

func (s *Store) PublicArchive(ctx context.Context, filters ListOptions, sortBy, direction string) ([]Entry, error) {
	if !validPinnedFilter(filters.PinnedFilter) {
		return nil, ErrInvalid
	}
	filters.Public, filters.Kind = true, "post"
	from, args := entryListSource(filters)
	order := "DESC"
	if direction == "asc" {
		order = "ASC"
	}
	orderBy := "r.query_published_unix " + order + ",r.query_published_nano " + order + ",e.id"
	switch sortBy {
	case "title":
		orderBy = "LOWER(r.query_title) " + order + ",e.id"
	case "priority":
		orderBy = "(CASE WHEN r.query_pinned>0 THEN 1 ELSE 0 END) " + order + ",r.query_pinned " + order + ",r.query_priority " + order + ",r.query_published_unix " + order + ",r.query_published_nano " + order + ",e.id"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,r.query_kind,r.query_slug,e.legacy_id,r.query_title,r.query_published_at,r.query_pinned,r.query_priority,e.author_name,coalesce(m.public_key,''),r.input`+from+` ORDER BY `+orderBy, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Entry{}
	for rows.Next() {
		var entry Entry
		var date, rawInput string
		if err = rows.Scan(&entry.ID, &entry.Kind, &entry.Slug, &entry.LegacyID, &entry.Title, &date, &entry.Pinned, &entry.Priority, &entry.AuthorName, &entry.AuthorKey, &rawInput); err != nil {
			return nil, err
		}
		var meta struct {
			Language     string             `json:"language"`
			Translations []EntryTranslation `json:"translations"`
		}
		if json.Unmarshal([]byte(rawInput), &meta) == nil {
			entry.Language = meta.Language
			if len(meta.Translations) > 0 {
				entry.Translations = make([]EntryTranslation, 0, len(meta.Translations))
				for _, tr := range meta.Translations {
					entry.Translations = append(entry.Translations, EntryTranslation{Lang: tr.Lang, Title: tr.Title})
				}
			}
		}
		entry.PublishedAt = parseTime(date)
		result = append(result, entry)
	}
	return result, rows.Err()
}
