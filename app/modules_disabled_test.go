package app_test

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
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
