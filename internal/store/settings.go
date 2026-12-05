package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

func (s *Store) Theme(ctx context.Context) (string, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='theme'").Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	var id string
	err := json.Unmarshal([]byte(raw), &id)
	return id, err
}

func (s *Store) SetTheme(ctx context.Context, actor, id, key string) error {
	if actor == "" || id == "" || strings.TrimSpace(id) != id || len(id) > 128 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	if ok, err := replay(ctx, tx, actor, "theme.set", key, id, &previous); err != nil || ok {
		return err
	}
	raw, _ := json.Marshal(id)
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('theme',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(raw)); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "theme.set", id, ""); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "theme.set", key, id, id); err != nil {
		return err
	}
	return tx.Commit()
}
