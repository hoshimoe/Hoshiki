package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
)

// CategoryRepository optionally declares categories independently of entries.
type CategoryRepository interface {
	CreateCategory(ctx context.Context, actor, name, slug, key string) (Taxonomy, error)
}

// CategoryManagementRepository optionally supports renaming and deleting
// categories independently of entries.
type CategoryManagementRepository interface {
	UpdateCategory(ctx context.Context, actor, id, name, slug, key string) (Taxonomy, error)
	DeleteCategory(ctx context.Context, actor, id, key string) error
}

var _ CategoryRepository = (*Store)(nil)
var _ CategoryManagementRepository = (*Store)(nil)

func syncCategoryInRevisions(ctx context.Context, tx *database.Tx, id, name, slug string, remove bool) error {
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT revision_id FROM revision_taxonomies WHERE id=? AND kind='category'", id)
	if err != nil {
		return err
	}
	var revIDs []string
	for rows.Next() {
		var rid string
		if err := rows.Scan(&rid); err != nil {
			rows.Close()
			return err
		}
		revIDs = append(revIDs, rid)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, rid := range revIDs {
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT input FROM entry_revisions WHERE id=?", rid).Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		var in EntryInput
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			return err
		}
		changed := false
		out := make([]Taxonomy, 0, len(in.Taxonomies))
		for _, t := range in.Taxonomies {
			if t.Kind == "category" && (t.ID == id) {
				changed = true
				if remove {
					continue
				}
				t.Name = name
				t.Slug = slug
			}
			out = append(out, t)
		}
		if !changed {
			continue
		}
		in.Taxonomies = out
		encoded, err := json.Marshal(in)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE entry_revisions SET input=? WHERE id=?", string(encoded), rid); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpdateCategory(ctx context.Context, actor, id, name, slug, key string) (Taxonomy, error) {
	if actor == "" {
		return Taxonomy{}, ErrForbidden
	}
	id, name, slug = strings.TrimSpace(id), strings.TrimSpace(name), strings.TrimSpace(slug)
	if id == "" || name == "" || utf8.RuneCountInString(name) > 80 || !validLayoutText(name, false) || !validCategorySlug(slug) {
		return Taxonomy{}, ErrInvalid
	}
	input := struct{ ID, Name, Slug string }{id, name, slug}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Taxonomy{}, err
	}
	defer tx.Rollback()
	var result Taxonomy
	if found, err := replay(ctx, tx, actor, "category.update", key, input, &result); err != nil || found {
		return result, err
	}
	var current Taxonomy
	if err = tx.QueryRowContext(ctx, "SELECT id,kind,name,slug,parent_id FROM taxonomies WHERE id=? AND kind='category'", id).
		Scan(&current.ID, &current.Kind, &current.Name, &current.Slug, &current.ParentID); err != nil {
		return Taxonomy{}, notFound(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE taxonomies SET name=?,slug=? WHERE id=? AND kind='category'", name, slug, id); err != nil {
		return Taxonomy{}, constraint(err)
	}
	if err = syncCategoryInRevisions(ctx, tx, id, name, slug, false); err != nil {
		return Taxonomy{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE revision_taxonomies SET name=?,slug=? WHERE id=? AND kind='category'", name, slug, id); err != nil {
		return Taxonomy{}, constraint(err)
	}
	result = Taxonomy{ID: id, Kind: "category", Name: name, Slug: slug, ParentID: current.ParentID}
	if err = audit(ctx, tx, actor, "category.update", id, name); err != nil {
		return Taxonomy{}, err
	}
	if err = remember(ctx, tx, actor, "category.update", key, input, result); err != nil {
		return Taxonomy{}, err
	}
	return result, tx.Commit()
}

func (s *Store) DeleteCategory(ctx context.Context, actor, id, key string) error {
	if actor == "" {
		return ErrForbidden
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrInvalid
	}
	input := struct{ ID string }{id}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if found, err := replay(ctx, tx, actor, "category.delete", key, input, &done); err != nil || found {
		return err
	}
	var exists string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM taxonomies WHERE id=? AND kind='category'", id).Scan(&exists); err != nil {
		return notFound(err)
	}
	if err = syncCategoryInRevisions(ctx, tx, id, "", "", true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM revision_taxonomies WHERE id=? AND kind='category'", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM taxonomies WHERE id=? AND kind='category'", id); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "category.delete", id, ""); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "category.delete", key, input, true); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateCategory(ctx context.Context, actor, name, slug, key string) (Taxonomy, error) {
	if actor == "" {
		return Taxonomy{}, ErrForbidden
	}
	name, slug = strings.TrimSpace(name), strings.TrimSpace(slug)
	if name == "" || len(name) > 200 || !validLayoutText(name, false) || !validCategorySlug(slug) {
		return Taxonomy{}, ErrInvalid
	}
	input := struct{ Name, Slug string }{name, slug}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Taxonomy{}, err
	}
	defer tx.Rollback()
	var result Taxonomy
	if found, err := replay(ctx, tx, actor, "category.create", key, input, &result); err != nil || found {
		return result, err
	}
	err = tx.QueryRowContext(ctx, "SELECT id,kind,name,slug,parent_id FROM taxonomies WHERE kind='category' AND slug=?", slug).
		Scan(&result.ID, &result.Kind, &result.Name, &result.Slug, &result.ParentID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		result = Taxonomy{ID: LegacyID("taxonomy", "category", slug), Kind: "category", Name: name, Slug: slug}
		if _, err = tx.ExecContext(ctx, "INSERT INTO taxonomies(id,kind,name,slug,parent_id) VALUES(?,?,?,?,?)", result.ID, result.Kind, result.Name, result.Slug, result.ParentID); err != nil {
			return Taxonomy{}, constraint(err)
		}
		if err = audit(ctx, tx, actor, "category.create", result.ID, ""); err != nil {
			return Taxonomy{}, err
		}
	case err != nil:
		return Taxonomy{}, err
	case result.Name != name:
		return Taxonomy{}, ErrConflict
	}
	if err = remember(ctx, tx, actor, "category.create", key, input, result); err != nil {
		return Taxonomy{}, err
	}
	return result, tx.Commit()
}

func validCategorySlug(slug string) bool {
	return slug != "" && len(slug) <= 240 && utf8.ValidString(slug) && strings.IndexFunc(slug, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	}) < 0
}
