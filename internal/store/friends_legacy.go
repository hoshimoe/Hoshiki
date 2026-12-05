package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
)

// FriendsFromTypecho retains each supplied row in its private legacy metadata.
func FriendsFromTypecho(source string, createdAt time.Time, records []json.RawMessage) ([]Friend, error) {
	if source == "" || len(records) > 10000 {
		return nil, ErrInvalid
	}
	result := make([]Friend, 0, len(records))
	for _, record := range records {
		var row struct {
			ID          int    `json:"lid"`
			Name        string `json:"name"`
			URL         string `json:"url"`
			Category    string `json:"sort"`
			Image       string `json:"image"`
			Description string `json:"description"`
			State       int    `json:"state"`
			Order       int    `json:"order"`
		}
		if json.Unmarshal(record, &row) != nil || row.ID < 1 {
			return nil, ErrInvalid
		}
		in := FriendInput{Name: html.UnescapeString(row.Name), URL: row.URL, Category: html.UnescapeString(row.Category), Description: html.UnescapeString(row.Description), AvatarURL: row.Image, Visible: row.State != 0, SortOrder: row.Order}
		if err := validateFriend(&in); err != nil {
			return nil, fmt.Errorf("legacy friend %d: %w", row.ID, err)
		}
		legacyID := strconv.Itoa(row.ID)
		result = append(result, Friend{ID: LegacyID(source, "friend", legacyID), FriendInput: in, CreatedAt: createdAt, UpdatedAt: createdAt, Revision: 1, LegacySource: source, LegacyID: legacyID, LegacyMetadata: append(json.RawMessage(nil), record...)})
	}
	return result, nil
}

func importFriends(ctx context.Context, tx *database.Tx, friends []Friend) error {
	if len(friends) > 10000 {
		return ErrInvalid
	}
	for _, friend := range friends {
		if friend.ID == "" || friend.CreatedAt.IsZero() || friend.UpdatedAt.IsZero() || friend.Revision < 1 {
			return ErrInvalid
		}
		if err := validateFriend(&friend.FriendInput); err != nil {
			return err
		}
		var existingID string
		_, err := (&Store{db: tx.Scope()}).Friend(ctx, friend.ID)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if friend.LegacyID != "" {
			err = tx.QueryRowContext(ctx, "SELECT target_id FROM legacy_map WHERE source=? AND kind='friend' AND legacy_id=?", friend.LegacySource, friend.LegacyID).Scan(&existingID)
			if err == nil {
				return fmt.Errorf("legacy friend was deleted locally: %w", ErrConflict)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if err = insertFriend(ctx, tx, friend); err != nil {
			return err
		}
		if friend.LegacyID != "" {
			_, err = tx.ExecContext(ctx, "INSERT INTO legacy_map VALUES(?,?,?,?,?)", friend.LegacySource, "friend", friend.LegacyID, friend.ID, ContentFingerprint(friend))
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// MigrateLegacyFriends promotes the earlier page metadata into independent
// records and new page revisions, retaining all prior revisions for recovery.
func (s *Store) MigrateLegacyFriends(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = promoteLegacyFriends(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func promoteLegacyFriends(ctx context.Context, tx *database.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT e.id,m.source,e.working_revision_id,coalesce(e.published_revision_id,''),r.input FROM entries e JOIN legacy_map m ON m.target_id=e.id AND m.kind='entry' JOIN entry_revisions r ON r.id=e.working_revision_id OR r.id=e.published_revision_id`)
	if err != nil {
		return err
	}
	type page struct{ id, source, working, published string }
	var pages []page
	seen := map[string]bool{}
	for rows.Next() {
		var p page
		var raw string
		if err = rows.Scan(&p.id, &p.source, &p.working, &p.published, &raw); err != nil {
			rows.Close()
			return err
		}
		var input EntryInput
		if err = json.Unmarshal([]byte(raw), &input); err != nil {
			rows.Close()
			return err
		}
		var metadata map[string]json.RawMessage
		if len(input.LegacyMetadata) == 0 {
			continue
		}
		if err = json.Unmarshal(input.LegacyMetadata, &metadata); err != nil {
			rows.Close()
			return err
		}
		var records []json.RawMessage
		if json.Unmarshal(metadata["friend_links"], &records) == nil && !seen[p.id] {
			pages = append(pages, p)
			seen[p.id] = true
		}
		if len(pages) > 1000 {
			rows.Close()
			return ErrInvalid
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(pages) > 1000 {
		return ErrInvalid
	}
	for _, p := range pages {
		changed := map[string]string{}
		for _, revision := range []string{p.working, p.published} {
			if revision == "" || changed[revision] != "" {
				continue
			}
			var value string
			if err = tx.QueryRowContext(ctx, "SELECT input FROM entry_revisions WHERE id=?", revision).Scan(&value); err != nil {
				return err
			}
			var input EntryInput
			if err = json.Unmarshal([]byte(value), &input); err != nil {
				return err
			}
			var metadata map[string]json.RawMessage
			if err = json.Unmarshal(input.LegacyMetadata, &metadata); err != nil {
				return err
			}
			var records []json.RawMessage
			if json.Unmarshal(metadata["friend_links"], &records) != nil || len(records) == 0 {
				continue
			}
			friends, err := FriendsFromTypecho(p.source, time.Now().UTC(), records)
			if err != nil {
				return err
			}
			if err = importFriends(ctx, tx, friends); err != nil {
				return err
			}
			marker := `

<section class="friend-links"><h2>友人帳</h2><ul>`
			if start := strings.LastIndex(input.Body, marker); start >= 0 && strings.HasSuffix(input.Body, "</ul></section>") {
				input.Body = input.Body[:start]
			}
			delete(metadata, "friend_links")
			metadata["friends_migrated"] = json.RawMessage("true")
			input.LegacyMetadata, _ = json.Marshal(metadata)
			id := ID()
			if err = revisionInsert(ctx, tx, id, p.id, "migration", input); err != nil {
				return err
			}
			changed[revision] = id
		}
		working, published := p.working, p.published
		if id := changed[working]; id != "" {
			working = id
		}
		if id := changed[published]; id != "" {
			published = id
		}
		if len(changed) != 0 {
			if _, err = tx.ExecContext(ctx, "UPDATE entries SET working_revision_id=?,published_revision_id=?,revision=revision+1 WHERE id=?", working, nullString(published), p.id); err != nil {
				return err
			}
			if err = audit(ctx, tx, "migration", "friends.promote", p.id, ""); err != nil {
				return err
			}
		}
	}
	return nil
}
