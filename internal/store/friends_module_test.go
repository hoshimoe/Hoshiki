package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/friends"
)

func TestFriendsModuleRuntimeUsesGenericRecordsOnly(t *testing.T) {
	s := testStore(t)
	var before int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM friends").Scan(&before); err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateFriend(t.Context(), "owner", friendInput("Generic friend"), ID())
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := s.db.QueryRowContext(t.Context(), "SELECT data FROM module_records WHERE namespace_id='friends' AND collection_name='links' AND record_id=? AND deleted=0", created.ID).Scan(&raw); err != nil {
		t.Fatal("friend not written to module_records", err)
	}
	var stored Friend
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || stored.ID != created.ID || stored.Name != "Generic friend" {
		t.Fatal("friend generic shape", stored, err)
	}
	in := created.FriendInput
	in.Name = "Updated generic friend"
	updated, err := s.UpdateFriend(t.Context(), "owner", created.ID, created.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFriend(t.Context(), "owner", created.ID, updated.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	var after, deleted int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM friends").Scan(&after); err != nil || after != before {
		t.Fatal("runtime wrote legacy friends table", before, after, err)
	}
	if err := s.db.QueryRowContext(t.Context(), "SELECT deleted FROM module_records WHERE namespace_id='friends' AND collection_name='links' AND record_id=?", created.ID).Scan(&deleted); err != nil || deleted != 1 {
		t.Fatal("module deletion did not retain tombstone", deleted, err)
	}
}

func TestFriendsModuleLegacyMigrationPreservesDomainAndNeverResurrects(t *testing.T) {
	s := testStore(t)
	// The normal fixture has initialized an empty friends namespace. Reset only
	// that empty marker to reproduce an actual first migration on every backend.
	if _, err := s.db.ExecContext(t.Context(), "DELETE FROM module_namespaces WHERE namespace_id='friends'"); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2020, 1, 2, 3, 4, 5, 600, time.UTC)
	updated := created.Add(48 * time.Hour)
	legacy := []Friend{
		{ID: ID(), FriendInput: friendInput("Legacy original"), Revision: 19, CreatedAt: created, UpdatedAt: updated, LegacySource: "legacy-site", LegacyID: "41", LegacyMetadata: json.RawMessage(`{"private":"keep exactly","nested":{"value":1}}`)},
		{ID: ID(), FriendInput: friendInput("Legacy deleted later"), Revision: 7, CreatedAt: created, UpdatedAt: updated, LegacySource: "legacy-site", LegacyID: "42", LegacyMetadata: json.RawMessage(`{"private":"not public"}`)},
	}
	for _, item := range legacy {
		_, err := s.db.ExecContext(t.Context(), "INSERT INTO friends("+friendColumns+",shuffle_key) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", item.ID, item.Name, item.URL, item.Category, item.Description, item.AvatarURL, item.IconURL, item.PreviewURL, item.RSSURL, item.CardTemplate, item.Visible, item.SortOrder, stamp(item.CreatedAt), stamp(item.UpdatedAt), item.Revision, item.LegacySource, item.LegacyID, string(item.LegacyMetadata), int64(1))
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MigrateFriendsModule(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, item := range legacy {
		got, err := s.Friend(t.Context(), item.ID)
		if err != nil || !reflect.DeepEqual(got, item) {
			t.Fatal("legacy domain fields changed", got, item, err)
		}
	}
	current, err := s.Friend(t.Context(), legacy[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	in := current.FriendInput
	in.Name = "New module edit"
	current, err = s.UpdateFriend(t.Context(), "owner", current.ID, current.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFriend(t.Context(), "owner", legacy[1].ID, legacy[1].Revision, ID()); err != nil {
		t.Fatal(err)
	}
	added, err := s.CreateFriend(t.Context(), "owner", friendInput("New module-only friend"), ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatal("repeat core/module migration", err)
	}
	got, err := s.Friend(t.Context(), current.ID)
	if err != nil || got.Name != "New module edit" || got.Revision != 20 || !got.CreatedAt.Equal(created) || string(got.LegacyMetadata) != string(legacy[0].LegacyMetadata) {
		t.Fatal("repeat migration overwrote edited module record", got, err)
	}
	if _, err := s.Friend(t.Context(), legacy[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("repeat migration resurrected deleted legacy friend", err)
	}
	if got, err := s.Friend(t.Context(), added.ID); err != nil || got.Name != added.Name {
		t.Fatal("repeat migration dropped module addition", got, err)
	}
	public, err := s.PublicFriends(t.Context(), FriendListOptions{Snapshot: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range public.Snapshot {
		if item.LegacySource != "" || item.LegacyID != "" || len(item.LegacyMetadata) != 0 {
			t.Fatal("private legacy details leaked to public module projection")
		}
	}
	namespace, err := s.OpenModule(t.Context(), friends.Definition())
	if err != nil {
		t.Fatal(err)
	}
	page, err := namespace.List(t.Context(), moduledata.Query{Collection: friends.Collection, Limit: 100})
	if err != nil || page.Total != 2 {
		t.Fatal("module records after migration/edit/delete/add", page.Total, err)
	}
}

func TestFriendsModuleLargePagePreservesEmptyPageContract(t *testing.T) {
	s := testStore(t)
	if _, err := s.CreateFriend(t.Context(), "owner", friendInput("Only entry"), ID()); err != nil {
		t.Fatal(err)
	}
	items, total, err := s.ListFriends(t.Context(), 1000000, 100, false)
	if err != nil || total != 1 || items == nil || len(items) != 0 {
		t.Fatal("large friend page should remain an empty bounded page with its total", len(items), total, err)
	}
}
