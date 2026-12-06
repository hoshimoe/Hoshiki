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

func emotePackScopeForID(actor string, site bool, packID string) (string, error) {
	packID = strings.TrimSpace(packID)
	if packID == "" || packID == "default" || packID == "site" {
		return emotePackScope(actor, site), nil
	}
	if !mediaIDPattern.MatchString(packID) {
		return "", ErrInvalid
	}
	if site {
		return "site:" + packID, nil
	}
	if actor == "" {
		return "", ErrForbidden
	}
	return "member:" + actor + ":" + packID, nil
}

func publicEmotePackID(scope string) string {
	if scope == "site" || scope == "legacy" {
		return scope
	}
	if id, ok := strings.CutPrefix(scope, "site:"); ok {
		return "site-" + id
	}
	if id, ok := strings.CutPrefix(scope, "shared:"); ok {
		return id
	}
	return LegacyID("hoshiki", "emote-pack", scope)
}

type EmotePackInfo struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Name      string `json:"name"`
	Count     int    `json:"count"`
	IsDefault bool   `json:"is_default"`
}

// EmotePackRepository optionally supports multiple named sticker packs per scope
// (site or personal) and moving stickers between packs.
type EmotePackRepository interface {
	ListEmotePacks(ctx context.Context, actor string, site bool) ([]EmotePackInfo, error)
	CreateEmotePack(ctx context.Context, actor string, site bool, name, key string) (EmotePackInfo, error)
	RenameEmotePack(ctx context.Context, actor string, site bool, packID, name, key string) (EmotePackInfo, error)
	DeleteEmotePack(ctx context.Context, actor string, site bool, packID, key string) error
	EmotePackByID(ctx context.Context, actor string, site bool, packID string, page, limit int) (EmotePackInfo, []Emote, int, error)
	SetEmotePack(ctx context.Context, actor string, site bool, emoteID, packID, key string) error
}

var _ EmotePackRepository = (*Store)(nil)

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

func defaultPackDisplayName(site bool) string {
	if site {
		return "本站貼圖"
	}
	return "我的貼圖"
}

func (s *Store) countScopeEmotes(ctx context.Context, q querier, scope string) (int, error) {
	var count int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT emotes.id, coalesce(shared.scope, CASE WHEN site_owned=1 THEN 'site' WHEN owner_id='' THEN 'legacy' ELSE CONCAT('member:',owner_id) END) AS scope FROM emotes LEFT JOIN emote_shared_pack_items shared ON shared.emote_id=emotes.id WHERE emotes.status='active') e WHERE e.scope=?`, scope).Scan(&count)
	return count, err
}

func (s *Store) ListEmotePacks(ctx context.Context, actor string, site bool) ([]EmotePackInfo, error) {
	if !site && actor == "" {
		return nil, ErrForbidden
	}
	defaultScope := emotePackScope(actor, site)
	scopeLabel := "personal"
	if site {
		scopeLabel = "site"
	}
	var defaultName string
	if err := s.db.QueryRowContext(ctx, `SELECT name FROM emote_pack_names WHERE scope=?`, defaultScope).Scan(&defaultName); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	defaultCount, err := s.countScopeEmotes(ctx, s.db, defaultScope)
	if err != nil {
		return nil, err
	}
	packs := []EmotePackInfo{{
		ID:        "default",
		Scope:     scopeLabel,
		Name:      defaultName,
		Count:     defaultCount,
		IsDefault: true,
	}}
	prefix := defaultScope + ":"
	rows, err := s.db.QueryContext(ctx, `SELECT scope, name FROM emote_pack_names WHERE scope LIKE ? ORDER BY name ASC, scope ASC`, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type rawPack struct{ id, scope, name string }
	extra := []rawPack{}
	for rows.Next() {
		var sc, nm string
		if err = rows.Scan(&sc, &nm); err != nil {
			return nil, err
		}
		packID, ok := strings.CutPrefix(sc, prefix)
		if !ok || !mediaIDPattern.MatchString(packID) {
			continue
		}
		extra = append(extra, rawPack{id: packID, scope: sc, name: nm})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, item := range extra {
		cnt, err := s.countScopeEmotes(ctx, s.db, item.scope)
		if err != nil {
			return nil, err
		}
		packs = append(packs, EmotePackInfo{
			ID:        item.id,
			Scope:     scopeLabel,
			Name:      item.name,
			Count:     cnt,
			IsDefault: false,
		})
	}
	return packs, nil
}

func (s *Store) CreateEmotePack(ctx context.Context, actor string, site bool, name, key string) (EmotePackInfo, error) {
	name = strings.TrimSpace(name)
	if actor == "" || !validEmotePackName(name) {
		return EmotePackInfo{}, ErrInvalid
	}
	scopeLabel := "personal"
	if site {
		scopeLabel = "site"
	}
	payload := struct {
		Scope string
		Name  string
	}{scopeLabel, name}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EmotePackInfo{}, err
	}
	defer tx.Rollback()
	var result EmotePackInfo
	if ok, err := replay(ctx, tx, actor, "emote.pack.create", key, payload, &result); err != nil || ok {
		return result, err
	}
	packID := ID()
	fullScope := emotePackScope(actor, site) + ":" + packID
	if _, err = tx.ExecContext(ctx, `INSERT INTO emote_pack_names(scope,name) VALUES(?,?)`, fullScope, name); err != nil {
		return EmotePackInfo{}, constraint(err)
	}
	result = EmotePackInfo{ID: packID, Scope: scopeLabel, Name: name, Count: 0, IsDefault: false}
	if err = remember(ctx, tx, actor, "emote.pack.create", key, payload, result); err != nil {
		return EmotePackInfo{}, err
	}
	if err = audit(ctx, tx, actor, "emote.pack.create", fullScope, ""); err != nil {
		return EmotePackInfo{}, err
	}
	return result, tx.Commit()
}

func (s *Store) RenameEmotePack(ctx context.Context, actor string, site bool, packID, name, key string) (EmotePackInfo, error) {
	name = strings.TrimSpace(name)
	if actor == "" || !validEmotePackName(name) {
		return EmotePackInfo{}, ErrInvalid
	}
	fullScope, err := emotePackScopeForID(actor, site, packID)
	if err != nil {
		return EmotePackInfo{}, err
	}
	isDefault := fullScope == emotePackScope(actor, site)
	scopeLabel := "personal"
	if site {
		scopeLabel = "site"
	}
	payload := struct{ Scope, Name string }{fullScope, name}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EmotePackInfo{}, err
	}
	defer tx.Rollback()
	var result EmotePackInfo
	if ok, err := replay(ctx, tx, actor, "emote.pack.rename", key, payload, &result); err != nil || ok {
		return result, err
	}
	if !isDefault {
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT 1 FROM emote_pack_names WHERE scope=?`, fullScope).Scan(&exists); err != nil {
			return EmotePackInfo{}, notFound(err)
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO emote_pack_names(scope,name) VALUES(?,?) ON CONFLICT(scope) DO UPDATE SET name=excluded.name`, fullScope, name); err != nil {
		return EmotePackInfo{}, err
	}
	cnt, _ := s.countScopeEmotes(ctx, tx, fullScope)
	normID := packID
	if isDefault {
		normID = "default"
	}
	result = EmotePackInfo{ID: normID, Scope: scopeLabel, Name: name, Count: cnt, IsDefault: isDefault}
	if err = remember(ctx, tx, actor, "emote.pack.rename", key, payload, result); err != nil {
		return EmotePackInfo{}, err
	}
	if err = audit(ctx, tx, actor, "emote.pack.rename", fullScope, ""); err != nil {
		return EmotePackInfo{}, err
	}
	return result, tx.Commit()
}

func (s *Store) DeleteEmotePack(ctx context.Context, actor string, site bool, packID, key string) error {
	if actor == "" || !mediaIDPattern.MatchString(packID) {
		return ErrInvalid
	}
	fullScope, err := emotePackScopeForID(actor, site, packID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if ok, err := replay(ctx, tx, actor, "emote.pack.delete", key, fullScope, &done); err != nil || ok {
		return err
	}
	var exists int
	if err = tx.QueryRowContext(ctx, `SELECT 1 FROM emote_pack_names WHERE scope=?`, fullScope).Scan(&exists); err != nil {
		return notFound(err)
	}
	// Move stickers in the deleted pack back to the default pack instead of deleting them.
	if _, err = tx.ExecContext(ctx, `DELETE FROM emote_shared_pack_items WHERE scope=?`, fullScope); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM emote_pack_names WHERE scope=?`, fullScope); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "emote.pack.delete", key, fullScope, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "emote.pack.delete", fullScope, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) EmotePackByID(ctx context.Context, actor string, site bool, packID string, page, limit int) (EmotePackInfo, []Emote, int, error) {
	fullScope, err := emotePackScopeForID(actor, site, packID)
	if err != nil {
		return EmotePackInfo{}, nil, 0, err
	}
	isDefault := fullScope == emotePackScope(actor, site)
	var name string
	err = s.db.QueryRowContext(ctx, `SELECT name FROM emote_pack_names WHERE scope=?`, fullScope).Scan(&name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if !isDefault {
				return EmotePackInfo{}, nil, 0, ErrNotFound
			}
		} else {
			return EmotePackInfo{}, nil, 0, err
		}
	}
	items, total, err := s.listEmotes(ctx, actor, site, fullScope, page, limit)
	if err != nil {
		return EmotePackInfo{}, nil, 0, err
	}
	scopeLabel := "personal"
	if site {
		scopeLabel = "site"
	}
	normID := packID
	if isDefault {
		normID = "default"
	}
	return EmotePackInfo{ID: normID, Scope: scopeLabel, Name: name, Count: total, IsDefault: isDefault}, items, total, nil
}

func (s *Store) SetEmotePack(ctx context.Context, actor string, site bool, emoteID, packID, key string) error {
	if actor == "" || !mediaIDPattern.MatchString(emoteID) {
		return ErrInvalid
	}
	fullScope, err := emotePackScopeForID(actor, site, packID)
	if err != nil {
		return err
	}
	isDefault := fullScope == emotePackScope(actor, site)
	payload := struct{ EmoteID, Scope string }{emoteID, fullScope}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if ok, err := replay(ctx, tx, actor, "emote.pack.assign", key, payload, &done); err != nil || ok {
		return err
	}
	current, err := scanEmote(tx.QueryRowContext(ctx, emoteSelect+" WHERE id=? AND status='active'", emoteID))
	if err != nil {
		return err
	}
	if site && !current.SiteOwned {
		return ErrForbidden
	}
	if !site && (current.SiteOwned || current.OwnerID != actor) {
		return ErrForbidden
	}
	if !isDefault {
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT 1 FROM emote_pack_names WHERE scope=?`, fullScope).Scan(&exists); err != nil {
			return notFound(err)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO emote_shared_pack_items(emote_id,scope) VALUES(?,?) ON CONFLICT(emote_id) DO UPDATE SET scope=excluded.scope`, emoteID, fullScope); err != nil {
			return err
		}
	} else {
		if _, err = tx.ExecContext(ctx, `DELETE FROM emote_shared_pack_items WHERE emote_id=?`, emoteID); err != nil {
			return err
		}
	}
	if err = remember(ctx, tx, actor, "emote.pack.assign", key, payload, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "emote.pack.assign", emoteID, fullScope); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) exportEmotePackNames(ctx context.Context, public bool) (map[string]string, error) {
	query := `SELECT scope,name FROM emote_pack_names`
	if public {
		query += ` WHERE scope='site' OR scope LIKE 'site:%'`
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
		siteSub, siteSubScope := strings.CutPrefix(scope, "site:")
		member, memberScope := strings.CutPrefix(scope, "member:")
		shared, sharedScope := strings.CutPrefix(scope, "shared:")
		validMember := false
		if memberScope && member != "" && len(member) <= 192 && strings.IndexFunc(member, unicode.IsControl) < 0 {
			if base, sub, hasSub := strings.Cut(member, ":"); hasSub {
				validMember = base != "" && len(base) <= 128 && mediaIDPattern.MatchString(sub)
			} else {
				validMember = len(member) <= 128
			}
		}
		validScope := scope == "site" || scope == "legacy" ||
			(siteSubScope && mediaIDPattern.MatchString(siteSub)) ||
			validMember ||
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
	if e.SiteOwned {
		if sub, ok := strings.CutPrefix(e.PackID, "site-"); ok && mediaIDPattern.MatchString(sub) {
			return "site:" + sub, nil
		}
		return "", ErrInvalid
	}
	if e.OwnerID != "" || !mediaIDPattern.MatchString(e.PackID) {
		return "", ErrInvalid
	}
	return "shared:" + e.PackID, nil
}
