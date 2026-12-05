package store

import (
	"context"
	"encoding/json"
	"time"
)

// RevisionRepository provides bounded history lists and entry-scoped lookup.
// ListRevisions returns metadata only, ordered newest first by creation time
// and ID. Revision returns the complete immutable input for one revision.
type RevisionRepository interface {
	ListRevisions(ctx context.Context, entryID string, page, limit int) ([]RevisionSummary, int, error)
	Revision(ctx context.Context, entryID, revisionID string) (Revision, error)
}

type RevisionSummary struct {
	ID        string    `json:"id"`
	EntryID   string    `json:"entry_id"`
	Title     string    `json:"title"`
	AuthorID  string    `json:"author_id"`
	CreatedAt time.Time `json:"created_at"`
}

var _ RevisionRepository = (*Store)(nil)

func (s *Store) ListRevisions(ctx context.Context, entryID string, page, limit int) ([]RevisionSummary, int, error) {
	page, limit = boundedPage(page, limit)
	var exists string
	if err := s.db.QueryRowContext(ctx, "SELECT id FROM entries WHERE id=?", entryID).Scan(&exists); err != nil {
		return nil, 0, notFound(err)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM entry_revisions WHERE entry_id=?", entryID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,query_title,author_id,created_at FROM entry_revisions WHERE entry_id=? ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", entryID, limit, (page-1)*limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []RevisionSummary{}
	for rows.Next() {
		item := RevisionSummary{EntryID: entryID}
		var created string
		if err := rows.Scan(&item.ID, &item.Title, &item.AuthorID, &created); err != nil {
			return nil, 0, err
		}
		item.CreatedAt = parseTime(created)
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (s *Store) Revision(ctx context.Context, entryID, revisionID string) (Revision, error) {
	item := Revision{EntryID: entryID}
	var input, created string
	if err := s.db.QueryRowContext(ctx, "SELECT id,input,author_id,created_at FROM entry_revisions WHERE entry_id=? AND id=?", entryID, revisionID).
		Scan(&item.ID, &input, &item.AuthorID, &created); err != nil {
		return Revision{}, notFound(err)
	}
	if err := json.Unmarshal([]byte(input), &item.Input); err != nil {
		return Revision{}, err
	}
	item.CreatedAt = parseTime(created)
	item.Title, item.Body, item.Format, item.Excerpt = item.Input.Title, item.Input.Body, item.Input.Format, item.Input.Excerpt
	return item, nil
}
