package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
)

// insertColumns is the repository's positional INSERT contract. An upsert
// outside this vocabulary must state its columns explicitly.
var insertColumns = map[string][]string{
	"settings":                   {"key", "value"},
	"members":                    {"id", "issuer", "subject", "display_name", "public_key", "created_at"},
	"taxonomies":                 {"id", "kind", "name", "slug", "parent_id"},
	"member_avatars":             {"member_id", "enabled", "email_hash", "updated_at"},
	"member_profile_preferences": {"member_id", "show_posts", "show_comments", "updated_at"},
	"restrictions":               {"member_id", "reason", "until_time", "actor"},
	"emotes":                     {"id", "owner_id", "site_owned", "label", "media_id", "status", "created_at"},
	"emote_pack_names":           {"scope", "name"},
	"legacy_map":                 {"source", "kind", "legacy_id", "target_id", "digest"},
	"comments":                   {"id", "entry_id", "parent_id", "member_id", "author_name", "body", "status", "revision", "created_at", "updated_at", "legacy_id"},
	"imports":                    {"source", "checksum", "completed_at"},
	"notification_preferences":   {"member_id", "email", "verified", "replies", "verify_hash", "verify_expiry", "unsubscribe_token", "updated_at"},
	"legacy_comment_avatars":     {"comment_id", "png"},
	"notification_runtime":       {"id", "enabled", "owner_email"},
	"media_refs":                 {"revision_id", "media_id"},
}

// execUpsert implements a specified conflict target exactly. MySQL's native
// ON DUPLICATE KEY UPDATE would also update rows colliding on another unique
// key, which is not equivalent. The site write lock makes this check/write
// sequence atomic across all Hoshiki processes.
func (t *Tx) execUpsert(ctx context.Context, query string, args []any) (sql.Result, bool, error) {
	lexed, err := lexSQL(query)
	if err != nil {
		return nil, true, err
	}
	tokens := compact(lexed)
	conflict := -1
	for i := 0; i+1 < len(tokens); i++ {
		if strings.EqualFold(tokens[i].text, "ON") && strings.EqualFold(tokens[i+1].text, "CONFLICT") {
			conflict = i
			break
		}
	}
	if conflict < 0 {
		return nil, false, nil
	}
	fail := func() (sql.Result, bool, error) { return nil, true, errors.New("unsupported repository upsert syntax") }
	if len(tokens) < 6 || tokens[0].text != "INSERT" || tokens[1].text != "INTO" || !identifier(tokens[2].text) {
		return fail()
	}
	table := tokens[2].text
	columns := insertColumns[table]
	i := 3
	if tokens[i].text == "(" {
		columns = nil
		i++
		for i < len(tokens) && tokens[i].text != ")" {
			if !identifier(tokens[i].text) {
				return fail()
			}
			columns = append(columns, tokens[i].text)
			i++
			if tokens[i].text == "," {
				i++
			}
		}
		i++
	}
	if len(columns) == 0 || i+1 >= len(tokens) || tokens[i].text != "VALUES" || tokens[i+1].text != "(" {
		return fail()
	}
	i += 2
	values := map[string]any{}
	argIndex := 0
	for _, column := range columns {
		if i >= conflict {
			return fail()
		}
		value := tokens[i]
		i++
		switch {
		case value.text == "?":
			if argIndex >= len(args) {
				return fail()
			}
			values[column] = args[argIndex]
			argIndex++
		case value.kind == 'q' && strings.HasPrefix(value.text, "'"):
			values[column] = strings.ReplaceAll(value.text[1:len(value.text)-1], "''", "'")
		case value.text == "NULL":
			values[column] = nil
		default:
			// Only numeric constants are used in the repository's INSERTs.
			if value.text < "0" || value.text > "9" {
				return fail()
			}
			values[column] = value.text
		}
		if i < len(tokens) && tokens[i].text == "," {
			i++
		}
	}
	if tokens[i].text != ")" || i+1 != conflict || argIndex != len(args) {
		return fail()
	}
	i = conflict + 2
	if tokens[i].text != "(" {
		return fail()
	}
	i++
	var where []string
	var whereArgs []any
	for i < len(tokens) && tokens[i].text != ")" {
		name := tokens[i].text
		value, exists := values[name]
		if !exists || !identifier(name) {
			return fail()
		}
		where = append(where, quote(name, "mysql")+"=?")
		whereArgs = append(whereArgs, value)
		i++
		if tokens[i].text == "," {
			i++
		}
	}
	i++
	if i+1 >= len(tokens) || tokens[i].text != "DO" {
		return fail()
	}
	i++
	var assignments []string
	var updateArgs []any
	if tokens[i].text == "NOTHING" {
		i++
	} else {
		if tokens[i].text != "UPDATE" || tokens[i+1].text != "SET" {
			return fail()
		}
		i += 2
		for i < len(tokens) {
			if i+4 >= len(tokens) || !identifier(tokens[i].text) || tokens[i+1].text != "=" || tokens[i+2].text != "excluded" || tokens[i+3].text != "." {
				return fail()
			}
			value, exists := values[tokens[i+4].text]
			if !exists {
				return fail()
			}
			assignments = append(assignments, quote(tokens[i].text, "mysql")+"=?")
			updateArgs = append(updateArgs, value)
			i += 5
			if i < len(tokens) && tokens[i].text == "," {
				i++
			}
		}
	}
	if i != len(tokens) || len(where) == 0 {
		return fail()
	}
	var present int
	err = t.QueryRowContext(ctx, "SELECT 1 FROM "+quote(table, "mysql")+" WHERE "+strings.Join(where, " AND "), whereArgs...).Scan(&present)
	if err == nil {
		if len(assignments) == 0 {
			return driver.RowsAffected(0), true, nil
		}
		result, e := t.ExecContext(ctx, "UPDATE "+quote(table, "mysql")+" SET "+strings.Join(assignments, ",")+" WHERE "+strings.Join(where, " AND "), append(updateArgs, whereArgs...)...)
		return result, true, e
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, true, err
	}
	// Recover the original INSERT prefix without ever rewriting literals.
	cut := 0
	seen := 0
	for index, tok := range lexed {
		if tok.kind != 's' && tok.kind != 'c' {
			if seen == conflict {
				cut = index
				break
			}
			seen++
		}
	}
	compiled, e := compileSQL(joinTokens(lexed[:cut]), "mysql")
	if e != nil {
		return nil, true, e
	}
	result, e := t.raw.ExecContext(ctx, compiled, normalizeArgs(args)...)
	return result, true, e
}
