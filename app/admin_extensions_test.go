package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/identity"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/permissions"
	"github.com/hoshimoe/hoshiki/storage"
)

func TestExternalModuleAdministrationUsesPublicContracts(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := app.Defaults()
	cfg.SearchMode = "server"
	cfg.Admins = []app.Administrator{{Issuer: "https://module.test", Subject: "owner"}}
	contribution := &adminui.Contribution{Templates: `{{define "module.notes.list"}}<h1 id="external-module">{{.DisplayName}} / {{.ModuleID}}</h1>{{end}}`, Assets: []adminui.Asset{{Name: "notes.js", Data: []byte(`/* external module */`)}, {Name: "notes.css", Data: []byte(`#external-module{display:block}`)}}, Sections: []adminui.Section{{ID: "notes", Label: "Notes", Order: 70, Permissions: []string{"settings.manage"}, Scripts: []string{"notes.js"}, Styles: []string{"notes.css"}, Views: []adminui.View{{ID: "list", Label: "Notes list", Template: "module.notes.list"}}}}}
	entry := modules.Registration{Manifest: modules.Manifest{ID: "notes", Name: "Notes", Version: "1", Data: moduledata.Definition{ID: "notes", Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}}, Admin: contribution, Operations: []moduleapi.Operation{{Descriptor: moduleapi.Descriptor{Name: "count", Title: "Count", Kind: moduleapi.Query, Access: moduleapi.Access{Admin: true, Permission: "settings.manage"}}, Handle: func(context.Context, moduleapi.Call) (json.RawMessage, error) { return json.RawMessage(`0`), nil }}}}
	components := app.Components{Store: db, Modules: []modules.Registration{entry}}
	invalid := components
	invalidEntry := entry
	invalidEntry.Operations = append([]moduleapi.Operation(nil), entry.Operations...)
	invalidEntry.Operations[0].Access.Permission = "notes.undeclared"
	invalid.Modules = []modules.Registration{invalidEntry}
	if err := app.Initialize(t.Context(), invalid); err == nil {
		t.Fatal("unregistered permission accepted")
	}
	if err = app.Initialize(t.Context(), components); err != nil {
		t.Fatal(err)
	}
	member, err := db.ResolveMember(t.Context(), "https://module.test", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	components.Identity = moduleIdentity{member: member}
	runtime, err := app.NewContext(t.Context(), cfg, components)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	get := func(path, auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", cfg.PublicURL+path, nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		runtime.ServeHTTP(w, r)
		return w
	}
	w := get("/admin", "test-owner")
	for _, value := range []string{`data-admin-module="notes"`, `data-admin-view="notes/list"`, `Owner / notes`, `/assets/modules/notes/notes.js`, `/assets/modules/notes/notes.css`, `/assets/admin-module-api.js`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), value) {
			t.Fatal(w.Code, "missing", value)
		}
	}
	contribution.Assets[0].Data[0] = 'X'
	w = get("/assets/modules/notes/notes.js", "test-owner")
	if w.Code != 200 || w.Body.String() != `/* external module */` || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	if w = get("/assets/modules/notes/notes.js", ""); w.Code != 401 {
		t.Fatal("anonymous module asset", w.Code)
	}
	for _, path := range []string{"/assets/modules/notes/", "/assets/modules/notes/missing.js", "/assets/modules/no-module/notes.js"} {
		if w = get(path, "test-owner"); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	if w = get("/api/v1/modules/notes", "test-owner"); strings.Contains(w.Body.String(), "Templates") || strings.Contains(w.Body.String(), "external module") {
		t.Fatal("catalog leaked admin sources")
	}
	components.DisabledModules = []string{"notes"}
	disabled, err := app.NewContext(t.Context(), cfg, components)
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.Close()
	r := httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/admin", nil)
	r.Header.Set("Authorization", "test-owner")
	w = httptest.NewRecorder()
	disabled.ServeHTTP(w, r)
	if w.Code != 200 || strings.Contains(w.Body.String(), `data-admin-module="notes"`) {
		t.Fatal("disabled module remains in navigation", w.Code)
	}
	r = httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/assets/modules/notes/notes.js", nil)
	r.Header.Set("Authorization", "test-owner")
	w = httptest.NewRecorder()
	disabled.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal("disabled asset remains available", w.Code)
	}
}

type extensionIdentity struct {
	moduleIdentity
	members map[string]string
}

func TestFailedPermissionValidationDoesNotConfigureStore(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entry := modules.Registration{Manifest: modules.Manifest{ID: "notes", Name: "Notes", Version: "1", Permissions: []permissions.Definition{{ID: "notes.read", Title: "Read"}}, Data: moduledata.Definition{ID: "notes", Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}}, Operations: []moduleapi.Operation{{Descriptor: moduleapi.Descriptor{Name: "list", Title: "List", Kind: moduleapi.Query, Access: moduleapi.Access{Permission: "notes.write"}}, Handle: func(context.Context, moduleapi.Call) (json.RawMessage, error) { return json.RawMessage(`null`), nil }}}}
	if err = app.Initialize(t.Context(), app.Components{Store: db, Modules: []modules.Registration{entry}}); err == nil {
		t.Fatal("missing permission accepted")
	}
	entry.Manifest.Permissions = append(entry.Manifest.Permissions, permissions.Definition{ID: "notes.write", Title: "Write"})
	if err = app.Initialize(t.Context(), app.Components{Store: db, Modules: []modules.Registration{entry}}); err != nil {
		t.Fatal("failed validation locked the store configuration", err)
	}
}

func (i extensionIdentity) Current(r *http.Request, _ bool) (*identity.Identity, error) {
	subject := strings.TrimPrefix(r.Header.Get("Authorization"), "test-")
	member, ok := i.members[subject]
	if !ok {
		return nil, identity.ErrUnauthenticated
	}
	return &identity.Identity{MemberID: member, Issuer: "https://module.test", Subject: subject, DisplayName: subject, CSRFToken: "test-csrf"}, nil
}

func TestModulePermissionReachesRolesViewsAssetsAndOperations(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := app.Defaults()
	cfg.SearchMode = "server"
	cfg.Admins = []app.Administrator{{Issuer: "https://module.test", Subject: "owner"}}
	entry := modules.Registration{Manifest: modules.Manifest{ID: "notes", Name: "Notes", Version: "1", Permissions: []permissions.Definition{{ID: "notes.read", Title: "閱讀筆記"}}, Data: moduledata.Definition{ID: "notes", Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}}, Admin: &adminui.Contribution{Templates: `{{define "module.notes.list"}}<h1>Private notes</h1>{{end}}`, Assets: []adminui.Asset{{Name: "notes.js", Data: []byte("/*private notes UI*/")}}, Sections: []adminui.Section{{ID: "notes", Label: "Notes", Permissions: []string{"notes.read"}, Scripts: []string{"notes.js"}, Views: []adminui.View{{ID: "list", Label: "List", Template: "module.notes.list"}}}}}, Operations: []moduleapi.Operation{{Descriptor: moduleapi.Descriptor{Name: "read", Title: "Read", Kind: moduleapi.Query, Access: moduleapi.Access{Admin: true, Permission: "notes.read"}}, Handle: func(context.Context, moduleapi.Call) (json.RawMessage, error) {
		return json.RawMessage(`"private-note"`), nil
	}}}}
	components := app.Components{Store: db, Modules: []modules.Registration{entry}}
	if err = app.Initialize(t.Context(), components); err != nil {
		t.Fatal(err)
	}
	members := map[string]string{}
	for _, subject := range []string{"owner", "reader", "denied"} {
		id, err := db.ResolveMember(t.Context(), "https://module.test", subject, subject)
		if err != nil {
			t.Fatal(err)
		}
		members[subject] = id
	}
	components.Identity = extensionIdentity{members: members}
	runtime, err := app.NewContext(t.Context(), cfg, components)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	request := func(method, path, actor string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		r := httptest.NewRequest(method, cfg.PublicURL+path, strings.NewReader(string(raw)))
		r.Header.Set("Authorization", "test-"+actor)
		r.Header.Set("X-CSRF-Token", "test-csrf")
		r.Header.Set("Origin", cfg.PublicURL)
		r.Header.Set("Idempotency-Key", method+"-"+actor+"-module-permission")
		w := httptest.NewRecorder()
		runtime.ServeHTTP(w, r)
		return w
	}
	policy, err := db.AccessPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	policy.Roles = append(policy.Roles, storage.AccessRole{ID: "note-reader", Name: "Notes reader", Permissions: []string{"admin.access", "notes.read"}}, storage.AccessRole{ID: "empty-admin", Name: "Empty admin", Permissions: []string{"admin.access"}})
	if w := request("PUT", "/api/v1/admin/roles", "owner", policy); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, grant := range []struct{ actor, role string }{{"reader", "note-reader"}, {"denied", "empty-admin"}} {
		if _, err = db.SetMemberRoles(t.Context(), members["owner"], members[grant.actor], 0, []string{grant.role}, "assign-"+grant.actor, true); err != nil {
			t.Fatal(err)
		}
	}
	if w := request("GET", "/api/v1/admin/roles", "owner", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"閱讀筆記"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, actor := range []string{"reader", "denied"} {
		w := request("GET", "/admin", actor, nil)
		if actor == "reader" && (w.Code != 200 || !strings.Contains(w.Body.String(), `data-admin-module="notes"`)) {
			t.Fatal("granted view missing", w.Code)
		}
		if actor == "denied" && strings.Contains(w.Body.String(), `data-admin-module="notes"`) {
			t.Fatal("denied view leaked")
		}
		want := 200
		if actor == "denied" {
			want = 403
		}
		for _, path := range []string{"/assets/modules/notes/notes.js", "/api/v1/modules/notes/operations/read"} {
			if w = request("GET", path, actor, nil); w.Code != want {
				t.Fatal(actor, path, w.Code, w.Body.String())
			}
		}
	}
}
