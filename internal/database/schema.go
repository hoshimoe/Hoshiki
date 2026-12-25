package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
)

// MySQL requires bounded text for full unique and foreign keys. These widths
// are in characters, use binary NO PAD collation, and never use prefix indexes.
var indexedWidths = map[string]map[string]int{
	"members":                    {"id": 160, "issuer": 512, "subject": 255, "public_key": 160},
	"entries":                    {"id": 160, "kind": 16, "slug": 240, "author_id": 160, "status": 32, "working_revision_id": 160, "published_revision_id": 160, "updated_at": 64},
	"entry_revisions":            {"id": 160, "entry_id": 160, "created_at": 64, "query_kind": 16, "query_slug": 240, "query_visibility": 16, "query_published_at": 64, "query_path": 768},
	"revision_taxonomies":        {"revision_id": 160, "id": 160, "kind": 16, "slug": 240},
	"aliases":                    {"path": 768, "entry_id": 160},
	"comments":                   {"id": 160, "entry_id": 160, "parent_id": 160, "member_id": 160, "created_at": 64},
	"restrictions":               {"member_id": 160},
	"media":                      {"id": 160, "storage_key": 240, "created_at": 64},
	"media_refs":                 {"revision_id": 160, "media_id": 160},
	"media_groups":               {"id": 160, "name": 160},
	"media_group_items":          {"media_id": 160, "group_id": 160},
	"taxonomies":                 {"id": 160, "kind": 16, "slug": 240},
	"settings":                   {"key": 160},
	"idempotency":                {"actor": 160, "operation": 64, "key": 160},
	"audit":                      {"id": 160},
	"imports":                    {"source": 512},
	"legacy_map":                 {"source": 512, "kind": 64, "legacy_id": 160},
	"notification_preferences":   {"member_id": 160, "verify_hash": 64},
	"notification_outbox":        {"id": 160, "event_key": 512, "status": 16},
	"notification_attempts":      {"id": 160},
	"notification_requests":      {"id": 160},
	"member_avatars":             {"member_id": 160},
	"member_profile_preferences": {"member_id": 160},
	"legacy_comment_avatars":     {"comment_id": 160},
	"emotes":                     {"id": 160, "media_id": 160, "owner_id": 160, "status": 32, "created_at": 64},
	"emote_pack_names":           {"scope": 240},
	"emote_shared_pack_items":    {"emote_id": 160},
	"friends":                    {"id": 160, "created_at": 64, "legacy_source": 512, "legacy_id": 160},
	"auth_flows":                 {"state_hash": 160},
	"auth_sessions":              {"session_hash": 160},
	"access_member_bindings":     {"member_id": 160},
	"access_member_roles":        {"member_id": 160, "role_id": 64},
}

func (d *DB) TableExists(ctx context.Context, table string) (bool, error) {
	if !identifier(table) {
		return false, errors.New("invalid table name")
	}
	query := "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?"
	if d.dialect == "postgres" {
		query = "SELECT count(*) FROM information_schema.tables WHERE table_schema=current_schema() AND table_name=?"
	}
	if d.dialect == "mysql" {
		query = "SELECT count(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?"
	}
	var count int
	err := d.QueryRowContext(ctx, query, table).Scan(&count)
	return count > 0, err
}
func (d *DB) ColumnExists(ctx context.Context, table, column string) (bool, error) {
	if !identifier(table) || !identifier(column) {
		return false, errors.New("invalid column name")
	}
	if d.dialect == "sqlite" {
		rows, err := d.QueryContext(ctx, "PRAGMA table_info("+table+")")
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var cid, required, key int
			var name, kind string
			var def any
			if err = rows.Scan(&cid, &name, &kind, &required, &def, &key); err != nil {
				return false, err
			}
			if name == column {
				return true, nil
			}
		}
		return false, rows.Err()
	}
	query := "SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=? AND column_name=?"
	if d.dialect == "mysql" {
		query = "SELECT count(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? AND column_name=?"
	}
	var count int
	err := d.QueryRowContext(ctx, query, table, column).Scan(&count)
	return count > 0, err
}
func (d *DB) execSchema(ctx context.Context, query string) (sql.Result, error) {
	if d.dialect == "sqlite" {
		return d.raw.ExecContext(ctx, query)
	}
	lexed, err := lexSQL(query)
	if err != nil {
		return nil, err
	}
	tokens := compact(lexed)
	if d.dialect == "postgres" {
		for i, t := range tokens {
			if t.kind == 'w' && t.text == "BLOB" {
				tokens[i].text = "BYTEA"
			}
			if t.kind == 'w' && t.text == "INTEGER" {
				tokens[i].text = "BIGINT"
			}
			if t.kind == 'w' && t.text == "key" {
				tokens[i].text = "\"key\""
			}
		}
		return d.raw.ExecContext(ctx, render(tokens))
	}
	if len(tokens) >= 3 && tokens[0].text == "CREATE" && (tokens[1].text == "INDEX" || tokens[1].text == "UNIQUE") {
		i := 2
		if tokens[1].text == "UNIQUE" {
			i = 3
		}
		if i+4 >= len(tokens) || tokens[i].text != "IF" || tokens[i+1].text != "NOT" || tokens[i+2].text != "EXISTS" {
			return nil, errors.New("schema index must be idempotent")
		}
		name := tokens[i+3].text
		table := tokens[i+5].text
		var count int
		if err = d.raw.QueryRowContext(ctx, "SELECT count(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name=? AND index_name=?", table, name).Scan(&count); err != nil {
			return nil, err
		}
		if count > 0 {
			return driver.RowsAffected(0), nil
		}
		tokens = append(tokens[:i], tokens[i+3:]...)
		switch name {
		case "notification_verify_hash":
			query = "CREATE UNIQUE INDEX notification_verify_hash ON notification_preferences ((NULLIF(verify_hash,'')))"
		case "friends_legacy_identity":
			query = "CREATE UNIQUE INDEX friends_legacy_identity ON friends (legacy_source,(NULLIF(legacy_id,'')))"
		default:
			query = render(tokens)
		}
		return d.raw.ExecContext(ctx, query)
	}
	if len(tokens) > 6 && tokens[0].text == "CREATE" && tokens[1].text == "TABLE" {
		if tokens[2].text != "IF" || tokens[3].text != "NOT" || tokens[4].text != "EXISTS" || tokens[6].text != "(" {
			return nil, errors.New("unsupported repository table declaration")
		}
		table := tokens[5].text
		var parts [][]token
		start, depth := 7, 0
		for i := 7; i < len(tokens)-1; i++ {
			switch tokens[i].text {
			case "(":
				depth++
			case ")":
				depth--
			case ",":
				if depth == 0 {
					parts = append(parts, tokens[start:i])
					start = i + 1
				}
			}
		}
		parts = append(parts, tokens[start:len(tokens)-1])
		var columns, foreign []string
		for _, part := range parts {
			converted, reference, e := mysqlColumn(table, part)
			if e != nil {
				return nil, e
			}
			columns = append(columns, converted)
			if reference != "" {
				foreign = append(foreign, reference)
			}
		}
		columns = append(columns, foreign...)
		query = "CREATE TABLE IF NOT EXISTS " + quote(table, "mysql") + " (" + strings.Join(columns, ",") + ") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin"
		return d.raw.ExecContext(ctx, query)
	}
	if len(tokens) > 5 && tokens[0].text == "ALTER" && tokens[1].text == "TABLE" && tokens[3].text == "ADD" && tokens[4].text == "COLUMN" {
		column, foreign, e := mysqlColumn(tokens[2].text, tokens[5:])
		if e != nil {
			return nil, e
		}
		if foreign != "" {
			return nil, errors.New("adding referenced columns is not supported")
		}
		return d.raw.ExecContext(ctx, "ALTER TABLE "+quote(tokens[2].text, "mysql")+" ADD COLUMN "+column)
	}
	compiled, err := compileSQL(query, d.dialect)
	if err != nil {
		return nil, err
	}
	return d.raw.ExecContext(ctx, compiled)
}
func render(tokens []token) string {
	parts := make([]string, len(tokens))
	for i, t := range tokens {
		parts[i] = t.text
	}
	return strings.Join(parts, " ")
}
func mysqlColumn(table string, part []token) (string, string, error) {
	if len(part) < 2 {
		return "", "", errors.New("invalid schema column")
	}
	if part[0].text == "PRIMARY" || part[0].text == "UNIQUE" || part[0].text == "CHECK" || part[0].text == "FOREIGN" {
		for i, t := range part {
			if t.text == "key" {
				part[i].text = "`key`"
			}
		}
		return render(part), "", nil
	}
	name := part[0].text
	part[0].text = quote(name, "mysql")
	for i, t := range part {
		if t.text == "INTEGER" {
			part[i].text = "BIGINT"
		}
		if t.text == "BLOB" {
			part[i].text = "LONGBLOB"
		}
		if t.text == "TEXT" {
			if width := indexedWidths[table][name]; width > 0 {
				part[i].text = fmt.Sprintf("VARCHAR(%d)", width)
			} else {
				part[i].text = "LONGTEXT"
			}
		}
		if t.text == "DEFAULT" && i+1 < len(part) && part[i+1].kind == 'q' {
			part[i+1].text = "(" + part[i+1].text + ")"
		}
	}
	for i, t := range part {
		if t.text == "REFERENCES" {
			reference := "FOREIGN KEY (" + quote(name, "mysql") + ") " + render(part[i:])
			return render(part[:i]), reference, nil
		}
	}
	return render(part), "", nil
}
