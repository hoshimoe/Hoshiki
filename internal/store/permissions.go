package store

import (
	"database/sql"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/permissions"
)

var _ permissions.Provider = (*Store)(nil)

type permissionDefinitions struct {
	items []permissions.Definition
	ids   []string
}

func builtinPermissionDefinitions() []permissions.Definition {
	titles := []string{"進入後臺", "建立文章", "編輯自己的文章", "編輯所有文章", "發佈、撤下與刪除文章", "新增留言", "回覆留言", "審核留言", "封禁與解除封禁", "管理媒體", "管理貼圖", "管理友鏈", "管理網站設定", "管理角色與成員", "匯出私有資料"}
	items := make([]permissions.Definition, len(permissionCatalog))
	for i, id := range permissionCatalog {
		items[i] = permissions.Definition{ID: id, Title: titles[i]}
	}
	return items
}

func (s *Store) ConfigurePermissions(definitions []permissions.Definition) error {
	if len(definitions) > permissions.MaxDefinitions {
		return permissions.ErrInvalid
	}
	items := builtinPermissionDefinitions()
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.ID] = true
	}
	custom := slices.Clone(definitions)
	for _, item := range custom {
		if !permissions.ValidID(item.ID) || seen[item.ID] || len(item.Title) > 200 || strings.TrimSpace(item.Title) == "" || item.Title != strings.TrimSpace(item.Title) || !utf8.ValidString(item.Title) || strings.IndexFunc(item.Title, unicode.IsControl) >= 0 {
			return permissions.ErrInvalid
		}
		seen[item.ID] = true
	}
	slices.SortFunc(custom, func(a, b permissions.Definition) int { return strings.Compare(a.ID, b.ID) })
	items = append(items, custom...)
	catalog := &permissionDefinitions{items: items, ids: make([]string, len(items))}
	for i, item := range items {
		catalog.ids[i] = item.ID
	}
	if s.permissionDefinitions.CompareAndSwap(nil, catalog) {
		return nil
	}
	if reflect.DeepEqual(s.permissionDefinitions.Load().items, catalog.items) {
		return nil
	}
	return permissions.ErrConflict
}

func (s *Store) PermissionCatalog() []permissions.Definition {
	if catalog := s.permissionDefinitions.Load(); catalog != nil {
		return slices.Clone(catalog.items)
	}
	return builtinPermissionDefinitions()
}

func (s *Store) activePermissionIDs() []string {
	if catalog := s.permissionDefinitions.Load(); catalog != nil {
		return slices.Clone(catalog.ids)
	}
	return PermissionCatalog()
}

// WithTx joins a caller-owned transaction with this store's configured catalog.
// The transaction is still committed or rolled back only by its caller.
// BindSQL, which has no source store, must be configured separately instead.
func (s *Store) WithTx(tx *sql.Tx) *Store {
	bound := BindSQL(tx, s.Driver())
	bound.permissionDefinitions.Store(s.permissionDefinitions.Load())
	return bound
}
