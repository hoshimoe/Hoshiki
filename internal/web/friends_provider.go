package web

import (
	"context"
	"errors"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/friends"
)

// A generic provider does not implement friend-specific persistence. The
// feature builds its domain repository on the namespace assigned by the host.
type moduleFriends struct {
	data *friends.Repository
	core store.Repository
}

func friendError(err error) error {
	switch {
	case errors.Is(err, moduledata.ErrConflict):
		return store.ErrConflict
	case errors.Is(err, moduledata.ErrInvalid):
		return store.ErrInvalid
	case errors.Is(err, moduledata.ErrNotFound):
		return store.ErrNotFound
	}
	return err
}
func (r *moduleFriends) Friend(ctx context.Context, id string) (store.Friend, error) {
	item, err := r.data.Friend(ctx, id)
	return item, friendError(err)
}
func (r *moduleFriends) CreateFriend(ctx context.Context, actor string, in store.FriendInput, key string) (store.Friend, error) {
	item, err := r.data.Create(ctx, actor, in, key)
	return item, friendError(err)
}
func (r *moduleFriends) UpdateFriend(ctx context.Context, actor, id string, expected int64, in store.FriendInput, key string) (store.Friend, error) {
	item, err := r.data.Update(ctx, actor, id, expected, in, key)
	return item, friendError(err)
}
func (r *moduleFriends) DeleteFriend(ctx context.Context, actor, id string, expected int64, key string) error {
	return friendError(r.data.Delete(ctx, actor, id, expected, key))
}
func (r *moduleFriends) ListFriends(ctx context.Context, page, limit int, public bool) ([]store.Friend, int, error) {
	items, total, err := r.data.List(ctx, page, limit, public)
	return items, total, friendError(err)
}
func (r *moduleFriends) PublicFriends(ctx context.Context, options store.FriendListOptions) (store.FriendList, error) {
	policy, err := r.core.ReadingPolicy(ctx, 20)
	if err != nil {
		return store.FriendList{}, err
	}
	result, err := r.data.Public(ctx, options, friends.Policy{Sort: policy.LinksSort, Direction: policy.LinksDirection, AllowedSorts: policy.AllowedLinksSorts, AllowDirection: policy.AllowLinksDirectionOverride, AllowCategory: policy.AllowLinksCategoryFilter, PageSize: policy.LinksPageSize})
	return result, friendError(err)
}

func resolveFriends(ctx context.Context, db store.Repository) (store.FriendRepository, error) {
	if provider, ok := db.(moduledata.Provider); ok {
		repository, err := friends.Open(ctx, provider)
		if err != nil {
			return nil, err
		}
		return &moduleFriends{data: repository, core: db}, nil
	}
	repository, _ := db.(store.FriendRepository)
	return repository, nil
}
