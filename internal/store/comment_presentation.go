package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

// Keep the stored text unchanged: only normalize line endings and excess empty
// lines for presentation. Neither legacy HTML nor Markdown is executed.
func commentDisplayText(body string) string {
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	body = strings.Trim(body, "\n")
	for strings.Contains(body, "\n\n\n") {
		body = strings.ReplaceAll(body, "\n\n\n", "\n\n")
	}
	return body
}

// An explicit administrator choice, an imported policy, a partial policy or
// any customized field must survive a change in the shipped default.
func (s *Store) migrateCommentOrderDefault(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='reading_policy'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var choices int
	if err = tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM audit WHERE operation='reading.policy') + (SELECT count(*) FROM imports)").Scan(&choices); err != nil || choices != 0 {
		return err
	}
	legacy := DefaultReadingPolicy(7)
	legacy.GravatarEnabled = false // The historical default, independent of current defaults.
	legacy.CommentOrder = "oldest"
	encoded, _ := json.Marshal(legacy)
	var currentFields, defaultFields map[string]any
	if json.Unmarshal([]byte(raw), &currentFields) != nil || json.Unmarshal(encoded, &defaultFields) != nil {
		return nil
	}
	for _, key := range []string{"show_comment_time", "show_exact_comment_time", "comment_external_link_hint", "comment_page_size", "show_profile_comments", "post_url_prefix", "post_slug_mode", "future_publish_policy"} {
		if _, exists := currentFields[key]; !exists {
			delete(defaultFields, key)
		}
	}
	if !reflect.DeepEqual(currentFields, defaultFields) {
		return nil
	}
	legacy.CommentOrder = "newest"
	encoded, _ = json.Marshal(legacy)
	if _, err = tx.ExecContext(ctx, "UPDATE settings SET value=? WHERE key='reading_policy'", string(encoded)); err != nil {
		return err
	}
	if err = audit(ctx, tx, "system", "reading.default.comment-order", "site", "newest"); err != nil {
		return err
	}
	return tx.Commit()
}
