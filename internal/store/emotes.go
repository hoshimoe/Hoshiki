package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
)

const emotesSchema = `CREATE TABLE IF NOT EXISTS emotes(id TEXT PRIMARY KEY,owner_id TEXT NOT NULL,site_owned INTEGER NOT NULL,label TEXT NOT NULL,media_id TEXT NOT NULL REFERENCES media(id),status TEXT NOT NULL,created_at TEXT NOT NULL); CREATE INDEX IF NOT EXISTS emotes_owner_time ON emotes(owner_id,created_at); CREATE INDEX IF NOT EXISTS emotes_media_status ON emotes(media_id,status);`

type Emote struct {
	ID        string    `json:"id"`
	OwnerID   string    `json:"owner_id,omitempty"`
	SiteOwned bool      `json:"site_owned"`
	Label     string    `json:"label"`
	MediaID   string    `json:"media_id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	URL       string    `json:"url,omitempty"`
	CanDelete bool      `json:"can_delete,omitempty"`
	PackID    string    `json:"pack_id,omitempty"`
	PackName  string    `json:"pack_name,omitempty"`
}

type CommentEmote struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url"`
}
type CommentLink struct {
	URL      string `json:"url"`
	Text     string `json:"text"`
	External bool   `json:"external,omitempty"`
	Host     string `json:"host,omitempty"`
	Hint     string `json:"hint,omitempty"`
}
type CommentBodyPart struct {
	Text  string        `json:"text,omitempty"`
	Emote *CommentEmote `json:"emote,omitempty"`
	Link  *CommentLink  `json:"link,omitempty"`
}

func scanEmote(row scanner) (Emote, error) {
	return scanEmoteFields(row, false)
}

func scanEmoteFields(row scanner, withPack bool) (Emote, error) {
	var e Emote
	var created, scope string
	fields := []any{&e.ID, &e.OwnerID, &e.SiteOwned, &e.Label, &e.MediaID, &e.Status, &created}
	if withPack {
		fields = append(fields, &scope, &e.PackName)
	}
	err := row.Scan(fields...)
	if withPack {
		e.PackID = publicEmotePackID(scope)
	}
	e.CreatedAt = parseTime(created)
	if e.Status == "active" {
		e.URL = "/emotes/" + e.ID
	}
	return e, notFound(err)
}

const emoteSelect = "SELECT id,owner_id,site_owned,label,media_id,status,created_at FROM emotes"

func (s *Store) Emote(ctx context.Context, id string) (Emote, error) {
	return scanEmote(s.db.QueryRowContext(ctx, emoteSelect+" WHERE id=?", id))
}

func (s *Store) AddEmote(ctx context.Context, actor string, siteOwned bool, label string, media Media, key string) (Emote, error) {
	label = strings.TrimSpace(label)
	if actor == "" || label == "" || utf8.RuneCountInString(label) > 80 || strings.ContainsAny(label, "\r\n") || media.Size < 1 || media.Size > 512<<10 || !contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, media.MIME) {
		return Emote{}, ErrInvalid
	}
	payload := struct {
		Label, MIME, Checksum string
		Size                  int64
		SiteOwned             bool
	}{label, media.MIME, media.Checksum, media.Size, siteOwned}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Emote{}, err
	}
	defer tx.Rollback()
	var result Emote
	if ok, err := replay(ctx, tx, actor, "emote.upload", key, payload, &result); err != nil || ok {
		return result, err
	}
	var until string
	err = tx.QueryRowContext(ctx, "SELECT until_time FROM restrictions WHERE member_id=?", actor).Scan(&until)
	if err == nil && (until == "" || parseTime(until).After(time.Now())) {
		return result, ErrForbidden
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if !siteOwned {
		var minute, day int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM emotes WHERE owner_id=? AND created_at>?", actor, stamp(time.Now().Add(-time.Minute))).Scan(&minute); err != nil {
			return result, err
		}
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM emotes WHERE owner_id=? AND created_at>?", actor, stamp(time.Now().Add(-24*time.Hour))).Scan(&day); err != nil {
			return result, err
		}
		if minute >= 5 || day >= 20 {
			return result, ErrRateLimited
		}
	}
	if media.ID == "" || media.StorageKey == "" || media.Checksum == "" {
		return result, ErrInvalid
	}
	media.CreatedBy = actor
	if media.CreatedAt.IsZero() {
		media.CreatedAt = nowTime()
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO media VALUES(?,?,?,?,?,?,?,?,?,?)", media.ID, media.StorageKey, media.Name, media.MIME, media.Size, media.Checksum, stamp(media.CreatedAt), actor, media.LegacyPath, media.LegacyID); err != nil {
		return result, constraint(err)
	}
	result = Emote{ID: ID(), OwnerID: actor, SiteOwned: siteOwned, Label: label, MediaID: media.ID, Status: "active", CreatedAt: nowTime()}
	result.URL = "/emotes/" + result.ID
	if _, err = tx.ExecContext(ctx, "INSERT INTO emotes VALUES(?,?,?,?,?,?,?)", result.ID, result.OwnerID, result.SiteOwned, result.Label, result.MediaID, result.Status, stamp(result.CreatedAt)); err != nil {
		return result, constraint(err)
	}
	if err = remember(ctx, tx, actor, "emote.upload", key, payload, result); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "emote.upload", result.ID, ""); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *Store) DeleteEmote(ctx context.Context, actor, id, key string, admin bool) error {
	if actor == "" {
		return ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := scanEmote(tx.QueryRowContext(ctx, emoteSelect+" WHERE id=?", id))
	if err != nil {
		return err
	}
	if current.OwnerID != actor && !admin {
		return ErrForbidden
	}
	var result bool
	if ok, err := replay(ctx, tx, actor, "emote.delete", key, id, &result); err != nil || ok {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE emotes SET status='deleted' WHERE id=?", id); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "emote.delete", key, id, true); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "emote.delete", id, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListEmotes(ctx context.Context, actor string, admin bool, page, limit int) ([]Emote, int, error) {
	return s.listEmotes(ctx, actor, admin, "", page, limit)
}

func (s *Store) listEmotes(ctx context.Context, actor string, admin bool, scope string, page, limit int) ([]Emote, int, error) {
	page, limit = boundedPage(page, limit)
	query := emotePackSelect + " WHERE e.status='active'"
	var arguments []any
	if scope != "" {
		query += " AND e.scope=?"
		arguments = append(arguments, scope)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM ("+query+") matching_emotes", arguments...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY e.created_at DESC,e.id LIMIT ? OFFSET ?", append(arguments, limit, (page-1)*limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result := []Emote{}
	for rows.Next() {
		e, err := scanEmoteFields(rows, true)
		if err != nil {
			return nil, 0, err
		}
		e.CanDelete = admin || (actor != "" && e.OwnerID == actor)
		e.OwnerID = ""
		result = append(result, e)
	}
	return result, total, rows.Err()
}

func (s *Store) exportEmotes(ctx context.Context, public bool) ([]Emote, error) {
	query := emotePackSelect
	if public {
		query += " WHERE e.status='active'"
	}
	query += " ORDER BY e.id"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Emote{}
	for rows.Next() {
		e, err := scanEmoteFields(rows, true)
		if err != nil {
			return nil, err
		}
		if public {
			e.OwnerID = ""
		}
		result = append(result, e)
	}
	return result, rows.Err()
}

func importEmotes(ctx context.Context, tx *database.Tx, emotes []Emote) error {
	if len(emotes) > 100000 {
		return ErrInvalid
	}
	packNames := map[string]string{}
	for _, e := range emotes {
		if !mediaIDPattern.MatchString(e.ID) || e.Label == "" || utf8.RuneCountInString(e.Label) > 80 || !contains([]string{"active", "deleted"}, e.Status) {
			return ErrInvalid
		}
		scope, err := importedEmoteScope(e)
		if err != nil {
			return err
		}
		if e.PackName != "" {
			if prior := packNames[scope]; prior != "" && prior != e.PackName {
				return ErrInvalid
			}
			packNames[scope] = e.PackName
		}
		var contentType string
		var size int64
		if err := tx.QueryRowContext(ctx, "SELECT mime,size FROM media WHERE id=?", e.MediaID).Scan(&contentType, &size); err != nil {
			return ErrInvalid
		}
		if !contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, contentType) || size > 512<<10 {
			return ErrInvalid
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = time.Now().UTC()
		}
		current, err := scanEmoteFields(tx.QueryRowContext(ctx, emotePackSelect+" WHERE e.id=?", e.ID), true)
		if err == nil {
			if current.OwnerID != e.OwnerID || current.SiteOwned != e.SiteOwned || current.MediaID != e.MediaID || current.Label != e.Label || current.Status != e.Status || current.PackID != publicEmotePackID(scope) {
				return ErrConflict
			}
			continue
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO emotes VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING", e.ID, e.OwnerID, e.SiteOwned, e.Label, e.MediaID, e.Status, stamp(e.CreatedAt)); err != nil {
			return constraint(err)
		}
		if scope != emotePackScope(e.OwnerID, e.SiteOwned) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO emote_shared_pack_items VALUES(?,?)`, e.ID, scope); err != nil {
				return err
			}
		}
	}
	return importEmotePackNames(ctx, tx, packNames)
}

func (s *Store) RenderEmoteParts(ctx context.Context, body string) ([]CommentBodyPart, error) {
	comments := []Comment{{Body: body}}
	if err := populateCommentParts(ctx, s.db, comments); err != nil {
		return nil, err
	}
	return comments[0].BodyParts, nil
}

var emoteToken = regexp.MustCompile(`:emote_([a-f0-9]{32}):`)

type queryRows interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func populateCommentParts(ctx context.Context, q queryRows, comments []Comment) error {
	ids := []any{}
	seen := map[string]bool{}
	for _, c := range comments {
		for _, match := range emoteToken.FindAllStringSubmatch(c.Body, -1) {
			if !seen[match[1]] {
				seen[match[1]] = true
				ids = append(ids, match[1])
			}
		}
	}
	active := map[string]CommentEmote{}
	if len(ids) > 0 {
		rows, err := q.QueryContext(ctx, "SELECT id,label FROM emotes WHERE status='active' AND id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")", ids...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, label string
			if err = rows.Scan(&id, &label); err != nil {
				rows.Close()
				return err
			}
			active[id] = CommentEmote{ID: id, Label: label, URL: "/emotes/" + id}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	for index := range comments {
		body := commentDisplayText(comments[index].Body)
		matches := emoteToken.FindAllStringSubmatchIndex(body, -1)
		offset := 0
		parts := []CommentBodyPart{}
		for _, m := range matches {
			if m[0] > offset {
				parts = append(parts, CommentBodyPart{Text: body[offset:m[0]]})
			}
			if emote, ok := active[body[m[2]:m[3]]]; ok {
				value := emote
				parts = append(parts, CommentBodyPart{Emote: &value})
			} else {
				parts = append(parts, CommentBodyPart{Text: "[已移除的表情]"})
			}
			offset = m[1]
		}
		if offset < len(body) {
			parts = append(parts, CommentBodyPart{Text: body[offset:]})
		}
		comments[index].BodyParts = parts
	}
	return nil
}
