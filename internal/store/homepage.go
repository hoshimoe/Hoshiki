package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

func (s *Store) HomepagePageSize(ctx context.Context, fallback int) (int, error) {
	p, err := s.ReadingPolicy(ctx, fallback)
	return p.HomePageSize, err
}

func (s *Store) SetHomepagePageSize(ctx context.Context, actor string, size int, key string) error {
	if actor == "" {
		return ErrForbidden
	}
	if size < 1 || size > 30 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var saved int
	if ok, err := replay(ctx, tx, actor, "reading.home_page_size", key, size, &saved); err != nil || ok {
		return err
	}
	raw, _ := json.Marshal(size)
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('home_page_size',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(raw)); err != nil {
		return err
	}
	var existing string
	if err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='reading_policy'").Scan(&existing); err == nil {
		var settings map[string]json.RawMessage
		if err = json.Unmarshal([]byte(existing), &settings); err != nil {
			return err
		}
		settings["home_page_size"] = raw
		updated, e := json.Marshal(settings)
		if e != nil {
			return e
		}
		if _, err = tx.ExecContext(ctx, "UPDATE settings SET value=? WHERE key='reading_policy'", string(updated)); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err = audit(ctx, tx, actor, "reading.home_page_size", "site", ""); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "reading.home_page_size", key, size, size); err != nil {
		return err
	}
	return tx.Commit()
}
