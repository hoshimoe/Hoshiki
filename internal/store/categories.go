package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CategoryRepository optionally declares categories independently of entries.
type CategoryRepository interface {
	CreateCategory(ctx context.Context, actor, name, slug, key string) (Taxonomy, error)
}

var _ CategoryRepository = (*Store)(nil)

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
