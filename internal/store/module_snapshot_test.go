package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/moduledata"
)

func TestModuleSnapshotPrivateRoundTripAndAtomicConflict(t *testing.T) {
	s := testStore(t)
	definition := moduledata.Definition{ID: "test-module", Version: 2, Collections: []moduledata.Collection{{Name: "notes", Indexes: []string{"owner"}}}}
	if err := s.MigrateModule(t.Context(), definition, nil); err != nil {
		t.Fatal(err)
	}
	ns, err := s.OpenModule(t.Context(), definition)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ns.Update(t.Context(), "owner", "seed", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		for _, id := range []string{"alive", "deleted"} {
			if _, err := tx.Put("notes", moduledata.Record{ID: id, Data: json.RawMessage(`{"secret":"private"}`), Indexes: map[string]string{"owner": "owner"}}, 0); err != nil {
				return nil, err
			}
		}
		if err := tx.Delete("notes", "deleted", 1); err != nil {
			return nil, err
		}
		return json.RawMessage(`null`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	full, err := s.ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Modules) != 1 || len(full.Modules[0].Records) != 2 {
		t.Fatalf("private module projection: %+v", full.Modules)
	}
	public, err := s.ExportSnapshot(t.Context(), true)
	if err != nil || len(public.Modules) != 0 {
		t.Fatalf("module data entered public projection: %v %v", public.Modules, err)
	}
	target := testStore(t)
	if _, err = target.ImportSnapshot(t.Context(), full); err != nil {
		t.Fatal(err)
	}
	got, err := target.ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full.Modules, got.Modules) {
		t.Fatal("module record revision, tombstone or data lost")
	}
	opened, err := target.OpenModule(t.Context(), definition)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = opened.Get(t.Context(), "notes", "deleted"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("deleted record resurrected", err)
	}
	_, err = opened.Update(t.Context(), "owner", "change", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		record, err := tx.Get("notes", "alive")
		if err != nil {
			return nil, err
		}
		record.Data = json.RawMessage(`{"secret":"changed"}`)
		_, err = tx.Put("notes", record, record.Revision)
		return json.RawMessage(`null`), err
	})
	if err != nil {
		t.Fatal(err)
	}
	full.Checksum = "retry-after-local-change"
	if _, err = target.ImportSnapshot(t.Context(), full); !errors.Is(err, ErrConflict) {
		t.Fatal("import overwrote newer module data", err)
	}
	latest, err := opened.Get(t.Context(), "notes", "alive")
	if err != nil || string(latest.Data) != `{"secret":"changed"}` {
		t.Fatal("failed import was not atomic", latest, err)
	}
}

func TestModuleSnapshotRejectsInvalidDataBeforeAnyCommit(t *testing.T) {
	s := testStore(t)
	definition := moduledata.Definition{ID: "invalid-backup", Version: 1, Collections: []moduledata.Collection{{Name: "notes", Indexes: []string{"owner"}}}}
	snapshot := Snapshot{Version: 1, Source: "invalid", Checksum: "invalid", Modules: []moduledata.Snapshot{{Definition: definition, Records: []moduledata.StoredRecord{{Collection: "notes", Record: moduledata.Record{ID: "bad", Data: json.RawMessage(`{}`)}}}}}}
	if _, err := s.ImportSnapshot(t.Context(), snapshot); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.OpenModule(t.Context(), definition); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("failed import left a namespace", err)
	}
}

func TestModuleSnapshotNormalizesEmptyIndexesAndTimeZones(t *testing.T) {
	s := testStore(t)
	at := time.Date(2024, 1, 2, 3, 4, 5, 0, time.FixedZone("JST", 9*60*60))
	backup := Snapshot{Version: 1, Source: "portable-one", Checksum: "one", Modules: []moduledata.Snapshot{{Definition: moduledata.Definition{ID: "plain", Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}, Records: []moduledata.StoredRecord{{Collection: "items", Record: moduledata.Record{ID: "same", Data: json.RawMessage(`{"value":1}`), Revision: 1, CreatedAt: at, UpdatedAt: at}}}}}}
	if _, err := s.ImportSnapshot(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	backup.Source = "portable-two"
	backup.Checksum = "two"
	if _, err := s.ImportSnapshot(t.Context(), backup); err != nil {
		t.Fatal("equivalent restored record conflicts", err)
	}
}
