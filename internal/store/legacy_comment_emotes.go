package store

import (
	"context"
	"regexp"
)

var legacyCommentEmote = regexp.MustCompile(`::[a-zA-Z0-9_-]{1,32}:[^:\r\n]{1,160}::|[@#]\([^()\r\n]{1,160}\)`)

type LegacyCommentEmoteReport struct {
	Comments  int `json:"comments"`
	Replaced  int `json:"replaced"`
	Unmatched int `json:"unmatched"`
}

func ValidLegacyCommentEmote(token string) bool {
	return token != "" && legacyCommentEmote.FindString(token) == token
}

// MigrateLegacyCommentEmotes updates imported comment text and its revision,
// preserving the source timestamps and moderation state.
func (s *Store) MigrateLegacyCommentEmotes(ctx context.Context, mapping map[string]string, apply bool) (LegacyCommentEmoteReport, error) {
	var report LegacyCommentEmoteReport
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	for token, id := range mapping {
		if !ValidLegacyCommentEmote(token) || !mediaIDPattern.MatchString(id) {
			return report, ErrInvalid
		}
		if apply {
			var active int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM emotes WHERE id=? AND status='active'", id).Scan(&active); err != nil {
				return report, err
			}
			if active != 1 {
				return report, ErrNotFound
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,body,revision FROM comments
WHERE legacy_id<>'' AND status<>'deleted'
  AND (instr(body,'::')>0 OR instr(body,'@(')>0 OR instr(body,'#(')>0)`)
	if err != nil {
		return report, err
	}
	defer rows.Close()
	type update struct {
		id, body string
		revision int64
	}
	var changes []update
	for rows.Next() {
		var original update
		if err = rows.Scan(&original.id, &original.body, &original.revision); err != nil {
			return report, err
		}
		updated := legacyCommentEmote.ReplaceAllStringFunc(original.body, func(token string) string {
			id, ok := mapping[token]
			if !ok {
				report.Unmatched++
				return token
			}
			report.Replaced++
			return ":emote_" + id + ":"
		})
		if updated != original.body {
			report.Comments++
			original.body = updated
			changes = append(changes, original)
		}
	}
	if err = rows.Err(); err != nil {
		return report, err
	}
	rows.Close()
	if !apply || len(changes) == 0 {
		return report, nil
	}
	for _, change := range changes {
		result, err := tx.ExecContext(ctx, "UPDATE comments SET body=?,revision=revision+1 WHERE id=? AND revision=?", change.body, change.id, change.revision)
		if err != nil {
			return report, err
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return report, err
		}
		if updated != 1 {
			return report, ErrConflict
		}
	}
	if err = audit(ctx, tx, "operator", "comments.migrate_legacy_emotes", "site", ""); err != nil {
		return report, err
	}
	return report, tx.Commit()
}
