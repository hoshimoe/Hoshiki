package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

// adminSiteProvider must match the issuer adminUploadFixture gives the owner.
const adminSiteProvider = "https://upload-fixture.invalid"

// adminSite is a site with its owner plus one member for each shape of admin
// access that the shell and the API tell apart. A request picks its member
// through the session cookie; the empty session is anonymous.
type adminSite struct {
	s       *Server
	db      *store.Store
	members map[string]string
}

func newAdminSite(t *testing.T) *adminSite {
	t.Helper()
	s, db := adminUploadFixture(t)
	fixtureAuth := s.auth.(*browserFixtureAuth)
	owner := fixtureAuth.identity.MemberID
	policy := store.DefaultAccessPolicy()
	policy.Roles = append(policy.Roles,
		store.AccessRole{ID: "writer", Name: "Writer", Permissions: []string{store.PermissionAdminAccess, store.PermissionEntriesCreate, store.PermissionEntriesEditOwn}},
		store.AccessRole{ID: "editor", Name: "Editor", Permissions: []string{store.PermissionAdminAccess, store.PermissionEntriesCreate, store.PermissionEntriesEditOwn, store.PermissionEntriesEditAll}},
		store.AccessRole{ID: "linker", Name: "Linker", Permissions: []string{store.PermissionAdminAccess, store.PermissionLinksManage}},
	)
	if _, err := db.SetAccessPolicy(t.Context(), owner, policy.Revision, policy.Roles, policy.DefaultRoleIDs, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	site := &adminSite{s: s, db: db, members: map[string]string{"owner": owner}}
	fixtureAuth.readers = map[string]auth.Identity{}
	// The reader keeps the default role: comments only, no admin access.
	for _, member := range []struct{ session, role string }{{"writer", "writer"}, {"editor", "editor"}, {"linker", "linker"}, {"moderator", "moderator"}, {"reader", ""}} {
		id, err := db.ResolveMember(t.Context(), adminSiteProvider, member.session, member.session)
		if err != nil {
			t.Fatal(err)
		}
		if member.role != "" {
			if _, err = db.SetMemberRoles(t.Context(), owner, id, 0, []string{member.role}, store.ID(), true); err != nil {
				t.Fatal(err)
			}
		}
		site.members[member.session] = id
		fixtureAuth.readers[member.session] = auth.Identity{MemberID: id, Issuer: adminSiteProvider, Subject: member.session, DisplayName: member.session, CSRFToken: "fixture-csrf"}
	}
	return site
}

func (a *adminSite) get(session, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, a.s.cfg.PublicURL+path, nil)
	switch session {
	case "":
	case "owner":
		r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
	default:
		r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: session})
	}
	w := httptest.NewRecorder()
	a.s.ServeHTTP(w, r)
	return w
}

// seed creates an entry for the member behind a session and moves it to the
// requested status: draft, published, or trash (published, then trashed).
func (a *adminSite) seed(t *testing.T, session string, in store.EntryInput, status string) store.Entry {
	t.Helper()
	actor := a.members[session]
	if in.Title == "" {
		in.Title = in.Slug
	}
	if in.Body == "" {
		in.Body = "Body of " + in.Slug
	}
	in.AllowComments = true
	entry, err := a.db.CreateEntry(t.Context(), actor, in, store.ID())
	if err != nil {
		t.Fatal(in.Slug, err)
	}
	if status == "published" || status == "trash" {
		if entry, err = a.db.PublishEntry(t.Context(), actor, entry.ID, entry.Revision, store.ID()); err != nil {
			t.Fatal(in.Slug, err)
		}
	}
	if status == "trash" {
		if entry, err = a.db.SetEntryState(t.Context(), actor, entry.ID, entry.Revision, "trash", store.ID()); err != nil {
			t.Fatal(in.Slug, err)
		}
	}
	return entry
}

// seedEntryMatrix gives three authors entries in every status. Only the first
// entry belongs to a category.
func (a *adminSite) seedEntryMatrix(t *testing.T) {
	t.Helper()
	notes := []store.Taxonomy{{Kind: "category", Name: "Notes", Slug: "notes"}}
	for _, e := range []struct {
		session, kind, slug, status string
		taxonomies                  []store.Taxonomy
	}{
		{"owner", "post", "owner-published", "published", notes},
		{"owner", "post", "owner-draft", "draft", nil},
		{"owner", "post", "owner-trash", "trash", nil},
		{"owner", "page", "owner-page", "published", nil},
		{"writer", "post", "writer-published", "published", nil},
		{"writer", "post", "writer-draft", "draft", nil},
		{"writer", "post", "writer-trash", "trash", nil},
		{"writer", "page", "writer-page", "draft", nil},
		{"editor", "post", "editor-published", "published", nil},
	} {
		a.seed(t, e.session, store.EntryInput{Kind: e.kind, Slug: e.slug, Taxonomies: e.taxonomies}, e.status)
	}
}

func adminErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("not an error response: %q", w.Body.String())
	}
	return body.Error.Code
}

// adminOutline summarizes sections as "section:view,view".
func adminOutline(sections []adminSection) []string {
	outline := make([]string, 0, len(sections))
	for _, section := range sections {
		views := make([]string, 0, len(section.Views))
		for _, view := range section.Views {
			views = append(views, view.ID)
		}
		outline = append(outline, section.ID+":"+strings.Join(views, ","))
	}
	return outline
}

// adminSections lists every core section and module section in navigation
// order, with the browser script each one loads.
var adminSections = []struct{ id, script string }{
	{"entries", "admin-entries.js"}, {"comments", "admin-comments.js"}, {"media", "admin-media.js"},
	{"links", "modules/friends/admin-links.js"}, {"linkapply", "modules/linkapply/admin-linkapply.js"}, {"circle", "modules/circle/admin-circle.js"}, {"notices", "modules/notices/admin-notices.js"}, {"roles", "admin-people.js"}, {"settings", "admin-settings.js"},
}

var adminEntryRoutes = []string{"entries/posts", "entries/pages", "entries/categories", "entries/editor"}

var adminAllRoutes = append(slices.Clone(adminEntryRoutes),
	"comments/list", "comments/settings",
	"media/library", "media/stickers", "media/my-stickers",
	"links/list", "links/settings",
	"linkapply/applications", "linkapply/settings",
	"circle/sources", "circle/items", "circle/settings",
	"notices/list",
	"roles/groups", "roles/members",
	"settings/appearance", "settings/home", "settings/reading", "settings/tools",
)

func TestAdminPageRendersOnlyPermittedSections(t *testing.T) {
	site := newAdminSite(t)
	for _, test := range []struct {
		session  string
		sections []string
		routes   []string
		home     string
	}{
		{"owner", []string{"entries", "comments", "media", "links", "linkapply", "circle", "notices", "roles", "settings"}, adminAllRoutes, "entries/posts"},
		{"writer", []string{"entries"}, adminEntryRoutes, "entries/posts"},
		{"editor", []string{"entries"}, adminEntryRoutes, "entries/posts"},
		{"moderator", []string{"comments"}, []string{"comments/list"}, "comments/list"},
		{"linker", []string{"links", "linkapply", "circle"}, []string{"links/list", "linkapply/applications", "circle/sources", "circle/items"}, "links/list"},
	} {
		t.Run(test.session, func(t *testing.T) {
			w := site.get(test.session, "/admin")
			if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("status %d, cache %q", w.Code, w.Header().Get("Cache-Control"))
			}
			body := w.Body.String()
			expect := func(want bool, marker string) {
				t.Helper()
				if strings.Contains(body, marker) != want {
					t.Errorf("page contains %q = %v, want %v", marker, !want, want)
				}
			}
			for _, section := range adminSections {
				present := slices.Contains(test.sections, section.id)
				expect(present, `data-admin-section-link="`+section.id+`"`)
				expect(present, `data-admin-section="`+section.id+`"`)
				expect(present, `src="/assets/`+section.script)
			}
			for _, route := range adminAllRoutes {
				expect(slices.Contains(test.routes, route), `data-admin-view="`+route+`"`)
			}
			// Only the friends section comes from a module, and the editor is
			// reachable by route without a place in the section navigation.
			expect(slices.Contains(test.sections, "links"), `data-admin-module="friends"`)
			expect(false, `data-admin-view-link="entries/editor"`)
			expect(true, `data-default-route="`+test.home+`"`)
			expect(true, `src="/assets/admin.js`)
			expect(false, "site-header")
			expect(false, "site-footer")
			for _, section := range adminSections {
				if slices.Contains(test.sections, section.id) && strings.Count(body, "/assets/"+section.script) != 1 {
					t.Errorf("%s is loaded %d times", section.script, strings.Count(body, "/assets/"+section.script))
				}
			}
		})
	}
}

func TestAdminPageSectionOrderAndScriptLoading(t *testing.T) {
	site := newAdminSite(t)
	body := site.get("owner", "/admin").Body.String()
	previous := -1
	for _, section := range adminSections {
		at := strings.Index(body, `data-admin-section-link="`+section.id+`"`)
		if at <= previous {
			t.Fatalf("navigation lists %s at %d after %d", section.id, at, previous)
		}
		previous = at
	}
	// The runtime must be defined before the section scripts register views.
	runtime := strings.Index(body, `src="/assets/admin.js`)
	if shared := strings.Index(body, `src="/assets/site.js`); shared < 0 || runtime <= shared {
		t.Fatalf("site.js at %d, admin.js at %d", shared, runtime)
	}
	for _, section := range adminSections {
		tag := strings.Index(body, `src="/assets/`+section.script)
		if tag <= runtime {
			t.Fatalf("%s at %d does not follow admin.js at %d", section.script, tag, runtime)
		}
		start := strings.LastIndex(body[:tag], "<script")
		if !strings.Contains(body[start:tag], "defer") {
			t.Fatalf("%s is not deferred", section.script)
		}
	}
}

func TestAdminPageGateForAnonymousAndNonAdminMembers(t *testing.T) {
	site := newAdminSite(t)
	w := site.get("", "/admin")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/login?") || !strings.Contains(w.Header().Get("Location"), "return=%2Fadmin") {
		t.Fatalf("anonymous /admin: %d %q", w.Code, w.Header().Get("Location"))
	}
	// A signed-in member without admin.access gets a themed HTML 403 refusal,
	// never the shell or raw JSON: the gate decides before the page is rendered.
	w = site.get("reader", "/admin")
	body := w.Body.String()
	if w.Code != http.StatusForbidden || !strings.Contains(w.Header().Get("Content-Type"), "text/html") || strings.Contains(body, "data-admin") {
		t.Fatalf("member without admin.access: %d %q %s", w.Code, w.Header().Get("Content-Type"), body)
	}
	for _, marker := range []string{`class="empty-state forbidden-state"`, `href="/account"`, `href="/"`, `href="/login?return=/admin"`} {
		if !strings.Contains(body, marker) {
			t.Errorf("forbidden page missing %q", marker)
		}
	}
	for _, path := range []string{"/api/v1/admin/entries", "/api/v1/admin/comments", "/api/v1/admin/links", "/api/v1/admin/nonexistent"} {
		if w = site.get("", path); w.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s = %d", path, w.Code)
		}
		if w = site.get("reader", path); w.Code != http.StatusForbidden || adminErrorCode(t, w) != "hoshiki.forbidden" {
			t.Errorf("member without admin.access %s = %d", path, w.Code)
		}
	}
}

func TestAdminModuleAPIAuthorizationFollowsTheModulePermission(t *testing.T) {
	site := newAdminSite(t)
	for _, test := range []struct {
		session, path string
		want          int
	}{
		{"owner", "/api/v1/admin/links", 200},
		{"linker", "/api/v1/admin/links", 200},
		{"moderator", "/api/v1/admin/links", 403},
		{"writer", "/api/v1/admin/links", 403},
		{"editor", "/api/v1/admin/links", 403},
		{"owner", "/api/v1/admin/link-apply/applications", 200},
		{"linker", "/api/v1/admin/link-apply/applications", 200},
		{"moderator", "/api/v1/admin/link-apply/applications", 403},
		{"owner", "/api/v1/admin/link-apply-settings", 200},
		{"linker", "/api/v1/admin/link-apply-settings", 403},
		{"owner", "/api/v1/admin/circle/sources", 200},
		{"linker", "/api/v1/admin/circle/sources", 200},
		{"moderator", "/api/v1/admin/circle/sources", 403},
		{"owner", "/api/v1/admin/circle-settings", 200},
		{"linker", "/api/v1/admin/circle-settings", 403},
		// Sub-paths use the permission of their segment. The linker passes the
		// gate and the handler reports the missing record.
		{"owner", "/api/v1/admin/links/missing", 404},
		{"linker", "/api/v1/admin/links/missing", 404},
		{"moderator", "/api/v1/admin/links/missing", 403},
		// A path no part of the core or a module decided about is closed to
		// everyone, the owner included, because no role can hold "unknown".
		{"owner", "/api/v1/admin/nonexistent", 403},
		{"editor", "/api/v1/admin/nonexistent", 403},
		{"linker", "/api/v1/admin/nonexistent", 403},
		{"owner", "/api/v1/admin/links-extra", 403},
		{"moderator", "/api/v1/admin/comments", 200},
	} {
		if w := site.get(test.session, test.path); w.Code != test.want {
			t.Errorf("%s %s = %d, want %d: %s", test.session, test.path, w.Code, test.want, w.Body.String())
		}
	}
}

func TestBackendPermissionDecisions(t *testing.T) {
	s, _, _ := fixture(t)
	for path, want := range map[string]string{
		"/api/v1/admin/roles":                   store.PermissionRolesManage,
		"/api/v1/admin/members":                 store.PermissionRolesManage,
		"/api/v1/admin/members/x/roles":         store.PermissionRolesManage,
		"/api/v1/admin/members/x/restriction":   store.PermissionMembersRestrict,
		"/api/v1/admin/comments":                store.PermissionCommentsModerate,
		"/api/v1/admin/media":                   store.PermissionMediaManage,
		"/api/v1/admin/media/abc":               store.PermissionMediaManage,
		"/api/v1/admin/export":                  store.PermissionDataExport,
		"/api/v1/admin/site-layout":             store.PermissionSettingsManage,
		"/api/v1/admin/page-options":            store.PermissionSettingsManage,
		"/api/v1/admin/reading-settings":        store.PermissionSettingsManage,
		"/api/v1/admin/security-policy":         store.PermissionSettingsManage,
		"/api/v1/admin/comment-policy":          store.PermissionSettingsManage,
		"/api/v1/admin/themes":                  store.PermissionSettingsManage,
		"/api/v1/admin/theme":                   store.PermissionSettingsManage,
		"/api/v1/admin/categories":              "entries",
		"/api/v1/admin/taxonomies":              "entries",
		"/api/v1/admin/page-templates":          "entries",
		"/api/v1/admin/entries":                 "entries",
		"/api/v1/admin/entries/abc":             "entries",
		"/api/v1/admin/entries/abc/revisions":   "entries",
		"/api/v1/admin/entries/abc/publish":     "entries",
		"/api/v1/admin/entries/abc/schedule":    "entries",
		"/api/v1/admin/preview":                 "entries",
		"/api/v1/admin/preview/session":         "entries",
		"/api/v1/admin/plugins":                 "entries",
		"/api/v1/admin/links":                   store.PermissionLinksManage,
		"/api/v1/admin/links/abc":               store.PermissionLinksManage,
		"/api/v1/admin/link-apply/applications": store.PermissionLinksManage,
		"/api/v1/admin/link-apply-settings":     store.PermissionSettingsManage,
		"/api/v1/admin/circle/sources":          store.PermissionLinksManage,
		"/api/v1/admin/circle-settings":         store.PermissionSettingsManage,
		"/api/v1/admin/links-extra":             "unknown",
		"/api/v1/admin/nonexistent":             "unknown",
		"/api/v1/admin/nonexistent/links":       "unknown",
		"/api/v1/admin/":                        "unknown",
		"/api/v1/admin":                         "unknown",
		"/api/v1/admin/unknown":                 "unknown",
		"/api/v1/admin/reading-settings-extra":  "unknown",
	} {
		if got := s.backendPermission(path); got != want {
			t.Errorf("backendPermission(%q) = %q, want %q", path, got, want)
		}
	}
}

// coreAdminSegments are the first path segments of the core admin API.
var coreAdminSegments = []string{
	"roles", "members", "comments", "media", "export", "site-layout", "page-options", "reading-settings",
	"security-policy", "comment-policy", "themes", "theme", "categories", "taxonomies", "page-templates", "entries", "preview", "plugins",
}

func TestEveryCoreAdminAPISegmentHasAnAuthorizationDecision(t *testing.T) {
	s, _, _ := fixture(t)
	for _, segment := range coreAdminSegments {
		if !coreAdminAPISegment(segment) {
			t.Errorf("%s is not reserved for the core", segment)
		}
		if got := s.backendPermission("/api/v1/admin/" + segment); got == "unknown" {
			t.Errorf("core segment %s has no authorization decision", segment)
		}
	}
	for _, segment := range []string{"links", "gallery", ""} {
		if coreAdminAPISegment(segment) {
			t.Errorf("%q is reserved for the core", segment)
		}
	}
}

// adminFakeModule is a module with scripted sections and API segments.
type adminFakeModule struct {
	id          string
	unavailable bool
	sections    []adminSection
	api         map[string]string
	mounted     int
}

func (m *adminFakeModule) ID() string                             { return m.id }
func (m *adminFakeModule) Available(store.Repository) bool        { return !m.unavailable }
func (m *adminFakeModule) Routes(*Server)                         { m.mounted++ }
func (m *adminFakeModule) AdminAPIPermissions() map[string]string { return m.api }

func TestMountModulesAssemblesSectionsAndRejectsConflicts(t *testing.T) {
	_, db, _ := fixture(t)
	gallery := func() *adminFakeModule {
		return &adminFakeModule{id: "gallery", api: map[string]string{"gallery": store.PermissionMediaManage}, sections: []adminSection{
			{ID: "gallery", Label: "相簿", Order: 35, Views: []adminView{{ID: "list", Label: "相簿", Permissions: []string{store.PermissionMediaManage}, Template: "t"}}},
		}}
	}
	mount := func(modules ...module) (*Server, error) {
		s := &Server{db: db, mux: http.NewServeMux(), adminContributions: map[string]*adminui.Contribution{}}
		for _, legacy := range modules {
			m, ok := legacy.(*adminFakeModule)
			if !ok || m.unavailable || len(m.sections) == 0 {
				continue
			}
			c := &adminui.Contribution{}
			for index, section := range m.sections {
				name := fmt.Sprintf("module.%s.view%d", m.id, index)
				if section.Label == "" {
					section.Label = section.ID
				}
				if len(section.Views) == 0 {
					section.Views = []adminView{{ID: "list", Label: "List", Permissions: []string{store.PermissionMediaManage}}}
				}
				for i := range section.Views {
					section.Views[i].Template = name
				}
				c.Sections = append(c.Sections, adminui.Section{ID: section.ID, Label: section.Label, Order: section.Order, Permissions: section.Permissions, Views: section.Views})
				c.Templates += fmt.Sprintf(`{{define %q}}View{{end}}`, name)
			}
			s.adminContributions[m.id] = c
		}
		return s, s.mountModules(modules)
	}

	s, err := mount(gallery())
	if err != nil {
		t.Fatal(err)
	}
	if got := adminOutline(s.adminSections); !slices.Equal(got, []string{
		"entries:posts,pages,categories,editor", "comments:list,settings", "media:library,stickers,my-stickers",
		"gallery:list", "roles:groups,members", "settings:appearance,home,reading,modules,tools",
	}) {
		t.Fatalf("sections: %q", got)
	}
	var injected adminSection
	for _, section := range s.adminSections {
		if section.ID == "gallery" {
			injected = section
		}
	}
	if injected.Module != "gallery" || len(s.modules) != 1 || s.modules[0].ID() != "gallery" {
		t.Fatalf("injected section %+v, modules %v", injected, s.modules)
	}
	if got := s.backendPermission("/api/v1/admin/gallery/photos"); got != store.PermissionMediaManage {
		t.Fatalf("module segment authorizes %q", got)
	}
	// The module's own permission decides whether its section is visible.
	for permission, want := range map[string][]string{store.PermissionMediaManage: {"media:library", "gallery:list"}, store.PermissionCommentsModerate: {"comments:list"}} {
		if got := adminOutline(s.visibleAdminSections(&auth.Identity{Permissions: []string{permission}})); !slices.Equal(got, want) {
			t.Errorf("%s sees %q, want %q", permission, got, want)
		}
	}

	conflict := func(sections ...adminSection) *adminFakeModule {
		return &adminFakeModule{id: "conflict", sections: sections}
	}
	for _, test := range []struct {
		name    string
		modules []module
		want    string
	}{
		{"core section", []module{conflict(adminSection{ID: "entries"})}, "duplicate admin module id: entries"},
		{"section from an earlier module", []module{gallery(), conflict(adminSection{ID: "gallery"})}, "duplicate admin module id: gallery"},
		{"section twice in one module", []module{conflict(adminSection{ID: "twice"}, adminSection{ID: "twice"})}, "module \"conflict\": invalid admin contribution"},
		{"segment of another module", []module{friendsModule{}, &adminFakeModule{id: "conflict", api: map[string]string{"links": store.PermissionLinksManage}}}, "duplicate admin module id: api:links"},
		{"segment from an earlier module", []module{gallery(), &adminFakeModule{id: "conflict", api: map[string]string{"gallery": store.PermissionMediaManage}}}, "duplicate admin module id: api:gallery"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := mount(test.modules...); err == nil || err.Error() != test.want {
				t.Fatalf("error %v, want %q", err, test.want)
			}
		})
	}
	for _, segment := range coreAdminSegments {
		t.Run("core segment "+segment, func(t *testing.T) {
			module := &adminFakeModule{id: "conflict", api: map[string]string{segment: store.PermissionLinksManage}}
			if _, err := mount(module); err == nil || err.Error() != "duplicate admin module id: api:"+segment {
				t.Fatalf("module took over %s: %v", segment, err)
			}
			if module.mounted != 0 {
				t.Fatal("rejected module still mounted its routes")
			}
		})
	}

	// A module the storage provider cannot back adds nothing, whatever it
	// would have claimed.
	absent := &adminFakeModule{id: "absent", unavailable: true, api: map[string]string{"comments": "x"}, sections: []adminSection{{ID: "entries"}}}
	s, err = mount(absent)
	if err != nil || absent.mounted != 0 || len(s.modules) != 0 || len(s.adminSections) != 5 {
		t.Fatalf("unavailable module: %v, mounted %d, %d modules, %d sections", err, absent.mounted, len(s.modules), len(s.adminSections))
	}
	mounted := gallery()
	if s, err = mount(mounted, friendsModule{}); err != nil || mounted.mounted != 1 || len(s.modules) != 2 {
		t.Fatalf("two modules: %v, mounted %d, %d modules", err, mounted.mounted, len(s.modules))
	}
}

func TestVisibleAdminSectionsFollowViewPermissions(t *testing.T) {
	s, _, _ := fixture(t)
	for _, test := range []struct {
		name        string
		permissions []string
		want        []string
	}{
		{"owner", store.PermissionCatalog(), []string{
			"entries:posts,pages,categories,editor", "comments:list,settings", "media:library,stickers,my-stickers",
			"links:list,settings", "linkapply:applications,settings", "circle:sources,items,settings", "notices:list", "roles:groups,members", "settings:appearance,home,reading,modules,tools",
		}},
		{"author", []string{store.PermissionAdminAccess, store.PermissionEntriesCreate, store.PermissionEntriesEditOwn}, []string{"entries:posts,pages,categories,editor"}},
		{"creator only", []string{store.PermissionEntriesCreate}, []string{"entries:posts,pages,categories,editor"}},
		{"moderator", []string{store.PermissionAdminAccess, store.PermissionCommentsModerate, store.PermissionMembersRestrict}, []string{"comments:list"}},
		{"settings manager", []string{store.PermissionAdminAccess, store.PermissionSettingsManage}, []string{"comments:settings", "links:settings", "linkapply:settings", "circle:settings", "notices:list", "settings:appearance,home,reading,modules"}},
		{"media manager", []string{store.PermissionMediaManage}, []string{"media:library"}},
		{"sticker manager", []string{store.PermissionEmotesManage}, []string{"media:stickers,my-stickers"}},
		{"link manager", []string{store.PermissionLinksManage}, []string{"links:list", "linkapply:applications", "circle:sources,items"}},
		{"exporter", []string{store.PermissionDataExport}, []string{"settings:tools"}},
		{"role manager", []string{store.PermissionRolesManage}, []string{"roles:groups,members"}},
		{"admin access only", []string{store.PermissionAdminAccess}, []string{}},
		{"reader", []string{store.PermissionCommentsCreate, store.PermissionCommentsReply}, []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := adminOutline(s.visibleAdminSections(&auth.Identity{Permissions: test.permissions})); !slices.Equal(got, test.want) {
				t.Fatalf("sections %q, want %q", got, test.want)
			}
		})
	}
	if got := s.visibleAdminSections(nil); len(got) != 0 {
		t.Fatalf("anonymous sees %v", adminOutline(got))
	}

	// A section stays out of the navigation when nothing visible in it is
	// permitted, even if its hidden editor view is.
	synthetic := &Server{adminSections: []adminSection{{ID: "demo", Permissions: []string{"demo.read"}, Views: []adminView{
		{ID: "list", Label: "List"},
		{ID: "stats", Label: "Stats", Permissions: []string{"demo.stats"}},
		{ID: "editor", Label: "Editor", Permissions: []string{"demo.edit"}, Hidden: true},
	}}}}
	for _, test := range []struct {
		permissions []string
		want        []string
	}{
		{[]string{"demo.edit"}, []string{}},
		{[]string{"demo.stats"}, []string{"demo:stats"}},
		{[]string{"demo.read"}, []string{"demo:list"}},
		{[]string{"demo.read", "demo.edit"}, []string{"demo:list,editor"}},
		{[]string{"demo.read", "demo.stats", "demo.edit"}, []string{"demo:list,stats,editor"}},
	} {
		if got := adminOutline(synthetic.visibleAdminSections(&auth.Identity{Permissions: test.permissions})); !slices.Equal(got, test.want) {
			t.Errorf("%v sees %q, want %q", test.permissions, got, test.want)
		}
	}
	if len(synthetic.adminSections[0].Views) != 3 {
		t.Fatal("filtering changed the assembled navigation")
	}
}

type adminEntryList struct {
	Items      []store.Entry  `json:"items"`
	Total      int            `json:"total"`
	Page       int            `json:"page"`
	PageSize   int            `json:"page_size"`
	Scope      string         `json:"scope"`
	CanViewAll bool           `json:"can_view_all"`
	Counts     map[string]int `json:"counts"`
}

func (a *adminSite) entryList(t *testing.T, session, query string) adminEntryList {
	t.Helper()
	w := a.get(session, "/api/v1/admin/entries"+query)
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", session, query, w.Code, w.Body.String())
	}
	var list adminEntryList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func adminSlugs(items []store.Entry) []string {
	slugs := make([]string, 0, len(items))
	for _, item := range items {
		slugs = append(slugs, item.Slug)
	}
	slices.Sort(slugs)
	return slugs
}

// adminWant sorts the expected slugs so cases can list them by meaning.
func adminWant(slugs ...string) []string {
	slices.Sort(slugs)
	return slugs
}

func TestAdminEntriesListScopeAndStatusFilters(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)
	every := adminWant("owner-published", "owner-draft", "owner-trash", "owner-page", "writer-published", "writer-draft", "writer-trash", "writer-page", "editor-published")
	writerOwn := adminWant("writer-published", "writer-draft", "writer-trash", "writer-page")
	for _, test := range []struct {
		name, session, query string
		scope                string
		canViewAll           bool
		want                 []string
	}{
		{"owner default lists everything", "owner", "", "all", true, every},
		{"owner explicit all", "owner", "?scope=all", "all", true, every},
		{"owner active excludes trash", "owner", "?status=active", "all", true, adminWant("owner-published", "owner-draft", "owner-page", "writer-published", "writer-draft", "writer-page", "editor-published")},
		{"owner published", "owner", "?status=published", "all", true, adminWant("owner-published", "owner-page", "writer-published", "editor-published")},
		{"owner draft", "owner", "?status=draft", "all", true, adminWant("owner-draft", "writer-draft", "writer-page")},
		{"owner trash", "owner", "?status=trash", "all", true, adminWant("owner-trash", "writer-trash")},
		{"owner pages", "owner", "?kind=page", "all", true, adminWant("owner-page", "writer-page")},
		{"owner active posts", "owner", "?kind=post&status=active", "all", true, adminWant("owner-published", "owner-draft", "writer-published", "writer-draft", "editor-published")},
		{"owner search", "owner", "?q=owner", "all", true, adminWant("owner-published", "owner-draft", "owner-trash", "owner-page")},
		{"owner search among active", "owner", "?q=owner&status=active", "all", true, adminWant("owner-published", "owner-draft", "owner-page")},
		{"owner category", "owner", "?category=notes", "all", true, adminWant("owner-published")},
		{"owner category among trash", "owner", "?category=notes&status=trash", "all", true, adminWant()},
		{"owner mine", "owner", "?scope=mine", "mine", true, adminWant("owner-published", "owner-draft", "owner-trash", "owner-page")},
		{"owner mine active", "owner", "?scope=mine&status=active", "mine", true, adminWant("owner-published", "owner-draft", "owner-page")},
		{"owner mine trash", "owner", "?scope=mine&status=trash", "mine", true, adminWant("owner-trash")},
		{"owner mine pages", "owner", "?scope=mine&kind=page", "mine", true, adminWant("owner-page")},
		{"editor default lists everything", "editor", "", "all", true, every},
		{"editor mine", "editor", "?scope=mine", "mine", true, adminWant("editor-published")},
		{"editor mine active", "editor", "?scope=mine&status=active", "mine", true, adminWant("editor-published")},
		{"author default is limited to own", "writer", "", "mine", false, writerOwn},
		{"author cannot widen with scope=all", "writer", "?scope=all", "mine", false, writerOwn},
		{"author explicit mine", "writer", "?scope=mine", "mine", false, writerOwn},
		{"author active", "writer", "?status=active", "mine", false, adminWant("writer-published", "writer-draft", "writer-page")},
		{"author trash with scope=all", "writer", "?status=trash&scope=all", "mine", false, adminWant("writer-trash")},
		{"author pages with scope=all", "writer", "?kind=page&scope=all", "mine", false, adminWant("writer-page")},
		{"author cannot search other authors", "writer", "?q=owner&scope=all", "mine", false, adminWant()},
		{"author cannot reach other categories", "writer", "?category=notes&scope=all", "mine", false, adminWant()},
	} {
		t.Run(test.name, func(t *testing.T) {
			list := site.entryList(t, test.session, test.query)
			if got := adminSlugs(list.Items); !slices.Equal(got, test.want) || list.Total != len(test.want) {
				t.Fatalf("listed %q (total %d), want %q", got, list.Total, test.want)
			}
			if list.Scope != test.scope || list.CanViewAll != test.canViewAll {
				t.Fatalf("scope %q, can_view_all %v; want %q, %v", list.Scope, list.CanViewAll, test.scope, test.canViewAll)
			}
			if list.Counts != nil {
				t.Fatalf("counts present without counts=1: %v", list.Counts)
			}
			if list.Scope == "mine" {
				for _, item := range list.Items {
					if item.AuthorID != site.members[test.session] {
						t.Fatalf("%s listed %s written by %s", test.session, item.Slug, item.AuthorID)
					}
				}
			}
		})
	}
}

func TestAdminEntriesListKeepsItsResponseShape(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)
	for _, test := range []struct {
		query string
		keys  []string
	}{
		{"", []string{"can_view_all", "items", "page", "page_size", "scope", "taxonomies", "total"}},
		{"?counts=0", []string{"can_view_all", "items", "page", "page_size", "scope", "taxonomies", "total"}},
		{"?counts=1", []string{"can_view_all", "counts", "items", "page", "page_size", "scope", "taxonomies", "total"}},
	} {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(site.get("owner", "/api/v1/admin/entries"+test.query).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, test.keys) {
			t.Errorf("%q responds with %v, want %v", test.query, got, test.keys)
		}
		if raw, ok := body["counts"]; ok {
			var counts map[string]int
			if err := json.Unmarshal(raw, &counts); err != nil || len(counts) != 5 {
				t.Errorf("counts %s: %v", raw, err)
			}
			for _, status := range []string{"active", "published", "scheduled", "draft", "trash"} {
				if _, ok := counts[status]; !ok {
					t.Errorf("counts lack %q: %s", status, raw)
				}
			}
		}
	}
	// The unscoped writer route shares the handler and its additions.
	w := site.get("writer", "/api/v1/entries?status=active&counts=1")
	var list adminEntryList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK || list.Scope != "mine" || list.CanViewAll || list.Counts["active"] != 3 || list.Total != 3 {
		t.Fatalf("/api/v1/entries: %d %s", w.Code, w.Body.String())
	}
}

func TestAdminEntriesCountsFollowKindAndScope(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)
	counts := func(active, published, draft, trash int) map[string]int {
		return map[string]int{"active": active, "published": published, "scheduled": 0, "draft": draft, "trash": trash}
	}
	for _, test := range []struct {
		name, session, query string
		scope                string
		want                 map[string]int
	}{
		{"owner all kinds", "owner", "?counts=1", "all", counts(7, 4, 3, 2)},
		{"owner posts", "owner", "?counts=1&kind=post", "all", counts(5, 3, 2, 2)},
		{"owner pages", "owner", "?counts=1&kind=page", "all", counts(2, 1, 1, 0)},
		{"owner mine", "owner", "?counts=1&scope=mine", "mine", counts(3, 2, 1, 1)},
		{"owner mine posts", "owner", "?counts=1&scope=mine&kind=post", "mine", counts(2, 1, 1, 1)},
		{"owner mine pages", "owner", "?counts=1&scope=mine&kind=page", "mine", counts(1, 1, 0, 0)},
		{"editor all", "editor", "?counts=1", "all", counts(7, 4, 3, 2)},
		{"editor mine", "editor", "?counts=1&scope=mine", "mine", counts(1, 1, 0, 0)},
		{"author", "writer", "?counts=1", "mine", counts(3, 1, 2, 1)},
		{"author asking for everyone", "writer", "?counts=1&scope=all", "mine", counts(3, 1, 2, 1)},
		{"author posts", "writer", "?counts=1&kind=post", "mine", counts(2, 1, 1, 1)},
		{"author pages", "writer", "?counts=1&kind=page&scope=all", "mine", counts(1, 0, 1, 0)},
		// The tabs describe the whole scope: neither the active tab, the search
		// box, the category nor the page being viewed change them.
		{"unaffected by status, search, category and page", "owner", "?counts=1&kind=post&status=trash&q=writer&category=notes&page=2&limit=1", "all", counts(5, 3, 2, 2)},
		{"unaffected by search for an author", "writer", "?counts=1&q=nothing-matches", "mine", counts(3, 1, 2, 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			list := site.entryList(t, test.session, test.query)
			if !maps.Equal(list.Counts, test.want) || list.Scope != test.scope {
				t.Fatalf("counts %v in scope %q, want %v in %q", list.Counts, list.Scope, test.want, test.scope)
			}
		})
	}
	// The list beside the counts still follows its own filters.
	list := site.entryList(t, "owner", "?counts=1&kind=post&status=trash&q=writer&category=notes")
	if list.Total != 0 || len(list.Items) != 0 || list.Counts["active"] != 5 {
		t.Fatalf("filtered list %d/%d with counts %v", len(list.Items), list.Total, list.Counts)
	}
	list = site.entryList(t, "owner", "?counts=1&status=trash")
	if list.Total != 2 || list.Counts["trash"] != 2 || list.Counts["active"] != 7 {
		t.Fatalf("trash tab: total %d, counts %v", list.Total, list.Counts)
	}
}

func TestAdminEntriesActiveStatusPagesThroughTheWholeSet(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)
	seen := map[string]bool{}
	for page, size := range map[int]int{1: 3, 2: 3, 3: 1, 4: 0} {
		list := site.entryList(t, "owner", "?status=active&limit=3&page="+string(rune('0'+page)))
		if list.Total != 7 || list.Page != page || list.PageSize != 3 || len(list.Items) != size {
			t.Fatalf("page %d: %d items of %d (page %d, size %d)", page, len(list.Items), list.Total, list.Page, list.PageSize)
		}
		for _, item := range list.Items {
			if item.Status == "trash" || seen[item.ID] {
				t.Fatalf("page %d lists %s (%s) twice or from the trash", page, item.Slug, item.Status)
			}
			seen[item.ID] = true
		}
	}
	if len(seen) != 7 {
		t.Fatalf("pages covered %d entries", len(seen))
	}
}

func TestAdminEntriesRejectsUnknownFilterValues(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)
	for _, session := range []string{"owner", "editor", "writer"} {
		for _, query := range []string{
			"?status=bogus", "?status=ACTIVE", "?status=Active", "?status=active,draft", "?status=archived", "?status=%20",
			"?scope=everyone", "?scope=ALL", "?scope=Mine", "?scope=all,mine", "?scope=%20", "?scope=mine&scope=all",
			"?kind=bogus", "?counts=1&status=bogus", "?counts=1&scope=bogus",
		} {
			w := site.get(session, "/api/v1/admin/entries"+query)
			if w.Code != http.StatusUnprocessableEntity || adminErrorCode(t, w) != "hoshiki.invalid_input" {
				t.Errorf("%s %s = %d %s", session, query, w.Code, w.Body.String())
			}
		}
	}
	// Valid spellings of the same parameters keep working, including empty ones.
	for _, query := range []string{"?status=", "?scope=", "?status=&scope=&kind=&counts=", "?status=active&scope=all&kind=post&counts=1", "?status=scheduled&counts=1"} {
		if w := site.get("owner", "/api/v1/admin/entries"+query); w.Code != http.StatusOK {
			t.Errorf("%s = %d %s", query, w.Code, w.Body.String())
		}
	}
}

// adminListOnlyRepo hides every optional repository capability, the way an
// older external storage module would.
type adminListOnlyRepo struct{ store.Repository }

func TestAdminEntriesScopeNeedsTheAuthorCapability(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)
	site.s.db = adminListOnlyRepo{site.db}
	if list := site.entryList(t, "owner", "?counts=1"); list.Total != 9 || list.Scope != "all" || list.Counts["active"] != 7 {
		t.Fatalf("listing everything needs no author capability: %d, %q, %v", list.Total, list.Scope, list.Counts)
	}
	for _, query := range []string{"?scope=mine", "?scope=mine&counts=1"} {
		w := site.get("owner", "/api/v1/admin/entries"+query)
		if w.Code != http.StatusServiceUnavailable || adminErrorCode(t, w) != "hoshiki.storage_unavailable" {
			t.Errorf("%s = %d %s", query, w.Code, w.Body.String())
		}
	}
}

// adminEntryProbe scripts entry lookups and records how often each ID is read.
type adminEntryProbe struct {
	*store.Store
	errs  map[string]error
	calls map[string]int
}

func (p *adminEntryProbe) Entry(ctx context.Context, id string, public bool) (store.Entry, error) {
	p.calls[id]++
	if err, ok := p.errs[id]; ok {
		return store.Entry{}, err
	}
	return p.Store.Entry(ctx, id, public)
}

type adminCommentList struct {
	Items   []store.Comment              `json:"items"`
	Total   int                          `json:"total"`
	Entries map[string]map[string]string `json:"entries"`
}

func (a *adminSite) commentList(t *testing.T, session, query string) adminCommentList {
	t.Helper()
	list := a.rawCommentList(t, session, query)
	// The map describes this page: every commented entry and nothing else.
	want := map[string]bool{}
	for _, item := range list.Items {
		want[item.EntryID] = true
	}
	if got := slices.Sorted(maps.Keys(list.Entries)); !slices.Equal(got, slices.Sorted(maps.Keys(want))) {
		t.Fatalf("entries %v do not match the comments' entries %v", got, slices.Sorted(maps.Keys(want)))
	}
	return list
}

// rawCommentList decodes the response without requiring every entry to resolve.
func (a *adminSite) rawCommentList(t *testing.T, session, query string) adminCommentList {
	t.Helper()
	w := a.get(session, "/api/v1/admin/comments"+query)
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", session, query, w.Code, w.Body.String())
	}
	var list adminCommentList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Entries == nil {
		t.Fatalf("entries missing from %s", w.Body.String())
	}
	return list
}

func TestAdminCommentsListNamesTheEntriesOfThePage(t *testing.T) {
	site := newAdminSite(t)
	post := site.seed(t, "owner", store.EntryInput{Kind: "post", Slug: "commented-post", Title: "Commented post"}, "published")
	page := site.seed(t, "owner", store.EntryInput{Kind: "page", Slug: "commented-page", Title: "Commented page"}, "published")
	legacy := site.seed(t, "owner", store.EntryInput{Kind: "post", Slug: "imported-post", Title: "Imported post"}, "published")
	trashed := site.seed(t, "owner", store.EntryInput{Kind: "post", Slug: "removed-post", Title: "Removed post"}, "published")
	quiet := site.seed(t, "owner", store.EntryInput{Kind: "post", Slug: "quiet-post", Title: "Quiet post"}, "published")
	if _, err := site.db.DB().Exec("UPDATE entries SET legacy_id=? WHERE id=?", "42", legacy.ID); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		entry  store.Entry
		bodies []string
	}{
		{post, []string{"first on the post", "second on the post"}},
		{page, []string{"on the page"}},
		{legacy, []string{"on the imported post"}},
		{trashed, []string{"before the removal"}},
	} {
		// Insert directly: the public path applies per-member rate limits.
		for index, body := range target.bodies {
			created := time.Now().Add(-time.Duration(index+1) * time.Minute).UTC().Format(time.RFC3339Nano)
			if _, err := site.db.DB().Exec(`INSERT INTO comments(id,entry_id,parent_id,member_id,author_name,body,status,revision,created_at,updated_at,legacy_id) VALUES(?,?,NULL,?,?,?,'published',1,?,?,'')`, store.ID(), target.entry.ID, site.members["reader"], "Reader", body, created, created); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := site.db.SetEntryState(t.Context(), site.members["owner"], trashed.ID, trashed.Revision, "trash", store.ID()); err != nil {
		t.Fatal(err)
	}

	expected := map[string]map[string]string{
		post.ID:    {"title": "Commented post", "url": "/posts/commented-post", "kind": "post"},
		page.ID:    {"title": "Commented page", "url": "/commented-page", "kind": "page"},
		legacy.ID:  {"title": "Imported post", "url": "/archives/42/", "kind": "post"},
		trashed.ID: {"title": "Removed post", "url": "/posts/removed-post", "kind": "post"},
	}
	for _, session := range []string{"moderator", "owner"} {
		list := site.commentList(t, session, "")
		if list.Total != 5 || len(list.Items) != 5 || !maps.EqualFunc(list.Entries, expected, maps.Equal) {
			t.Fatalf("%s: %d comments, entries %v", session, list.Total, list.Entries)
		}
		if _, ok := list.Entries[quiet.ID]; ok {
			t.Fatal("an entry without comments was listed")
		}
	}
	if w := site.get("writer", "/api/v1/admin/comments"); w.Code != http.StatusForbidden {
		t.Fatalf("author reads moderation data: %d", w.Code)
	}

	// Paging and filters narrow the map with the comments.
	list := site.commentList(t, "moderator", "?entry="+post.ID)
	if list.Total != 2 || len(list.Entries) != 1 || list.Entries[post.ID]["title"] != "Commented post" {
		t.Fatalf("entry filter: %d comments, entries %v", list.Total, list.Entries)
	}
	list = site.commentList(t, "moderator", "?limit=1&page=1")
	if len(list.Items) != 1 || len(list.Entries) != 1 {
		t.Fatalf("page of one comment: %d comments, entries %v", len(list.Items), list.Entries)
	}
	list = site.commentList(t, "moderator", "?q=no-comment-says-this")
	if list.Total != 0 || len(list.Items) != 0 || len(list.Entries) != 0 {
		t.Fatalf("empty result: %d comments, entries %v", list.Total, list.Entries)
	}
	if raw := site.get("moderator", "/api/v1/admin/comments?page=99").Body.String(); !strings.Contains(raw, `"entries":{}`) || !strings.Contains(raw, `"items":[]`) {
		t.Fatalf("an empty page must still carry empty collections: %s", raw)
	}

	// Each entry is read once per page however many comments it has; a lookup
	// that finds nothing drops the entry, any other failure fails the request.
	probe := &adminEntryProbe{Store: site.db, errs: map[string]error{page.ID: store.ErrNotFound}, calls: map[string]int{}}
	site.s.db = probe
	list = site.rawCommentList(t, "moderator", "")
	if _, ok := list.Entries[page.ID]; ok || len(list.Entries) != 3 || list.Total != 5 || list.Entries[post.ID]["url"] != "/posts/commented-post" {
		t.Fatalf("a missing entry must be skipped: %v", list.Entries)
	}
	if probe.calls[post.ID] != 1 || probe.calls[page.ID] != 1 || probe.calls[legacy.ID] != 1 || len(probe.calls) != 4 {
		t.Fatalf("entry lookups: %v", probe.calls)
	}
	probe.errs[page.ID] = errors.New("storage unreachable")
	w := site.get("moderator", "/api/v1/admin/comments")
	if w.Code != http.StatusServiceUnavailable || adminErrorCode(t, w) != "hoshiki.storage_unavailable" || strings.Contains(w.Body.String(), "unreachable") {
		t.Fatalf("lookup failure: %d %s", w.Code, w.Body.String())
	}
}

// send makes a JSON request as the member behind a session.
func (a *adminSite) send(t *testing.T, session, method, path string, input any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, a.s.cfg.PublicURL+path, strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", a.s.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", "fixture-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	cookie := session
	if session == "owner" {
		cookie = "synthetic-admin-session"
	}
	r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: cookie})
	w := httptest.NewRecorder()
	a.s.ServeHTTP(w, r)
	return w
}

func TestSavingSomeoneElsesEntryKeepsTheirByline(t *testing.T) {
	site := newAdminSite(t)
	save := func(session, method, path string, in store.EntryInput, revision int64) store.Entry {
		t.Helper()
		w := site.send(t, session, method, path, struct {
			store.EntryInput
			Revision int64 `json:"revision"`
		}{in, revision})
		var entry store.Entry
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &entry) != nil {
			t.Fatalf("%s %s as %s: %d %s", method, path, session, w.Code, w.Body.String())
		}
		return entry
	}
	in := store.EntryInput{Kind: "post", Slug: "bylined", Title: "Bylined", Body: "Draft", Format: "markdown", Visibility: "public", AllowComments: true}
	entry := save("writer", http.MethodPost, "/api/v1/admin/entries", in, 0)
	if entry.AuthorName != "writer" {
		t.Fatalf("new entry byline = %q, want the writer", entry.AuthorName)
	}
	in.Body = "Edited by the editor"
	entry = save("editor", http.MethodPut, "/api/v1/admin/entries/"+entry.ID, in, entry.Revision)
	if entry.AuthorName != "writer" || entry.Body != "Edited by the editor" {
		t.Fatalf("after the editor saved: byline %q, body %q", entry.AuthorName, entry.Body)
	}
	in.Body = "Edited by the owner"
	entry = save("owner", http.MethodPut, "/api/v1/admin/entries/"+entry.ID, in, entry.Revision)
	if entry.AuthorName != "writer" {
		t.Fatalf("after the owner saved: byline %q", entry.AuthorName)
	}
	in.Body = "Edited by the writer"
	entry = save("writer", http.MethodPut, "/api/v1/admin/entries/"+entry.ID, in, entry.Revision)
	if entry.AuthorName != "writer" {
		t.Fatalf("after the writer saved again: byline %q", entry.AuthorName)
	}
}

func TestAdminCommentsListTellsWhichAuthorsAreRestricted(t *testing.T) {
	site := newAdminSite(t)
	post := site.seed(t, "owner", store.EntryInput{Kind: "post", Slug: "restricted-authors", Title: "Restricted authors"}, "published")
	for index, session := range []string{"reader", "reader", "writer"} {
		created := time.Now().Add(-time.Duration(index+1) * time.Minute).UTC().Format(time.RFC3339Nano)
		if _, err := site.db.DB().Exec(`INSERT INTO comments(id,entry_id,parent_id,member_id,author_name,body,status,revision,created_at,updated_at,legacy_id) VALUES(?,?,NULL,?,?,?,'published',1,?,?,'')`, store.ID(), post.ID, site.members[session], session, "comment by "+session, created, created); err != nil {
			t.Fatal(err)
		}
	}
	until := time.Now().Add(24 * time.Hour).UTC()
	if err := site.db.RestrictMember(t.Context(), site.members["owner"], site.members["reader"], "spam", until); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Members map[string]struct {
			Restricted bool       `json:"restricted"`
			Until      *time.Time `json:"until"`
			Reason     string     `json:"reason"`
		} `json:"members"`
	}
	w := site.get("moderator", "/api/v1/admin/comments")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	if len(list.Members) != 2 {
		t.Fatalf("each author once: %v", list.Members)
	}
	reader := list.Members[site.members["reader"]]
	if !reader.Restricted || reader.Reason != "spam" || reader.Until == nil || reader.Until.Sub(until).Abs() > time.Second {
		t.Fatalf("restricted author: %+v", reader)
	}
	writer, ok := list.Members[site.members["writer"]]
	if !ok || writer.Restricted || writer.Until != nil || writer.Reason != "" {
		t.Fatalf("author in good standing: %+v (listed %v)", writer, ok)
	}
}

func TestAdminMemberListMarksTheSiteOwner(t *testing.T) {
	site := newAdminSite(t)
	w := site.get("owner", "/api/v1/admin/members?limit=50")
	var list struct {
		Items []struct {
			Member struct {
				ID string `json:"id"`
			} `json:"member"`
			RoleIDs []string `json:"role_ids"`
			Owner   *bool    `json:"owner"`
		} `json:"items"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("members: %d %s", w.Code, w.Body.String())
	}
	owners := map[string]bool{}
	for _, item := range list.Items {
		if item.Owner != nil {
			if !*item.Owner {
				t.Fatalf("owner:false must be left out: %s", w.Body.String())
			}
			owners[item.Member.ID] = true
		}
	}
	if len(list.Items) < len(site.members) || len(owners) != 1 || !owners[site.members["owner"]] {
		t.Fatalf("only the configured owner is marked: %v of %d members", owners, len(list.Items))
	}
	if strings.Contains(w.Body.String(), adminSiteProvider) {
		t.Fatal("the member list must not expose sign-in issuers")
	}
}
