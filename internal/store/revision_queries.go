package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
)

var revisionQueryColumns = []struct{ name, kind string }{
	{"query_kind", "TEXT NOT NULL DEFAULT ''"},
	{"query_slug", "TEXT NOT NULL DEFAULT ''"},
	{"query_title", "TEXT NOT NULL DEFAULT ''"},
	{"query_body", "TEXT NOT NULL DEFAULT ''"},
	{"query_visibility", "TEXT NOT NULL DEFAULT ''"},
	{"query_published_at", "TEXT NOT NULL DEFAULT ''"},
	{"query_published_unix", "INTEGER NOT NULL DEFAULT 0"},
	{"query_published_nano", "INTEGER NOT NULL DEFAULT 0"},
	{"query_pinned", "INTEGER NOT NULL DEFAULT 0"},
	{"query_priority", "INTEGER NOT NULL DEFAULT 0"},
	{"query_path", "TEXT NOT NULL DEFAULT ''"},
}

const revisionTaxonomiesSchema = `CREATE TABLE IF NOT EXISTS revision_taxonomies(
revision_id TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,
id TEXT NOT NULL,kind TEXT NOT NULL,name TEXT NOT NULL,slug TEXT NOT NULL,parent_id TEXT NOT NULL,
PRIMARY KEY(revision_id,id));
CREATE INDEX IF NOT EXISTS revision_taxonomies_lookup ON revision_taxonomies(kind,slug,revision_id);
CREATE INDEX IF NOT EXISTS revision_queries_visibility ON entry_revisions(query_visibility,query_kind,query_published_unix);
CREATE INDEX IF NOT EXISTS revision_queries_path ON entry_revisions(query_path);`

func (s *Store) migrateRevisionQueries(ctx context.Context) error {
	for _, column := range revisionQueryColumns {
		if err := s.ensureColumn("entry_revisions", column.name, "ALTER TABLE entry_revisions ADD COLUMN "+column.name+" "+column.kind); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, revisionTaxonomiesSchema); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Bounded batches avoid keeping a site's complete article history in memory.
	lastID := ""
	for {
		query := "SELECT id,input FROM entry_revisions WHERE query_kind=''"
		var args []any
		if lastID != "" {
			query += " AND id>?"
			args = append(args, lastID)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY id LIMIT 100", args...)
		if err != nil {
			return err
		}
		type item struct{ id, input string }
		var batch []item
		for rows.Next() {
			var value item
			if err = rows.Scan(&value.id, &value.input); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, value)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for _, value := range batch {
			var in EntryInput
			if err = json.Unmarshal([]byte(value.input), &in); err != nil {
				return fmt.Errorf("revision query migration: %w", err)
			}
			if err = writeRevisionQuery(ctx, tx, value.id, in); err != nil {
				return err
			}
		}
		lastID = batch[len(batch)-1].id
	}
	return tx.Commit()
}

func writeRevisionQuery(ctx context.Context, tx *database.Tx, id string, in EntryInput) error {
	kind := in.Kind
	if kind == "" {
		kind = "post"
	}
	_, err := tx.ExecContext(ctx, `UPDATE entry_revisions SET query_kind=?,query_slug=?,query_title=?,query_body=?,query_visibility=?,query_published_at=?,query_published_unix=?,query_published_nano=?,query_pinned=?,query_priority=?,query_path=? WHERE id=?`, kind, in.Slug, in.Title, in.Body, in.Visibility, in.PublishedAt.Format(time.RFC3339Nano), in.PublishedAt.Unix(), in.PublishedAt.Nanosecond(), in.Pinned, in.Priority, inputPath(in), id)
	if err != nil {
		return err
	}
	for _, taxonomy := range in.Taxonomies {
		if _, err = tx.ExecContext(ctx, "INSERT INTO revision_taxonomies(revision_id,id,kind,name,slug,parent_id) VALUES(?,?,?,?,?,?) ON CONFLICT(revision_id,id) DO NOTHING", id, taxonomy.ID, taxonomy.Kind, taxonomy.Name, taxonomy.Slug, taxonomy.ParentID); err != nil {
			return err
		}
	}
	return nil
}
