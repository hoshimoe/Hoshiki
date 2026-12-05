package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/notices"
)

// Compatibility aliases retain typed repository access; the module owns the model.
type NoticeInput = notices.Input
type Notice = notices.Notice

// NoticeRepository is optional for repositories implementing only core data.
type NoticeRepository interface {
	Notice(context.Context, string) (Notice, error)
	ListNotices(context.Context, int, int, string) ([]Notice, int, error)
	ActiveNotices(context.Context, time.Time) ([]Notice, error)
	CreateNotice(context.Context, string, NoticeInput, string) (Notice, error)
	UpdateNotice(context.Context, string, string, int64, NoticeInput, bool, string) (Notice, error)
	DeleteNotice(context.Context, string, string, int64, string) error
}

var _ NoticeRepository = (*Store)(nil)

// MigrateNoticesModule initializes the built-in notices module namespace.
func (s *Store) MigrateNoticesModule(ctx context.Context) error {
	return s.MigrateModule(ctx, notices.Definition(), nil)
}

func (s *Store) openNoticeStore(ctx context.Context, createIfMissing bool) (*notices.Repository, bool, error) {
	repo, err := notices.Open(ctx, s)
	if err == nil {
		return repo, true, nil
	}
	if !errors.Is(err, moduledata.ErrNotReady) {
		return nil, false, moduleError(err)
	}
	if readyErr := moduleTablesReady(ctx, s.db); readyErr != nil {
		return nil, false, readyErr
	}
	var count int
	if scanErr := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM module_namespaces WHERE namespace_id=?", notices.ModuleID).Scan(&count); scanErr != nil {
		return nil, false, scanErr
	}
	if count > 0 {
		// Fail closed if the namespace exists with an incompatible version or schema.
		return nil, false, err
	}
	if !createIfMissing {
		return nil, false, nil
	}
	if migErr := s.MigrateNoticesModule(ctx); migErr != nil {
		return nil, false, moduleError(migErr)
	}
	repo, err = notices.Open(ctx, s)
	if err != nil {
		return nil, false, moduleError(err)
	}
	return repo, true, nil
}

func (s *Store) Notice(ctx context.Context, id string) (Notice, error) {
	if id == "" {
		return Notice{}, ErrInvalid
	}
	r, ok, err := s.openNoticeStore(ctx, false)
	if err != nil {
		return Notice{}, err
	}
	if !ok {
		return Notice{}, ErrNotFound
	}
	item, err := r.Get(ctx, id)
	return item, moduleError(err)
}

func (s *Store) ListNotices(ctx context.Context, page, limit int, kind string) ([]Notice, int, error) {
	if kind != "" && !notices.ValidKind(kind) {
		return nil, 0, ErrInvalid
	}
	r, ok, err := s.openNoticeStore(ctx, false)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return []Notice{}, 0, nil
	}
	items, total, err := r.List(ctx, page, limit, kind)
	return items, total, moduleError(err)
}

func (s *Store) ActiveNotices(ctx context.Context, now time.Time) ([]Notice, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	r, ok, err := s.openNoticeStore(ctx, false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []Notice{}, nil
	}
	items, err := r.Active(ctx, now)
	return items, moduleError(err)
}

func (s *Store) CreateNotice(ctx context.Context, actor string, in NoticeInput, key string) (Notice, error) {
	if actor == "" {
		return Notice{}, ErrForbidden
	}
	if len(key) < 8 || len(key) > 160 {
		return Notice{}, ErrInvalid
	}
	if err := notices.Validate(&in); err != nil {
		return Notice{}, moduleError(err)
	}
	r, _, err := s.openNoticeStore(ctx, true)
	if err != nil {
		return Notice{}, err
	}
	item, err := r.Create(ctx, actor, in, key)
	return item, moduleError(err)
}

func (s *Store) UpdateNotice(ctx context.Context, actor, id string, expected int64, in NoticeInput, reprompt bool, key string) (Notice, error) {
	if actor == "" {
		return Notice{}, ErrForbidden
	}
	if id == "" || len(key) < 8 || len(key) > 160 {
		return Notice{}, ErrInvalid
	}
	if err := notices.Validate(&in); err != nil {
		return Notice{}, moduleError(err)
	}
	r, ok, err := s.openNoticeStore(ctx, false)
	if err != nil {
		return Notice{}, err
	}
	if !ok {
		return Notice{}, ErrNotFound
	}
	item, err := r.Update(ctx, actor, id, expected, in, reprompt, key)
	return item, moduleError(err)
}

func (s *Store) DeleteNotice(ctx context.Context, actor, id string, expected int64, key string) error {
	if actor == "" {
		return ErrForbidden
	}
	if id == "" || len(key) < 8 || len(key) > 160 {
		return ErrInvalid
	}
	r, ok, err := s.openNoticeStore(ctx, false)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return moduleError(r.Delete(ctx, actor, id, expected, key))
}

func importNotices(ctx context.Context, tx *database.Tx, items []Notice, moduleSnapshots []moduledata.Snapshot) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) > 10000 {
		return ErrInvalid
	}
	for _, m := range moduleSnapshots {
		if m.Definition.ID == notices.ModuleID && len(m.Records) > 0 {
			return ErrInvalid
		}
	}
	bound := &Store{db: tx.Scope()}
	if _, _, err := bound.openNoticeStore(ctx, true); err != nil {
		return err
	}
	namespace, err := bound.OpenModule(ctx, notices.Definition())
	if err != nil {
		return moduleError(err)
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.ID == "" || seen[item.ID] || item.Revision < 1 || item.AckVersion < 1 || item.CreatedAt.IsZero() || item.UpdatedAt.IsZero() {
			return ErrInvalid
		}
		seen[item.ID] = true
		if err := notices.Validate(&item.Input); err != nil {
			return moduleError(err)
		}
		if _, err := bound.Notice(ctx, item.ID); err == nil {
			continue
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		payload, err := json.Marshal(item)
		if err != nil {
			return err
		}
		_, err = namespace.Update(ctx, "import", "notice", ID(), payload, func(data moduledata.Tx) (json.RawMessage, error) {
			record, err := notices.Encode(item)
			if err != nil {
				return nil, err
			}
			if _, err = data.Put(notices.Collection, record, 0); err != nil {
				return nil, err
			}
			return json.RawMessage(`true`), nil
		})
		if err != nil {
			return moduleError(err)
		}
	}
	return nil
}
