package app_test

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/storage"
)

func TestApplicationDisabledBuiltinRetainsDataAndUnmountsRoutes(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.CreateFriend(t.Context(), "owner", storage.FriendInput{Name: "Retained friend", URL: "https://example.invalid", Visible: true}, "create-key"); err != nil {
		t.Fatal(err)
	}
	cfg := app.Defaults()
	cfg.SearchMode = "server"
	disabled, err := app.New(cfg, app.Components{Store: db, DisabledModules: []string{"friends"}})
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.Close()
	if _, err = disabled.ModuleData("friends"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("disabled module namespace exposed", err)
	}
	w := httptest.NewRecorder()
	disabled.ServeHTTP(w, httptest.NewRequest("GET", cfg.PublicURL+"/api/v1/links", nil))
	if w.Code != 404 {
		t.Fatal("disabled module route mounted", w.Code, w.Body.String())
	}
	if _, total, err := db.ListFriends(t.Context(), 1, 20, false); err != nil || total != 1 {
		t.Fatal("disabling removed records", total, err)
	}
	enabled, err := app.New(cfg, app.Components{Store: db})
	if err != nil {
		t.Fatal(err)
	}
	defer enabled.Close()
	w = httptest.NewRecorder()
	enabled.ServeHTTP(w, httptest.NewRequest("GET", cfg.PublicURL+"/api/v1/links", nil))
	if w.Code != 200 {
		t.Fatal("re-enabling did not restore route", w.Code, w.Body.String())
	}
}

func TestApplicationRejectsUnknownDisabledModuleBeforeMigration(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	provider := &moduleLifecycleStore{SQL: db}
	if err = app.Initialize(t.Context(), app.Components{Store: provider, DisabledModules: []string{"typo"}}); err == nil {
		t.Fatal("unknown disabled module accepted")
	}
	if provider.migrations != 0 {
		t.Fatal("invalid registry changed core data")
	}
}

type externalBuiltinOnlyStore struct {
	storage.Repository
	storage.FriendRepository
	storage.NoticeRepository
}

func TestApplicationExternalStoreModulesVisibilityAndDisabledFriends(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	member, err := db.ResolveMember(t.Context(), "https://module.test", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	ext := externalBuiltinOnlyStore{Repository: db, FriendRepository: db, NoticeRepository: db}
	cfg := app.Defaults()
	cfg.SearchMode = "server"
	cfg.Admins = []app.Administrator{{Issuer: "https://module.test", Subject: "owner"}}
	cfg.DisabledModules = []string{"friends"}
	rt, err := app.NewContext(t.Context(), cfg, app.Components{Store: ext, Identity: moduleIdentity{member: member}})
	if err != nil {
		t.Fatalf("app.NewContext with external store and disabled friends failed: %v", err)
	}
	defer rt.Close()

	// Disabled friends module unmounts public /api/v1/links and hides 友人帳 from /settings.
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, httptest.NewRequest("GET", cfg.PublicURL+"/api/v1/links", nil))
	if w.Code != 404 {
		t.Fatalf("GET /api/v1/links with disabled friends got %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	rt.ServeHTTP(w, httptest.NewRequest("GET", cfg.PublicURL+"/settings", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "<legend>友人帳</legend>") {
		t.Fatalf("visitor settings leaked friends fieldset when disabled (status=%d)", w.Code)
	}

	// Admin /api/v1/admin/modules exposes active notices AND disabled friends on external stores.
	req := httptest.NewRequest("GET", cfg.PublicURL+"/api/v1/admin/modules", nil)
	req.Header.Set("Authorization", "test-owner")
	w = httptest.NewRecorder()
	rt.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("GET /api/v1/admin/modules got %d: %s", w.Code, w.Body.String())
	}
	var payload struct {
		Items    []struct{ ID string } `json:"items"`
		Disabled []struct{ ID string } `json:"disabled"`
		Storage  string                `json:"storage"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Storage != "external" || len(payload.Items) != 1 || payload.Items[0].ID != "notices" || len(payload.Disabled) != 1 || payload.Disabled[0].ID != "friends" {
		t.Fatalf("unexpected modules payload: %s", w.Body.String())
	}
}
