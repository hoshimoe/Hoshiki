package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
)

const emotePacksSchema = `
CREATE TABLE IF NOT EXISTS emote_pack_names (scope TEXT PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS emote_shared_pack_items (emote_id TEXT PRIMARY KEY REFERENCES emotes(id), scope TEXT NOT NULL);
`

const emotePackSelect = `SELECT e.id,e.owner_id,e.site_owned,e.label,e.media_id,e.status,e.created_at,e.scope,coalesce(p.name,'')
 FROM (SELECT emotes.*, coalesce(shared.scope,CASE WHEN site_owned=1 THEN 'site' WHEN owner_id='' THEN 'legacy' ELSE CONCAT('member:',owner_id) END) AS scope
       FROM emotes LEFT JOIN emote_shared_pack_items shared ON shared.emote_id=emotes.id) e
 LEFT JOIN emote_pack_names p ON p.scope=e.scope`

func emotePackScope(actor string, site bool) string {
	if site {
		return "site"
	}
	if actor == "" {
		return "legacy"
	}
	return "member:" + actor
}

func publicEmotePackID(scope string) string {
	if scope == "site" || scope == "legacy" {
		return scope
	}
	if id, ok := strings.CutPrefix(scope, "shared:"); ok {
		return id
	}
	return LegacyID("hoshiki", "emote-pack", scope)
}

func validEmotePackName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (s *Store) SetEmotePackName(ctx context.Context, actor string, site bool, name, key string) (string, error) {
	name = strings.TrimSpace(name)
	if actor == "" || !validEmotePackName(name) {
		return "", ErrInvalid
	}
	scope := emotePackScope(actor, site)
	payload := struct{ Scope, Name string }{scope, name}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var result string
	if ok, err := replay(ctx, tx, actor, "emote.pack", key, payload, &result); err != nil || ok {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO emote_pack_names VALUES(?,?) ON CONFLICT(scope) DO UPDATE SET name=excluded.name`, scope, name); err != nil {
		return "", err
	}
	if err = remember(ctx, tx, actor, "emote.pack", key, payload, name); err != nil {
		return "", err
	}
	if err = audit(ctx, tx, actor, "emote.pack", scope, ""); err != nil {
		return "", err
	}
	return name, tx.Commit()
}

func (s *Store) EmotePack(ctx context.Context, actor string, site bool, page, limit int) (string, []Emote, int, error) {
	scope := emotePackScope(actor, site)
	var name string
	if err := s.db.QueryRowContext(ctx, `SELECT name FROM emote_pack_names WHERE scope=?`, scope).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, 0, err
	}
	items, total, err := s.listEmotes(ctx, actor, site, scope, page, limit)
	return name, items, total, err
}

func (s *Store) exportEmotePackNames(ctx context.Context, public bool) (map[string]string, error) {
	query := `SELECT scope,name FROM emote_pack_names`
	if public {
		query += ` WHERE scope='site'`
	}
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var scope, name string
		if err = rows.Scan(&scope, &name); err != nil {
			return nil, err
		}
		names[scope] = name
	}
	return names, rows.Err()
}

func importEmotePackNames(ctx context.Context, tx *database.Tx, names map[string]string) error {
	if len(names) > 100000 {
		return ErrInvalid
	}
	for scope, name := range names {
		member, memberScope := strings.CutPrefix(scope, "member:")
		shared, sharedScope := strings.CutPrefix(scope, "shared:")
		validScope := scope == "site" || scope == "legacy" ||
			(memberScope && member != "" && len(member) <= 128 && strings.IndexFunc(member, unicode.IsControl) < 0) ||
			(sharedScope && mediaIDPattern.MatchString(shared))
		if !validScope || !validEmotePackName(name) {
			return ErrInvalid
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO emote_pack_names VALUES(?,?) ON CONFLICT(scope) DO NOTHING`, scope, name); err != nil {
			return err
		}
	}
	return nil
}

func importedEmoteScope(e Emote) (string, error) {
	scope := emotePackScope(e.OwnerID, e.SiteOwned)
	if e.PackID == "" || e.PackID == publicEmotePackID(scope) {
		return scope, nil
	}
	if e.SiteOwned || e.OwnerID != "" || !mediaIDPattern.MatchString(e.PackID) {
		return "", ErrInvalid
	}
	return "shared:" + e.PackID, nil
}
