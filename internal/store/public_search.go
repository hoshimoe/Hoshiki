package store

import (
	"context"
	"encoding/json"
	"time"
)

// PublicSearchRepository supplies a consistent projection of published public
// posts and pages for an index rebuild. It must exclude working drafts, private
// content and historical revisions, and must not return identity or session information.
type PublicSearchRepository interface {
	PublicSearchEntries(context.Context) ([]PublicSearchEntry, error)
}

// PublicSearchEntry contains only the content needed to build a public index.
type PublicSearchEntry struct {
	ID, Kind, Slug, LegacyID, PageTemplate, Title, Body, Format, Excerpt string
	AuthorName, AuthorKey                                                string
	Pinned, Priority                                                     int
	PublishedAt                                                          time.Time
	Taxonomies                                                           []Taxonomy
}

var _ PublicSearchRepository = (*Store)(nil)

func (s *Store) PublicSearchEntries(ctx context.Context) ([]PublicSearchEntry, error) {
	// One SELECT observes one committed statement snapshot across SQL backends.
	// input is the immutable published revision; its private metadata is never
	// copied into the returned projection.
	rows, err := s.db.QueryContext(ctx, `SELECT e.id,e.legacy_id,coalesce(m.display_name,''),coalesce(m.public_key,''),r.input FROM entries e LEFT JOIN members m ON m.id=e.author_id JOIN entry_revisions r ON r.id=e.published_revision_id WHERE `+publicEntryCondition+` AND r.query_kind IN ('post','page') ORDER BY (CASE WHEN r.query_pinned>0 THEN 1 ELSE 0 END) DESC,r.query_pinned DESC,r.query_priority DESC,r.query_published_unix DESC,r.query_published_nano DESC,e.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PublicSearchEntry{}
	for rows.Next() {
		var item PublicSearchEntry
		var memberName, authorKey, input string
		if err := rows.Scan(&item.ID, &item.LegacyID, &memberName, &authorKey, &input); err != nil {
			return nil, err
		}
		var in EntryInput
		if err := json.Unmarshal([]byte(input), &in); err != nil {
			return nil, err
		}
		if (in.Kind != "post" && in.Kind != "page") || in.Visibility != "public" {
			continue
		}
		item.Kind, item.Slug, item.PageTemplate, item.Title, item.Body, item.Format, item.Excerpt = in.Kind, in.Slug, in.PageTemplate, in.Title, in.Body, in.Format, in.Excerpt
		if authorKey != "" {
			item.AuthorKey = authorKey
			if memberName != "" {
				item.AuthorName = memberName
			} else {
				item.AuthorName = in.AuthorName
			}
		}
		item.Pinned = in.Pinned
		item.Priority = in.Priority
		item.PublishedAt, item.Taxonomies = in.PublishedAt, in.Taxonomies
		items = append(items, item)
	}
	return items, rows.Err()
}
