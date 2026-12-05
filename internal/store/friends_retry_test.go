package store

import (
	"encoding/json"
	"errors"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/friends"
	"testing"
	"time"
)

func TestFriendMigrationPreservesOutstandingMutationRetries(t *testing.T) {
	s := testStore(t)
	if _, err := s.db.Exec("DELETE FROM module_namespaces WHERE namespace_id='friends'"); err != nil {
		t.Fatal(err)
	}
	in := friendInput("Previously created")
	prior := Friend{ID: ID(), FriendInput: in, Revision: 3, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	keys := []string{ID(), ID(), ID()}
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = remember(t.Context(), tx, "owner", "friend.create", keys[0], in, prior); err != nil {
		t.Fatal(err)
	}
	updatePayload := struct {
		ID       string
		Revision int64
		Input    FriendInput
	}{prior.ID, 2, in}
	if err = remember(t.Context(), tx, "owner", "friend.update", keys[1], updatePayload, prior); err != nil {
		t.Fatal(err)
	}
	deletePayload := struct {
		ID       string
		Revision int64
	}{prior.ID, 3}
	if err = remember(t.Context(), tx, "owner", "friend.delete", keys[2], deletePayload, true); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.MigrateFriendsModule(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func() (Friend, error){"create": func() (Friend, error) { return s.CreateFriend(t.Context(), "owner", in, keys[0]) }, "update": func() (Friend, error) { return s.UpdateFriend(t.Context(), "owner", prior.ID, 2, in, keys[1]) }} {
		got, err := op()
		if err != nil || got.ID != prior.ID || got.Revision != prior.Revision {
			t.Fatal(name, "retry changed outcome", got, err)
		}
	}
	if err = s.DeleteFriend(t.Context(), "owner", prior.ID, 3, keys[2]); err != nil {
		t.Fatal("confirmed delete no longer replays", err)
	}
	items, total, err := s.ListFriends(t.Context(), 1, 20, false)
	if err != nil || total != 0 || len(items) != 0 {
		t.Fatal("retries performed writes", items, total, err)
	}
	in.Name = "different payload"
	if _, err = s.CreateFriend(t.Context(), "owner", in, keys[0]); !errors.Is(err, ErrConflict) {
		t.Fatal("old idempotency hash discarded", err)
	}
	var raw string
	if err = s.db.QueryRow("SELECT result FROM module_mutations WHERE namespace_id='friends' AND mutation_key=?", keys[0]).Scan(&raw); err != nil || !json.Valid([]byte(raw)) {
		t.Fatal(err)
	}
}

func TestFriendOversizedLimitPreservesHundredItemClamp(t *testing.T) {
	s := testStore(t)
	namespace, err := s.OpenModule(t.Context(), friends.Definition())
	if err != nil {
		t.Fatal(err)
	}
	_, err = namespace.Update(t.Context(), "owner", "seed-clamp", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		for range 21 {
			now := time.Now().UTC()
			record, err := friends.Encode(Friend{ID: ID(), FriendInput: friendInput("Limit test"), Revision: 1, CreatedAt: now, UpdatedAt: now})
			if err != nil {
				return nil, err
			}
			if _, err = tx.Put("links", record, 0); err != nil {
				return nil, err
			}
		}
		return json.RawMessage(`null`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	items, total, err := s.ListFriends(t.Context(), 1, 1000, false)
	if err != nil || total != 21 || len(items) != 21 {
		t.Fatal("oversized limit fell back to a smaller page", len(items), total, err)
	}
}
