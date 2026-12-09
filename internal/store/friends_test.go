package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func friendInput(name string) FriendInput {
	return FriendInput{Name: name, URL: "https://example.test/", Category: "Friends", Description: "A personal site", AvatarURL: "https://example.test/avatar.png", Visible: true}
}

func TestFriendCRUDAndInputValidation(t *testing.T) {
	s := testStore(t)
	key := ID()
	in := friendInput("First")
	f, err := s.CreateFriend(testContext, "owner", in, key)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := s.CreateFriend(testContext, "owner", in, key)
	if err != nil || repeated.ID != f.ID {
		t.Fatal("create retry", repeated, err)
	}
	in.Name = "Changed"
	if _, err = s.CreateFriend(testContext, "owner", in, key); !errors.Is(err, ErrConflict) {
		t.Fatal("reused key accepted different input", err)
	}
	if _, err = s.UpdateFriend(testContext, "owner", f.ID, f.Revision+1, in, ID()); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision accepted", err)
	}
	updateKey := ID()
	changed, err := s.UpdateFriend(testContext, "owner", f.ID, f.Revision, in, updateKey)
	if err != nil || changed.Revision != f.Revision+1 {
		t.Fatal(changed, err)
	}
	repeated, err = s.UpdateFriend(testContext, "owner", f.ID, f.Revision, in, updateKey)
	if err != nil || repeated.Revision != changed.Revision {
		t.Fatal("update retry", repeated, err)
	}
	deleteKey := ID()
	if err = s.DeleteFriend(testContext, "owner", f.ID, changed.Revision, deleteKey); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteFriend(testContext, "owner", f.ID, changed.Revision, deleteKey); err != nil {
		t.Fatal("delete retry", err)
	}
	if _, err = s.Friend(testContext, f.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted friend exists", err)
	}
	for _, value := range []string{"javascript:alert(1)", "data:image/png;base64,x", "//example.test/image", "https://user:pass@example.test/image", "https://example.test\\@evil.test/", "https://example.test/\nimage"} {
		in := friendInput("Invalid")
		in.AvatarURL = value
		if _, err := s.CreateFriend(testContext, "owner", in, ID()); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted unsafe asset URL %q: %v", value, err)
		}
	}
	in = friendInput("Legacy HTTP")
	in.AvatarURL = "http://example.test/avatar.png"
	if _, err = s.CreateFriend(testContext, "owner", in, ID()); err != nil {
		t.Fatal("valid legacy HTTP URL rejected", err)
	}
}

func TestFriendsStablePaginationPolicyAndPrivacy(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 11; i++ {
		in := friendInput(fmt.Sprintf("Friend %02d", i))
		if i%2 == 0 {
			in.Category = "Notes"
		}
		if i == 10 {
			in.Visible, in.Category = false, "Hidden category"
		}
		if _, err := s.CreateFriend(testContext, "owner", in, ID()); err != nil {
			t.Fatal(err)
		}
	}
	size := 3
	if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{LinksPageSize: &size}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	collect := func(seed, direction string) []string {
		t.Helper()
		var ids []string
		for page := 1; page <= 4; page++ {
			list, err := s.PublicFriends(testContext, FriendListOptions{Sort: "random", Direction: direction, Seed: seed, Page: page})
			if err != nil || list.Total != 10 || list.Seed != seed || len(list.Categories) != 2 {
				t.Fatal("public pagination", list, err)
			}
			for _, item := range list.Items {
				if !item.Visible || item.LegacySource != "" || item.LegacyMetadata != nil {
					t.Fatal("private data in public friend", item.ID)
				}
				ids = append(ids, item.ID)
			}
		}
		return ids
	}
	first := collect("stable-seed", "asc")
	if !reflect.DeepEqual(first, collect("stable-seed", "asc")) {
		t.Fatal("random pagination changed with fixed seed")
	}
	unique := map[string]bool{}
	for _, id := range first {
		unique[id] = true
	}
	if len(unique) != 10 {
		t.Fatal("random pagination duplicates or loses friends", first)
	}
	reverse := collect("stable-seed", "desc")
	for i := range first {
		if first[i] != reverse[len(reverse)-1-i] {
			t.Fatal("direction does not reverse the same seeded ordering")
		}
	}
	if reflect.DeepEqual(first, collect("another-seed", "asc")) {
		t.Fatal("different random seed left ordering unchanged")
	}
	sort, direction, choices, disabled := "name", "desc", []string{"name"}, false
	if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{LinksSort: &sort, LinksDirection: &direction, AllowedLinksSorts: &choices, AllowLinksDirectionOverride: &disabled, AllowLinksCategoryFilter: &disabled}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	list, err := s.PublicFriends(testContext, FriendListOptions{Sort: "random", Direction: "asc", Category: "Notes", Seed: "bad seed"})
	if err != nil || list.Sort != "name" || list.Direction != "desc" || list.Category != "" || list.Total != 10 {
		t.Fatal("site policy override", list, err)
	}
}

func TestLegacyFriendsPromotionPreservesHistoryAndExports(t *testing.T) {
	s := testStore(t)
	records := []json.RawMessage{
		json.RawMessage(`{"lid":1,"name":"One &amp; Two","url":"https://example.test/one","sort":"Friends","image":"http://example.test/logo.png","description":"First","state":1,"order":2,"extra":"retained"}`),
		json.RawMessage(`{"lid":2,"name":"Hidden","url":"https://example.test/hidden","sort":"Private","image":"","description":"Private description","state":0,"order":1}`),
	}
	metadata, _ := json.Marshal(map[string]any{"friend_links": records, "template": "link_modern.php"})
	in := input("Links")
	in.Kind, in.Slug, in.LegacyMetadata = "page", "links", metadata
	in.Body = "Introduction\n\n<section class=\"friend-links\"><h2>友人帳</h2><ul><li>Old list</li></ul></section>"
	e, err := s.CreateEntry(testContext, "owner", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = s.PublishEntry(testContext, "owner", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec("INSERT INTO legacy_map VALUES(?,?,?,?,?)", "typecho:test", "entry", "4", e.ID, "prior")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MigrateLegacyFriends(testContext); err != nil {
		t.Fatal(err)
	}
	current, err := s.Entry(testContext, e.ID, false)
	if err != nil || current.Body != "Introduction" || !current.UpdatedAt.Equal(e.UpdatedAt) || strings.Contains(string(current.LegacyMetadata), "friend_links") {
		t.Fatal("promoted page", current, err)
	}
	revisions, err := s.Revisions(testContext, e.ID)
	if err != nil || len(revisions) != 2 {
		t.Fatal("original revision lost", len(revisions), err)
	}
	if err = s.MigrateLegacyFriends(testContext); err != nil {
		t.Fatal(err)
	}
	repeated, _ := s.Revisions(testContext, e.ID)
	if len(repeated) != len(revisions) {
		t.Fatal("migration repeated changes")
	}
	full, err := s.ExportSnapshot(testContext, false)
	if err != nil || len(full.Friends) != 2 {
		t.Fatal("private friend export", err)
	}
	if full.Friends[0].Name != "Hidden" || full.Friends[1].Name != "One & Two" || !strings.Contains(string(full.Friends[1].LegacyMetadata), "retained") {
		t.Fatal("legacy fields or ordering lost", full.Friends)
	}
	public, err := s.ExportSnapshot(testContext, true)
	if err != nil || len(public.Friends) != 1 || len(public.Friends[0].LegacyMetadata) != 0 || public.Friends[0].LegacyID != "" {
		t.Fatal("hidden friend or metadata leaked", public.Friends, err)
	}
	target := testStore(t)
	if _, err = target.ImportSnapshot(testContext, full); err != nil {
		t.Fatal("portable friend restore", err)
	}
	restored, err := target.Friend(testContext, full.Friends[1].ID)
	if err != nil || restored.FriendInput != full.Friends[1].FriendInput || string(restored.LegacyMetadata) != string(full.Friends[1].LegacyMetadata) {
		t.Fatal("portable restore changed friends", err)
	}
	if err = target.DeleteFriend(testContext, "owner", restored.ID, restored.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	full.Checksum = "different"
	if _, err = target.ImportSnapshot(testContext, full); !errors.Is(err, ErrConflict) {
		t.Fatal("source reimport resurrected deleted friend", err)
	}
}

func TestFriendsRejectInvalidLegacyAtomically(t *testing.T) {
	s := testStore(t)
	records := []json.RawMessage{json.RawMessage(`{"lid":1,"name":"Unsafe","url":"javascript:alert(1)","state":1}`)}
	if _, err := FriendsFromTypecho("source", time.Now(), records); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.CreateFriend(testContext, "", friendInput("Anonymous"), ID()); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
}

func TestFriendCardTemplateValidationMigrationAndSnapshotRoundTrip(t *testing.T) {
	s := testStore(t)
	bad := friendInput("Bad template")
	bad.CardTemplate = "<script>"
	if _, err := s.CreateFriend(testContext, "owner", bad, ID()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted invalid card_template: %v", err)
	}

	in := friendInput("Hoshivel")
	in.CardTemplate = "hoshivel"
	created, err := s.CreateFriend(testContext, "owner", in, ID())
	if err != nil || created.CardTemplate != "hoshivel" {
		t.Fatalf("create with card_template failed: %+v %v", created, err)
	}
	in.CardTemplate = "shattered-realms"
	updated, err := s.UpdateFriend(testContext, "owner", created.ID, created.Revision, in, ID())
	if err != nil || updated.CardTemplate != "shattered-realms" {
		t.Fatalf("update card_template failed: %+v %v", updated, err)
	}

	snapshot, err := s.ExportSnapshot(testContext, true)
	if err != nil || len(snapshot.Friends) != 1 || snapshot.Friends[0].CardTemplate != "shattered-realms" {
		t.Fatalf("export lost card_template: %+v %v", snapshot.Friends, err)
	}
	target := testStore(t)
	if _, err = target.ImportSnapshot(testContext, snapshot); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	restored, err := target.Friend(testContext, created.ID)
	if err != nil || restored.CardTemplate != "shattered-realms" {
		t.Fatalf("restore lost card_template: %+v %v", restored, err)
	}

	// Simulate an older DB lacking the card_template column and verify Migrate() adds it cleanly.
	legacy, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err = legacy.DB().Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.db.Exec(`CREATE TABLE friends (id TEXT PRIMARY KEY, name TEXT NOT NULL, url TEXT NOT NULL, category TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '', avatar_url TEXT NOT NULL DEFAULT '', icon_url TEXT NOT NULL DEFAULT '', preview_url TEXT NOT NULL DEFAULT '', rss_url TEXT NOT NULL DEFAULT '', visible INTEGER NOT NULL, sort_order INTEGER NOT NULL DEFAULT 0, shuffle_key INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, revision INTEGER NOT NULL, legacy_source TEXT NOT NULL DEFAULT '', legacy_id TEXT NOT NULL DEFAULT '', legacy_metadata TEXT NOT NULL DEFAULT '{}')`); err != nil {
		t.Fatal(err)
	}
	if err = legacy.Migrate(); err != nil {
		t.Fatalf("legacy Migrate failed: %v", err)
	}
	tplIn := friendInput("Aurora")
	tplIn.CardTemplate = "aurora-prism"
	if got, err := legacy.CreateFriend(testContext, "owner", tplIn, ID()); err != nil || got.CardTemplate != "aurora-prism" {
		t.Fatalf("post-migration create failed: %+v %v", got, err)
	}
}

func TestFriendsSortByOrderTakesPrecedenceOverCreatedAt(t *testing.T) {
	s := testStore(t)
	older := friendInput("Older-20")
	older.SortOrder = 20
	if _, err := s.CreateFriend(testContext, "owner", older, ID()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	newer := friendInput("Newer-10")
	newer.SortOrder = 10
	if _, err := s.CreateFriend(testContext, "owner", newer, ID()); err != nil {
		t.Fatal(err)
	}
	sortMode := "order"
	choices := []string{"order", "name", "created", "category", "random"}
	if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{LinksSort: &sortMode, AllowedLinksSorts: &choices}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	list, err := s.PublicFriends(testContext, FriendListOptions{Sort: "order", Direction: "asc"})
	if err != nil || len(list.Items) != 2 || list.Items[0].Name != "Newer-10" || list.Items[1].Name != "Older-20" {
		t.Fatalf("order sort failed: %+v %v", list.Items, err)
	}
}
