package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/identity"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/storage"
)

type moduleIdentity struct{ member string }

func (moduleIdentity) Enabled() bool                                   { return true }
func (moduleIdentity) Login(w http.ResponseWriter, r *http.Request)    { http.NotFound(w, r) }
func (moduleIdentity) Callback(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
func (moduleIdentity) Logout(w http.ResponseWriter, _ *http.Request)   { w.WriteHeader(204) }
func (i moduleIdentity) Current(r *http.Request, _ bool) (*identity.Identity, error) {
	if r.Header.Get("Authorization") != "test-owner" {
		return nil, identity.ErrUnauthenticated
	}
	return &identity.Identity{MemberID: i.member, Issuer: "https://module.test", Subject: "owner", DisplayName: "Owner", CSRFToken: "test-csrf"}, nil
}
func (moduleIdentity) CheckCSRF(r *http.Request, _ *identity.Identity) error {
	if r.Header.Get("X-CSRF-Token") != "test-csrf" {
		return identity.ErrCSRF
	}
	return nil
}

func TestApplicationOwnsModuleOperationsEventsAndLifecycle(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := app.Defaults()
	cfg.SearchMode = "server"
	cfg.Admins = []app.Administrator{{Issuer: "https://module.test", Subject: "owner"}}
	var starts, stops atomic.Int32
	access := moduleapi.Access{Admin: true, Permission: "settings.manage"}
	entry := modules.Registration{Manifest: modules.Manifest{ID: "notes", Name: "Notes", Version: "1", Data: moduledata.Definition{ID: "notes", Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}}, Events: &access,
		Start: func(context.Context, modules.Services) (modules.Stop, error) {
			starts.Add(1)
			return func(context.Context) error { stops.Add(1); return nil }, nil
		},
		Operations: []moduleapi.Operation{{Descriptor: moduleapi.Descriptor{Name: "save", Title: "Save", Kind: moduleapi.Command, Access: access, Emits: []string{"note.saved"}}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
			if _, err := c.Data.Put("items", moduledata.Record{ID: "one", Data: c.Input}, 0); err != nil {
				return nil, err
			}
			if err := c.Emit("note.saved", map[string]string{"id": "one"}); err != nil {
				return nil, err
			}
			return moduleapi.Result(map[string]string{"id": "one"})
		}}}}
	components := app.Components{Store: db, Modules: []modules.Registration{entry}}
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
	if starts.Load() != 1 {
		t.Fatal("module did not start")
	}
	r := httptest.NewRequest("POST", cfg.PublicURL+"/api/v1/modules/notes/operations/save", strings.NewReader(`{"input":{"body":"private note"}}`))
	r.Header.Set("Authorization", "test-owner")
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", "save-note-key")
	w := httptest.NewRecorder()
	runtime.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"one"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	page, err := runtime.ModuleEvents(t.Context(), "notes", moduleapi.Principal{MemberID: member, CanAdmin: true, Permissions: []string{"settings.manage"}}, 0, 20)
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	if err = runtime.Close(); err != nil || stops.Load() != 1 {
		t.Fatal("lifecycle not stopped once", stops.Load(), err)
	}
	if _, err = runtime.CallModule(t.Context(), "notes", "save", moduleapi.Principal{MemberID: member}, nil, "after-close"); !errors.Is(err, moduleapi.ErrClosed) {
		t.Fatal(err)
	}
	if err = db.Ready(t.Context()); err != nil {
		t.Fatal("runtime closed caller-owned provider", err)
	}
}
