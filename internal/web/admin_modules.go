package web

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

// adminView is one screen inside an admin section. Hidden views are reached by
// route only (for example the entry editor) and are not listed in the section
// navigation. A view without permissions inherits those of its section.
type adminView = adminui.View

// adminSection is one item of the admin top navigation. Core sections are
// always assembled; feature modules contribute their own sections.
type adminSection struct {
	ID          string
	Label       string
	Description string
	Order       int
	Permissions []string
	Views       []adminView
	// Module names the feature module that injected the section, empty for core.
	Module string
	// Scripts are module browser assets loaded after the admin runtime.
	Scripts []string
	Styles  []string
}

// module preserves feature-specific legacy HTTP routes and their authorization.
// Public modules.Registration/adminui declarations own administration screens,
// templates and assets. This adapter is mounted only when its provider exists.
type module interface {
	ID() string
	Available(store.Repository) bool
	Routes(*Server)
	// AdminAPIPermissions maps the first path segment below /api/v1/admin/ to
	// the permission required for every request beneath it.
	AdminAPIPermissions() map[string]string
}

// builtinModules lists compatibility route adapters shipped with the core.
func builtinModules() []module {
	return []module{friendsModule{}, linkapplyModule{}, circleModule{}}
}

var entryPermissions = []string{store.PermissionEntriesCreate, store.PermissionEntriesEditOwn, store.PermissionEntriesEditAll}

func coreAdminSections() []adminSection {
	settings := []string{store.PermissionSettingsManage}
	return []adminSection{
		{ID: "entries", Label: "文章與頁面", Description: "撰寫、整理與發佈內容", Order: 10, Permissions: entryPermissions, Scripts: []string{"/assets/admin-entries.js"}, Views: []adminView{
			{ID: "posts", Label: "文章", Template: "admin-view-posts"},
			{ID: "pages", Label: "頁面", Template: "admin-view-pages"},
			{ID: "categories", Label: "分類", Template: "admin-view-categories"},
			{ID: "editor", Label: "編輯", Template: "admin-view-editor", Hidden: true},
		}},
		{ID: "comments", Label: "留言", Description: "審核留言與調整留言規則", Order: 20, Scripts: []string{"/assets/admin-comments.js"}, Views: []adminView{
			{ID: "list", Label: "留言列表", Permissions: []string{store.PermissionCommentsModerate}, Template: "admin-view-comments"},
			{ID: "settings", Label: "留言設定", Permissions: settings, Template: "admin-view-comment-settings"},
		}},
		{ID: "media", Label: "貼圖與媒體", Description: "管理上傳檔案與表情貼圖", Order: 30, Scripts: []string{"/assets/admin-media.js"}, Views: []adminView{
			{ID: "library", Label: "媒體庫", Permissions: []string{store.PermissionMediaManage}, Template: "admin-view-media"},
			{ID: "stickers", Label: "網站貼圖", Permissions: []string{store.PermissionEmotesManage}, Template: "admin-view-site-stickers"},
			{ID: "my-stickers", Label: "我的貼圖", Permissions: []string{store.PermissionEmotesManage}, Template: "admin-view-my-stickers"},
		}},
		{ID: "roles", Label: "角色與成員", Description: "角色組權限與成員指派", Order: 50, Permissions: []string{store.PermissionRolesManage}, Scripts: []string{"/assets/admin-people.js"}, Views: []adminView{
			{ID: "groups", Label: "角色組", Template: "admin-view-roles"},
			{ID: "members", Label: "成員", Template: "admin-view-members"},
		}},
		{ID: "settings", Label: "設定與工具", Description: "外觀、首頁導覽、閱讀選項與資料工具", Order: 60, Scripts: []string{"/assets/admin-settings.js"}, Views: []adminView{
			{ID: "appearance", Label: "外觀", Permissions: settings, Template: "admin-view-appearance"},
			{ID: "home", Label: "首頁與導覽", Permissions: settings, Template: "admin-view-home"},
			{ID: "reading", Label: "閱讀", Permissions: settings, Template: "admin-view-reading"},
			{ID: "modules", Label: "模組", Permissions: settings, Template: "admin-view-modules"},
			{ID: "tools", Label: "資料工具", Permissions: []string{store.PermissionDataExport}, Template: "admin-view-tools"},
		}},
	}
}

// mountModules registers every available module and assembles the admin
// navigation. Section and view IDs must be unique; a conflict is a programming
// error in the assembly and stops the server from starting.
func (s *Server) mountModules(modules []module) error {
	sections := coreAdminSections()
	s.adminAPIPermissions = map[string]string{}
	seen := map[string]bool{}
	for _, section := range sections {
		seen[section.ID] = true
	}
	for _, m := range modules {
		if !m.Available(s.db) {
			continue
		}
		for segment, permission := range m.AdminAPIPermissions() {
			if _, exists := s.adminAPIPermissions[segment]; exists || coreAdminAPISegment(segment) {
				return errDuplicateAdminSection("api:" + segment)
			}
			s.adminAPIPermissions[segment] = permission
		}
		s.modules = append(s.modules, m)
		m.Routes(s)
	}
	ids := make([]string, 0, len(s.adminContributions))
	for id := range s.adminContributions {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		contribution := s.adminContributions[id]
		if err := adminui.Validate(id, contribution); err != nil {
			return fmt.Errorf("module %q: %w", id, err)
		}
		for _, declared := range contribution.Sections {
			if seen[declared.ID] {
				return errDuplicateAdminSection(declared.ID)
			}
			seen[declared.ID] = true
			section := adminSection{ID: declared.ID, Label: declared.Label, Description: declared.Description, Order: declared.Order, Permissions: declared.Permissions, Views: declared.Views, Module: id}
			for _, name := range declared.Scripts {
				section.Scripts = append(section.Scripts, adminui.AssetURL(id, name))
			}
			for _, name := range declared.Styles {
				section.Styles = append(section.Styles, adminui.AssetURL(id, name))
			}
			sections = append(sections, section)
		}
	}
	slices.SortStableFunc(sections, func(a, b adminSection) int {
		if a.Order < b.Order {
			return -1
		}
		if a.Order > b.Order {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	s.adminSections = sections
	return nil
}

type errDuplicateAdminSection string

func (e errDuplicateAdminSection) Error() string { return "duplicate admin module id: " + string(e) }

// coreAdminSegment reports admin API segments owned by the core so a module
// cannot take over their authorization.
func coreAdminAPISegment(segment string) bool {
	switch segment {
	case "roles", "members", "comments", "media", "media-groups", "export", "site-layout", "page-options", "reading-settings",
		"security-policy", "comment-policy", "themes", "theme", "categories", "taxonomies", "page-templates", "entries", "preview", "plugins", "modules":
		return true
	}
	return false
}

// backendPermission names the capability required by an admin API request.
// Every endpoint has an explicit decision; unknown endpoints stay inaccessible,
// including endpoints added without an authorization decision.
func (s *Server) backendPermission(path string) string {
	p := strings.TrimPrefix(path, "/api/v1/admin/")
	switch {
	case strings.HasPrefix(p, "roles"), p == "members", strings.HasSuffix(p, "/roles"):
		return store.PermissionRolesManage
	case strings.HasPrefix(p, "members/") && strings.HasSuffix(p, "/restriction"):
		return store.PermissionMembersRestrict
	case strings.HasPrefix(p, "members/"):
		return store.PermissionRolesManage
	case p == "comments":
		return store.PermissionCommentsModerate
	case p == "media" || strings.HasPrefix(p, "media/") || p == "media-groups" || strings.HasPrefix(p, "media-groups/"):
		return store.PermissionMediaManage
	case p == "export":
		return store.PermissionDataExport
	case p == "site-layout" || p == "page-options" || p == "reading-settings" || p == "security-policy" || p == "comment-policy" || p == "themes" || p == "theme" || p == "modules":
		return store.PermissionSettingsManage
	case p == "categories" || strings.HasPrefix(p, "categories/") || p == "taxonomies" || p == "page-templates" || p == "entries" || strings.HasPrefix(p, "entries/") || p == "preview" || strings.HasPrefix(p, "preview/") || p == "plugins":
		// Ownership and action capabilities are checked by the handler.
		return "entries"
	}
	segment, _, _ := strings.Cut(p, "/")
	if permission, ok := s.adminAPIPermissions[segment]; ok && segment != "" {
		return permission
	}
	return "unknown"
}

// visibleAdminSections filters the assembled navigation for one identity.
// The browser repeats the checks for individual controls; the server decides
// which sections and views exist on the page at all.
func (s *Server) visibleAdminSections(identity *auth.Identity) []adminSection {
	result := make([]adminSection, 0, len(s.adminSections))
	for _, section := range s.adminSections {
		views := make([]adminView, 0, len(section.Views))
		for _, view := range section.Views {
			required := view.Permissions
			if len(required) == 0 {
				required = section.Permissions
			}
			if anyPermitted(identity, required) {
				views = append(views, view)
			}
		}
		visible := false
		for _, view := range views {
			if !view.Hidden {
				visible = true
				break
			}
		}
		if !visible {
			continue
		}
		section.Views = views
		result = append(result, section)
	}
	return result
}

func anyPermitted(identity *auth.Identity, permissions []string) bool {
	for _, permission := range permissions {
		if permitted(identity, permission) {
			return true
		}
	}
	return false
}
