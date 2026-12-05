package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/storage"
)

type moduleLifecycleStore struct {
	*storage.SQL
	migrations       int
	moduleMigrations int
	opens            int
}

func (s *moduleLifecycleStore) Migrate() error { s.migrations++; return s.SQL.Migrate() }
func (s *moduleLifecycleStore) MigrateModule(ctx context.Context, d moduledata.Definition, fn func(moduledata.Tx, int) error) error {
	s.moduleMigrations++
	return s.SQL.MigrateModule(ctx, d, fn)
}
func (s *moduleLifecycleStore) OpenModule(ctx context.Context, d moduledata.Definition) (moduledata.Namespace, error) {
	s.opens++
	return s.SQL.OpenModule(ctx, d)
}

func customModule(calls *int) modules.Registration {
	return modules.Registration{Manifest: modules.Manifest{ID: "custom", Name: "Custom", Version: "1.0", Data: moduledata.Definition{ID: "custom", Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}}, Migrate: func(tx moduledata.Tx, old int) error {
		*calls++
		if old != 0 {
			return errors.New("unexpected migration replay")
		}
		_, err := tx.Put("items", moduledata.Record{ID: "retained", Data: json.RawMessage(`{"private":"retained"}`)}, 0)
		return err
	}}
}

func TestApplicationModulesRequireExplicitInitializationAndRetainDisabledData(t *testing.T) {
	cfg := app.Defaults()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "site.db")
	cfg.MediaDir = t.TempDir()
	cfg.SearchMode = "server"
	db, err := storage.OpenSQLite(cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	} // Core and built-in friend schema only.
	store := &moduleLifecycleStore{SQL: db}
	calls := 0
	entry := customModule(&calls)
	components := app.Components{Store: store, Modules: []modules.Registration{entry}}
	if _, err := app.NewContext(t.Context(), cfg, components); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("serving silently initialized a custom module", err)
	}
	if calls != 0 || store.migrations != 0 || store.moduleMigrations != 0 {
		t.Fatal("Open performed a migration", calls, store)
	}
	if err := app.Initialize(t.Context(), components); err != nil {
		t.Fatal(err)
	}
	wantTotal := len(modules.Builtins()) + 1
	if calls != 1 || store.migrations != 1 || store.moduleMigrations != wantTotal {
		t.Fatal("explicit init did not migrate built-in and custom modules", calls, store)
	}
	beforeMigrationCount := store.moduleMigrations
	runtime, err := app.NewContext(t.Context(), cfg, components)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || store.moduleMigrations != beforeMigrationCount {
		t.Fatal("serving reran module migrations")
	}
	namespace, err := runtime.ModuleData("custom")
	if err != nil {
		t.Fatal(err)
	}
	if item, err := namespace.Get(t.Context(), "items", "retained"); err != nil || string(item.Data) != `{"private":"retained"}` {
		t.Fatal("initialized module unavailable", item, err)
	}
	if len(runtime.Modules()) != wantTotal {
		t.Fatal("runtime manifest set", runtime.Modules())
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if err := app.Initialize(t.Context(), components); err != nil || calls != 1 {
		t.Fatal("reinitialization reran same data migration", calls, err)
	}
	disabled, err := app.NewContext(t.Context(), cfg, app.Components{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.Close()
	if _, err := disabled.ModuleData("custom"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("disabled custom module remained exposed", err)
	}
	retained, err := db.OpenModule(t.Context(), entry.Manifest.Data)
	if err != nil {
		t.Fatal("disabling registration deleted namespace", err)
	}
	if item, err := retained.Get(t.Context(), "items", "retained"); err != nil || string(item.Data) != `{"private":"retained"}` {
		t.Fatal("disabled module lost data", item, err)
	}
}

func TestApplicationModuleValidationPrecedesSchemaChanges(t *testing.T) {
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := &moduleLifecycleStore{SQL: db}
	calls := 0
	entry := customModule(&calls)
	duplicate := modules.Builtins()[0]
	if err := app.Initialize(t.Context(), app.Components{Store: store, Modules: []modules.Registration{duplicate}}); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal("duplicate built-in registration accepted", err)
	}
	if store.migrations != 0 {
		t.Fatal("bad registry mutated schema")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := app.Initialize(ctx, app.Components{Store: store, Modules: []modules.Registration{entry}}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled init touched schema", err)
	}
	if store.migrations != 0 {
		t.Fatal("canceled init mutated schema")
	}
}
