package store

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/hoshimoe/hoshiki/internal/database"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/friends"
	"strings"
)

// Compatibility aliases retain the existing API; the module owns the model.
type FriendInput = friends.FriendInput
type Friend = friends.Friend
type FriendListOptions = friends.ListOptions
type FriendList = friends.List

// FriendRepository is optional for repositories implementing only core data.
type FriendRepository interface {
	Friend(context.Context, string) (Friend, error)
	CreateFriend(context.Context, string, FriendInput, string) (Friend, error)
	UpdateFriend(context.Context, string, string, int64, FriendInput, string) (Friend, error)
	DeleteFriend(context.Context, string, string, int64, string) error
	ListFriends(context.Context, int, int, bool) ([]Friend, int, error)
	PublicFriends(context.Context, FriendListOptions) (FriendList, error)
}

func moduleError(err error) error {
	switch {
	case errors.Is(err, moduledata.ErrInvalid):
		return ErrInvalid
	case errors.Is(err, moduledata.ErrConflict):
		return ErrConflict
	case errors.Is(err, moduledata.ErrNotFound):
		return ErrNotFound
	}
	return err
}
func validateFriend(in *FriendInput) error { return moduleError(friends.Validate(in)) }
func (s *Store) friendStore(ctx context.Context) (*friends.Repository, error) {
	return friends.Open(ctx, s)
}
func (s *Store) Friend(ctx context.Context, id string) (Friend, error) {
	r, err := s.friendStore(ctx)
	if err != nil {
		return Friend{}, err
	}
	item, err := r.Friend(ctx, id)
	return item, moduleError(err)
}
func (s *Store) CreateFriend(ctx context.Context, actor string, in FriendInput, key string) (Friend, error) {
	if actor == "" {
		return Friend{}, ErrForbidden
	}
	r, err := s.friendStore(ctx)
	if err != nil {
		return Friend{}, err
	}
	item, err := r.Create(ctx, actor, in, key)
	return item, moduleError(err)
}
func (s *Store) UpdateFriend(ctx context.Context, actor, id string, expected int64, in FriendInput, key string) (Friend, error) {
	if actor == "" {
		return Friend{}, ErrForbidden
	}
	r, err := s.friendStore(ctx)
	if err != nil {
		return Friend{}, err
	}
	item, err := r.Update(ctx, actor, id, expected, in, key)
	return item, moduleError(err)
}
func (s *Store) DeleteFriend(ctx context.Context, actor, id string, expected int64, key string) error {
	if actor == "" {
		return ErrForbidden
	}
	r, err := s.friendStore(ctx)
	if err != nil {
		return err
	}
	return moduleError(r.Delete(ctx, actor, id, expected, key))
}
func (s *Store) ListFriends(ctx context.Context, page, limit int, publicOnly bool) ([]Friend, int, error) {
	r, err := s.friendStore(ctx)
	if err != nil {
		return nil, 0, err
	}
	items, total, err := r.List(ctx, page, limit, publicOnly)
	return items, total, moduleError(err)
}
func (s *Store) PublicFriends(ctx context.Context, options FriendListOptions) (FriendList, error) {
	policy, err := s.ReadingPolicy(ctx, 20)
	if err != nil {
		return FriendList{}, err
	}
	r, err := s.friendStore(ctx)
	if err != nil {
		return FriendList{}, err
	}
	result, err := r.Public(ctx, options, friends.Policy{Sort: policy.LinksSort, Direction: policy.LinksDirection, AllowedSorts: policy.AllowedLinksSorts, AllowDirection: policy.AllowLinksDirectionOverride, AllowCategory: policy.AllowLinksCategoryFilter, PageSize: policy.LinksPageSize})
	return result, moduleError(err)
}

// MigrateFriendsModule atomically moves the legacy projection once. Repeating
// explicit initialization never overwrites the module's newer records.
func (s *Store) MigrateFriendsModule(ctx context.Context) error {
	return s.MigrateModule(ctx, friends.Definition(), func(tx moduledata.Tx, old int) error {
		if old != 0 {
			return nil
		}
		rows, err := tx.(*moduleTx).tx.QueryContext(ctx, "SELECT "+friendColumns+" FROM friends ORDER BY id")
		if err != nil {
			return err
		}
		items := []Friend{}
		for rows.Next() {
			item, err := scanFriend(rows)
			if err != nil {
				rows.Close()
				return err
			}
			items = append(items, item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, item := range items {
			record, err := friends.Encode(item)
			if err != nil {
				return err
			}
			if _, err = tx.Put(friends.Collection, record, 0); err != nil {
				return err
			}
		}
		// Outstanding retries from the previous release must replay their old
		// result rather than create a second friend after the migration.
		rows, err = tx.(*moduleTx).tx.QueryContext(ctx, "SELECT actor,operation,key,hash,result,created_at FROM idempotency WHERE operation IN ('friend.create','friend.update','friend.delete')")
		if err != nil {
			return err
		}
		type receipt struct{ actor, operation, key, hash, result, created string }
		receipts := []receipt{}
		for rows.Next() {
			var value receipt
			if err = rows.Scan(&value.actor, &value.operation, &value.key, &value.hash, &value.result, &value.created); err != nil {
				rows.Close()
				return err
			}
			receipts = append(receipts, value)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, value := range receipts {
			if !moduleJSON(json.RawMessage(value.result), moduledata.MaxMutationBytes) {
				return ErrInvalid
			}
			if _, err = tx.(*moduleTx).tx.ExecContext(ctx, "INSERT INTO module_mutations(namespace_id,actor,operation,mutation_key,payload_hash,result,created_at) VALUES(?,?,?,?,?,?,?)", "friends", value.actor, strings.TrimPrefix(value.operation, "friend."), value.key, value.hash, value.result, value.created); err != nil {
				return err
			}
		}
		return nil
	})
}

// Imports join the original transaction. The legacy table remains a migration
// source, not a second writable source of truth.
func insertFriend(ctx context.Context, tx *database.Tx, friend Friend) error {
	bound := &Store{db: tx.Scope()}
	namespace, err := bound.OpenModule(ctx, friends.Definition())
	if err != nil {
		return err
	}
	payload, err := json.Marshal(friend)
	if err != nil {
		return err
	}
	_, err = namespace.Update(ctx, "import", "friend", ID(), payload, func(data moduledata.Tx) (json.RawMessage, error) {
		record, err := friends.Encode(friend)
		if err != nil {
			return nil, err
		}
		if _, err = data.Put(friends.Collection, record, 0); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), nil
	})
	return moduleError(err)
}
