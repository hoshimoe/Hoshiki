// Compatibility reader for the pre-module table. Runtime writes use the friends namespace.
package store

import (
	"encoding/json"
)

const friendsSchema = `
CREATE TABLE IF NOT EXISTS friends (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, url TEXT NOT NULL, category TEXT NOT NULL DEFAULT '',
 description TEXT NOT NULL DEFAULT '', avatar_url TEXT NOT NULL DEFAULT '', icon_url TEXT NOT NULL DEFAULT '',
 preview_url TEXT NOT NULL DEFAULT '', rss_url TEXT NOT NULL DEFAULT '', card_template TEXT NOT NULL DEFAULT '',
 visible INTEGER NOT NULL, sort_order INTEGER NOT NULL DEFAULT 0, shuffle_key INTEGER NOT NULL,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL, revision INTEGER NOT NULL,
 legacy_source TEXT NOT NULL DEFAULT '', legacy_id TEXT NOT NULL DEFAULT '', legacy_metadata TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS friends_public_order ON friends(visible,created_at,sort_order,id);
CREATE UNIQUE INDEX IF NOT EXISTS friends_legacy_identity ON friends(legacy_source,legacy_id) WHERE legacy_id<>'';
`

const friendColumns = `id,name,url,category,description,avatar_url,icon_url,preview_url,rss_url,card_template,visible,sort_order,created_at,updated_at,revision,legacy_source,legacy_id,legacy_metadata`

func scanFriend(row scanner) (Friend, error) {
	var friend Friend
	var created, updated, metadata string
	err := row.Scan(&friend.ID, &friend.Name, &friend.URL, &friend.Category, &friend.Description, &friend.AvatarURL, &friend.IconURL, &friend.PreviewURL, &friend.RSSURL, &friend.CardTemplate, &friend.Visible, &friend.SortOrder, &created, &updated, &friend.Revision, &friend.LegacySource, &friend.LegacyID, &metadata)
	friend.CreatedAt, friend.UpdatedAt = parseTime(created), parseTime(updated)
	friend.LegacyMetadata = json.RawMessage(metadata)
	return friend, notFound(err)
}
