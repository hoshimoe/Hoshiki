package web

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

// moduleNotices adapts the generic moduledata-backed notices repository to the
// typed optional store.NoticeRepository contract used by the web layer.
type moduleNotices struct {
	data *notices.Repository
}

func noticeError(err error) error {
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

func noticeModuleError(err error) error {
	switch {
	case errors.Is(err, store.ErrConflict):
		return moduledata.ErrConflict
	case errors.Is(err, store.ErrInvalid):
		return moduledata.ErrInvalid
	case errors.Is(err, store.ErrNotFound):
		return moduledata.ErrNotFound
	case errors.Is(err, store.ErrForbidden):
		return moduleapi.ErrForbidden
	}
	return err
}

func (r *moduleNotices) Notice(ctx context.Context, id string) (store.Notice, error) {
	item, err := r.data.Get(ctx, id)
	return item, noticeError(err)
}

func (r *moduleNotices) ListNotices(ctx context.Context, page, limit int, kind string) ([]store.Notice, int, error) {
	items, total, err := r.data.List(ctx, page, limit, kind)
	return items, total, noticeError(err)
}

func (r *moduleNotices) ActiveNotices(ctx context.Context, now time.Time) ([]store.Notice, error) {
	items, err := r.data.Active(ctx, now)
	return items, noticeError(err)
}

func (r *moduleNotices) CreateNotice(ctx context.Context, actor string, in store.NoticeInput, key string) (store.Notice, error) {
	item, err := r.data.Create(ctx, actor, in, key)
	return item, noticeError(err)
}

func (r *moduleNotices) UpdateNotice(ctx context.Context, actor, id string, expected int64, in store.NoticeInput, reprompt bool, key string) (store.Notice, error) {
	item, err := r.data.Update(ctx, actor, id, expected, in, reprompt, key)
	return item, noticeError(err)
}

func (r *moduleNotices) DeleteNotice(ctx context.Context, actor, id string, expected int64, key string) error {
	return noticeError(r.data.Delete(ctx, actor, id, expected, key))
}

func resolveNotices(ctx context.Context, db store.Repository) (store.NoticeRepository, error) {
	if provider, ok := db.(moduledata.Provider); ok {
		repository, err := notices.Open(ctx, provider)
		if err != nil {
			return nil, err
		}
		return &moduleNotices{data: repository}, nil
	}
	repository, _ := db.(store.NoticeRepository)
	return repository, nil
}

var typedNoticeEventsAccess = moduleapi.Access{Admin: true, Permission: store.PermissionSettingsManage}

func typedNoticeDescriptors() []moduleapi.Descriptor {
	ops := notices.Operations()
	out := make([]moduleapi.Descriptor, 0, len(ops))
	for _, op := range ops {
		out = append(out, op.Descriptor)
	}
	return out
}

func typedNoticeOperation(name string) (moduleapi.Descriptor, bool) {
	for _, op := range notices.Operations() {
		if op.Descriptor.Name == name {
			return op.Descriptor, true
		}
	}
	return moduleapi.Descriptor{}, false
}

func (s *Server) typedNoticeCatalog(principal moduleapi.Principal) map[string]any {
	allowed := []moduleapi.Descriptor{}
	for _, desc := range typedNoticeDescriptors() {
		if desc.Access.Check(principal) == nil {
			allowed = append(allowed, desc)
		}
	}
	return map[string]any{
		"api_version": moduleapi.Version,
		"id":          notices.ModuleID,
		"name":        "通知與公告",
		"version":     "1.0.0",
		"operations":  allowed,
		"events":      nil,
	}
}

func (s *Server) callTypedNoticeOperation(ctx context.Context, name string, principal moduleapi.Principal, raw json.RawMessage, key string) (json.RawMessage, error) {
	switch name {
	case "active":
		var in struct {
			Path   string `json:"path"`
			IsHome bool   `json:"is_home"`
			Kind   string `json:"kind"`
		}
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		if in.Kind != "" && !notices.ValidKind(in.Kind) {
			return nil, moduledata.ErrInvalid
		}
		active, err := s.noticesRepo.ActiveNotices(ctx, time.Now().UTC())
		if err != nil {
			return nil, noticeModuleError(err)
		}
		items, err := notices.RenderActive(active, in.Path, in.IsHome, in.Kind)
		if err != nil {
			return nil, err
		}
		return moduleapi.Result(map[string]any{"items": items})
	case "get":
		var in struct {
			ID string `json:"id"`
		}
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		item, err := s.noticesRepo.Notice(ctx, in.ID)
		if err != nil {
			return nil, noticeModuleError(err)
		}
		return moduleapi.Result(item)
	case "list":
		var in struct {
			Page  int    `json:"page"`
			Limit int    `json:"limit"`
			Kind  string `json:"kind"`
		}
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		page, limit := notices.BoundedPage(in.Page, in.Limit)
		if in.Kind != "" && !notices.ValidKind(in.Kind) {
			return nil, moduledata.ErrInvalid
		}
		items, total, err := s.noticesRepo.ListNotices(ctx, page, limit, in.Kind)
		if err != nil {
			return nil, noticeModuleError(err)
		}
		if items == nil {
			items = []store.Notice{}
		}
		return moduleapi.Result(map[string]any{"items": items, "total": total, "page": page, "page_size": limit})
	case "preview":
		return notices.Preview(raw)
	case "create":
		var in store.NoticeInput
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		if err := notices.Validate(&in); err != nil {
			return nil, err
		}
		item, err := s.noticesRepo.CreateNotice(ctx, principal.MemberID, in, key)
		if err != nil {
			return nil, noticeModuleError(err)
		}
		return moduleapi.Result(item)
	case "update":
		var in struct {
			ID       string            `json:"id"`
			Revision int64             `json:"revision"`
			Input    store.NoticeInput `json:"input"`
			Reprompt bool              `json:"reprompt,omitempty"`
		}
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		if err := notices.Validate(&in.Input); err != nil {
			return nil, err
		}
		item, err := s.noticesRepo.UpdateNotice(ctx, principal.MemberID, in.ID, in.Revision, in.Input, in.Reprompt, key)
		if err != nil {
			return nil, noticeModuleError(err)
		}
		return moduleapi.Result(item)
	case "delete":
		var in struct {
			ID       string `json:"id"`
			Revision int64  `json:"revision"`
		}
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		if err := s.noticesRepo.DeleteNotice(ctx, principal.MemberID, in.ID, in.Revision, key); err != nil {
			return nil, noticeModuleError(err)
		}
		return moduleapi.Result(true)
	default:
		return nil, moduledata.ErrNotFound
	}
}
