package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/moduledata"
)

func moduleDataDefinition(id string) moduledata.Definition {
	return moduledata.Definition{ID: id, Version: 1, Collections: []moduledata.Collection{{Name: "items", Indexes: []string{"category", "name"}}, {Name: "other"}}}
}

func moduleDataNamespace(t *testing.T, s *Store, definition moduledata.Definition) moduledata.Namespace {
	t.Helper()
	if err := s.EnsureModuleData(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateModule(t.Context(), definition, nil); err != nil {
		t.Fatal(err)
	}
	namespace, err := s.OpenModule(t.Context(), definition)
	if err != nil {
		t.Fatal(err)
	}
	return namespace
}

func moduleDataRecord(id, category, name string) moduledata.Record {
	return moduledata.Record{ID: id, Data: json.RawMessage(`{"body":"private module value"}`), Indexes: map[string]string{"category": category, "name": name}}
}

func moduleDataPut(t *testing.T, namespace moduledata.Namespace, collection string, record moduledata.Record, expected int64) moduledata.Record {
	t.Helper()
	var saved moduledata.Record
	_, err := namespace.Update(t.Context(), "actor", "record.put", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		var err error
		saved, err = tx.Put(collection, record, expected)
		return json.RawMessage(`{"saved":true}`), err
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestModuleDataNamespaceIsolationQueriesAndValidation(t *testing.T) {
	s := testStore(t)
	a := moduleDataNamespace(t, s, moduleDataDefinition("one"))
	b := moduleDataNamespace(t, s, moduleDataDefinition("two"))
	for _, item := range []struct{ id, category, name string }{{"b", "selected", "same"}, {"a", "selected", "same"}, {"c", "other", "a"}, {"d", "selected", "Z"}, {"e", "selected", "é"}, {"f", "selected", ""}} {
		moduleDataPut(t, a, "items", moduleDataRecord(item.id, item.category, item.name), 0)
	}
	moduleDataPut(t, b, "items", moduleDataRecord("a", "foreign", "foreign"), 0)
	moduleDataPut(t, a, "other", moduledata.Record{ID: "a", Data: json.RawMessage(`false`)}, 0)
	query := moduledata.Query{Collection: "items", Filters: map[string]string{"category": "selected"}, OrderBy: "name", Offset: 1, Limit: 2}
	page, err := a.List(t.Context(), query)
	if err != nil || page.Total != 5 || len(page.Items) != 2 || page.Items[0].ID != "d" || page.Items[1].ID != "a" {
		t.Fatalf("filtered stable page: %#v %v", page, err)
	}
	query.Offset = 0
	query.Limit = 100
	query.Descending = true
	page, err = a.List(t.Context(), query)
	if err != nil || len(page.Items) != 5 || page.Items[0].ID != "e" || page.Items[1].ID != "a" || page.Items[2].ID != "b" {
		t.Fatalf("binary descending/tie order: %#v %v", page, err)
	}
	query.Offset = 1000000
	page, err = a.List(t.Context(), query)
	if err != nil || page.Total != 5 || page.Items == nil || len(page.Items) != 0 {
		t.Fatal("empty page", page, err)
	}
	other, err := b.Get(t.Context(), "items", "a")
	if err != nil || other.Indexes["category"] != "foreign" {
		t.Fatal("namespace crossed", other, err)
	}
	for _, q := range []moduledata.Query{{Collection: "unknown", Limit: 20}, {Collection: "items", Limit: 0}, {Collection: "items", Limit: 101}, {Collection: "items", Limit: 20, Offset: -1}, {Collection: "items", Limit: 20, Offset: 1000001}, {Collection: "items", Limit: 20, OrderBy: "data"}, {Collection: "items", Limit: 20, Filters: map[string]string{"data": "value"}}} {
		if _, err := a.List(t.Context(), q); !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatalf("invalid query accepted: %#v %v", q, err)
		}
	}
	for _, record := range []moduledata.Record{
		moduleDataRecord("", "c", "n"),
		{ID: "missing-index", Data: json.RawMessage(`{}`), Indexes: map[string]string{"name": "n"}},
		{ID: "extra-index", Data: json.RawMessage(`{}`), Indexes: map[string]string{"name": "n", "category": "c", "extra": "x"}},
		{ID: "invalid-json", Data: json.RawMessage(`{`), Indexes: map[string]string{"name": "n", "category": "c"}},
		{ID: "huge-data", Data: json.RawMessage(`"` + strings.Repeat("x", moduledata.MaxDataBytes) + `"`), Indexes: map[string]string{"name": "n", "category": "c"}},
		moduleDataRecord("oversize-index", "c", strings.Repeat("x", moduledata.MaxIndexBytes+1)),
	} {
		_, err := a.Update(t.Context(), "actor", "invalid", ID(), json.RawMessage(`null`), func(tx moduledata.Tx) (json.RawMessage, error) {
			_, err := tx.Put("items", record, 0)
			return json.RawMessage(`null`), err
		})
		if !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatalf("invalid record accepted: id=%q err=%v", record.ID, err)
		}
	}
	longValue := strings.Repeat("界", 170) // 510 UTF-8 bytes, preserving full domain values.
	moduleDataPut(t, a, "items", moduleDataRecord("long-index", "long", longValue), 0)
	page, err = a.List(t.Context(), moduledata.Query{Collection: "items", Filters: map[string]string{"name": longValue}, Limit: 1})
	if err != nil || page.Total != 1 || page.Items[0].ID != "long-index" {
		t.Fatal("bounded Unicode exact index", page, err)
	}
}

func TestModuleDataCASConcurrentABAAndView(t *testing.T) {
	s := testStore(t)
	n := moduleDataNamespace(t, s, moduleDataDefinition("cas"))
	first := moduleDataPut(t, n, "items", moduleDataRecord("id", "c", "n"), 0)
	var group sync.WaitGroup
	results := make(chan error, 6)
	for range 6 {
		group.Go(func() {
			_, err := n.Update(t.Context(), "actor", "race", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
				_, err := tx.Put("items", moduleDataRecord("id", "c", "changed"), first.Revision)
				return json.RawMessage(`null`), err
			})
			results <- err
		})
	}
	group.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, moduledata.ErrConflict) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatal("CAS accepted multiple writes", success)
	}
	current, err := n.Get(t.Context(), "items", "id")
	if err != nil {
		t.Fatal(err)
	}
	_, err = n.Update(t.Context(), "actor", "delete", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		return json.RawMessage(`null`), tx.Delete("items", "id", current.Revision)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Get(t.Context(), "items", "id"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("deleted record returned", err)
	}
	recreated := moduleDataPut(t, n, "items", moduleDataRecord("id", "c", "again"), 0)
	if recreated.Revision <= current.Revision+1 {
		t.Fatal("revision counter reset", current.Revision, recreated.Revision)
	}
	_, err = n.Update(t.Context(), "actor", "stale", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		_, err := tx.Put("items", moduleDataRecord("id", "c", "stale"), current.Revision)
		return json.RawMessage(`null`), err
	})
	if !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal("ABA stale write accepted", err)
	}
	var escaped moduledata.Tx
	err = n.View(t.Context(), func(tx moduledata.Tx) error {
		escaped = tx
		if _, err := tx.Get("items", "id"); err != nil {
			return err
		}
		if _, err := tx.List(moduledata.Query{Collection: "items", Limit: 20}); err != nil {
			return err
		}
		if _, err := tx.Put("items", moduleDataRecord("new", "c", "n"), 0); !errors.Is(err, moduledata.ErrInvalid) {
			return fmt.Errorf("View accepted write: %v", err)
		}
		if err := tx.Delete("items", "id", recreated.Revision); !errors.Is(err, moduledata.ErrInvalid) {
			return fmt.Errorf("View accepted delete: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := escaped.Get("items", "id"); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("escaped Tx remained usable", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := n.View(ctx, func(moduledata.Tx) error { t.Fatal("canceled view called callback"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation lost", err)
	}
}

func TestModuleDataRollbackIdempotencyAndInputBounds(t *testing.T) {
	s := testStore(t)
	n := moduleDataNamespace(t, s, moduleDataDefinition("mutations"))
	key := ID()
	calls := 0
	payload := json.RawMessage(`{"request":1}`)
	apply := func(tx moduledata.Tx) (json.RawMessage, error) {
		calls++
		_, err := tx.Put("items", moduleDataRecord("id", "c", "n"), 0)
		return json.RawMessage(`{"revision":1}`), err
	}
	for range 2 {
		out, err := n.Update(t.Context(), "actor", "create", key, payload, apply)
		if err != nil || string(out) != `{"revision":1}` {
			t.Fatal("idempotency", string(out), err)
		}
	}
	if calls != 1 {
		t.Fatal("replay called callback", calls)
	}
	// Idempotency belongs to the complete namespace/actor/operation/key tuple.
	for _, identity := range []struct{ actor, operation string }{{"other-actor", "create"}, {"actor", "other-operation"}} {
		called := false
		if _, err := n.Update(t.Context(), identity.actor, identity.operation, key, payload, func(moduledata.Tx) (json.RawMessage, error) {
			called = true
			return json.RawMessage(`null`), nil
		}); err != nil || !called {
			t.Fatal("mutation identity crossed actor/operation boundary", called, err)
		}
	}
	if _, err := n.Update(t.Context(), "actor", "create", key, json.RawMessage(`{"request":2}`), apply); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal("different payload replay accepted", err)
	}
	failure := errors.New("callback failed")
	retryKey := ID()
	if _, err := n.Update(t.Context(), "actor", "retry-failure", retryKey, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		if _, err := tx.Put("items", moduleDataRecord("failed-then-retry", "c", "n"), 0); err != nil {
			return nil, err
		}
		return nil, failure
	}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := n.Update(t.Context(), "actor", "retry-failure", retryKey, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		_, err := tx.Put("items", moduleDataRecord("failed-then-retry", "c", "n"), 0)
		return json.RawMessage(`{"retried":true}`), err
	}); err != nil {
		t.Fatal("failed mutation retained its idempotency reservation", err)
	}
	for _, invalidResult := range []bool{false, true} {
		_, err := n.Update(t.Context(), "actor", "rollback", ID(), payload, func(tx moduledata.Tx) (json.RawMessage, error) {
			current, err := tx.Get("items", "id")
			if err != nil {
				return nil, err
			}
			if _, err := tx.Put("items", moduleDataRecord("id", "new-category", "new-name"), current.Revision); err != nil {
				return nil, err
			}
			if invalidResult {
				return json.RawMessage(`{`), nil
			}
			return nil, failure
		})
		want := failure
		if invalidResult {
			want = moduledata.ErrInvalid
		}
		if !errors.Is(err, want) {
			t.Fatal("callback/result failure lost", err)
		}
	}
	current, err := n.Get(t.Context(), "items", "id")
	if err != nil || current.Revision != 1 || current.Indexes["name"] != "n" {
		t.Fatal("failed operation leaked record", current, err)
	}
	page, err := n.List(t.Context(), moduledata.Query{Collection: "items", Filters: map[string]string{"category": "new-category"}, Limit: 20})
	if err != nil || page.Total != 0 {
		t.Fatal("failed operation leaked index", page, err)
	}
	for _, test := range []struct {
		actor, operation, key string
		payload               json.RawMessage
	}{{"", "op", "key", payload}, {"actor", "", "key", payload}, {"actor", "op", "", payload}, {strings.Repeat("a", 161), "op", "key", payload}, {"actor", "op", "key", json.RawMessage(`{`)}, {"actor", "op", "key", json.RawMessage(`"` + strings.Repeat("x", moduledata.MaxMutationBytes) + `"`)}} {
		_, err := n.Update(t.Context(), test.actor, test.operation, test.key, test.payload, func(moduledata.Tx) (json.RawMessage, error) {
			t.Fatal("invalid Update called callback")
			return nil, nil
		})
		if !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("invalid mutation accepted", err)
		}
	}
	if _, err := n.Update(t.Context(), "actor", "nil", "key", payload, nil); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatal("nil callback accepted", err)
	}
	if _, err := n.Update(t.Context(), "actor", "max-cas", ID(), payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		_, err := tx.Put("items", moduleDataRecord("new", "c", "n"), math.MaxInt64)
		return json.RawMessage(`null`), err
	}); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatal("overflow revision accepted", err)
	}
}

func TestModuleDataMigrationsAtomicVersionedAndStaleHandles(t *testing.T) {
	s := testStore(t)
	definition := moduleDataDefinition("migrations")
	if _, err := s.OpenModule(t.Context(), definition); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("uninitialized module opened", err)
	}
	if err := s.EnsureModuleData(t.Context()); err != nil {
		t.Fatal(err)
	}
	firstFailure := moduleDataDefinition("failed-first-migration")
	if err := s.MigrateModule(t.Context(), firstFailure, func(tx moduledata.Tx, old int) error {
		if _, err := tx.Put("items", moduleDataRecord("should-rollback", "c", "n"), 0); err != nil {
			return err
		}
		return errors.New("fail first migration")
	}); err == nil {
		t.Fatal("first migration failure was discarded")
	}
	if _, err := s.OpenModule(t.Context(), firstFailure); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("failed first migration retained metadata", err)
	}
	if err := s.MigrateModule(t.Context(), firstFailure, func(tx moduledata.Tx, old int) error {
		if old != 0 {
			t.Fatal("failed creation advanced version", old)
		}
		if _, err := tx.Get("items", "should-rollback"); !errors.Is(err, moduledata.ErrNotFound) {
			t.Fatal("failed migration retained records", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	migrate := func(tx moduledata.Tx, old int) error {
		calls++
		if old != 0 {
			t.Fatalf("first old version %d", old)
		}
		_, err := tx.Put("items", moduleDataRecord("first", "c", "n"), 0)
		return err
	}
	if err := s.MigrateModule(t.Context(), definition, migrate); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateModule(t.Context(), definition, migrate); err != nil || calls != 1 {
		t.Fatal("same migration replayed", calls, err)
	}
	n, err := s.OpenModule(t.Context(), definition)
	if err != nil {
		t.Fatal(err)
	}
	definition.Collections[0].Indexes = []string{"name", "category"}
	if err := s.MigrateModule(t.Context(), definition, migrate); err != nil || calls != 1 {
		t.Fatal("canonical ordering changed definition", err)
	}
	next := moduleDataDefinition("migrations")
	next.Version = 2
	next.Collections[0].Indexes = append(next.Collections[0].Indexes, "extra")
	failure := errors.New("migration failed")
	if err := s.MigrateModule(t.Context(), next, func(tx moduledata.Tx, old int) error {
		if old != 1 {
			t.Fatal(old)
		}
		record, err := tx.Get("items", "first")
		if err != nil {
			return err
		}
		record.Indexes["extra"] = "added"
		if _, err := tx.Put("items", record, record.Revision); err != nil {
			return err
		}
		return failure
	}); !errors.Is(err, failure) {
		t.Fatal("migration failure lost", err)
	}
	if _, err := s.OpenModule(t.Context(), next); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("failed migration changed metadata", err)
	}
	record, err := n.Get(t.Context(), "items", "first")
	if err != nil || record.Revision != 1 {
		t.Fatal("failed migration changed records", record, err)
	}
	if err := s.MigrateModule(t.Context(), next, nil); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatal("new index omitted backfill accepted", err)
	}
	if err := s.MigrateModule(t.Context(), next, func(tx moduledata.Tx, old int) error {
		page, err := tx.List(moduledata.Query{Collection: "items", Limit: 100})
		if err != nil {
			return err
		}
		for _, record := range page.Items {
			record.Indexes["extra"] = "added"
			if _, err := tx.Put("items", record, record.Revision); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Get(t.Context(), "items", "first"); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("old namespace handle remained writable/readable", err)
	}
	if err := s.MigrateModule(t.Context(), definition, nil); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal("downgrade accepted", err)
	}
	changed := next
	changed.Collections = []moduledata.Collection{{Name: "items"}}
	if err := s.MigrateModule(t.Context(), changed, nil); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal("same version schema rewrite accepted", err)
	}
	for _, bad := range []moduledata.Definition{{ID: "UPPER", Version: 1, Collections: definition.Collections}, {ID: "invalid", Version: 0, Collections: definition.Collections}, {ID: "empty", Version: 1}, {ID: "duplicate", Version: 1, Collections: []moduledata.Collection{{Name: "same"}, {Name: "same"}}}, {ID: "duplicate-index", Version: 1, Collections: []moduledata.Collection{{Name: "same", Indexes: []string{"a", "a"}}}}} {
		if err := s.MigrateModule(t.Context(), bad, nil); !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("invalid definition accepted", bad, err)
		}
	}
}

func TestModuleDataBoundTransactionsKeepCallerOwnership(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprint(commit), func(t *testing.T) {
			s := testStore(t)
			definition := moduleDataDefinition("bound")
			moduleDataNamespace(t, s, definition)
			outer, err := s.DB().BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			defer outer.Rollback()
			bound := BindSQL(outer, s.Driver())
			n, err := bound.OpenModule(t.Context(), definition)
			if err != nil {
				t.Fatal(err)
			}
			moduleDataPut(t, n, "items", moduleDataRecord("one", "c", "n"), 0)
			failure := errors.New("rollback nested operation")
			if _, err := n.Update(t.Context(), "actor", "failed", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
				_, err := tx.Put("items", moduleDataRecord("failed", "c", "n"), 0)
				if err != nil {
					return nil, err
				}
				return nil, failure
			}); !errors.Is(err, failure) {
				t.Fatal(err)
			}
			moduleDataPut(t, n, "items", moduleDataRecord("two", "c", "n"), 0)
			if err := n.View(t.Context(), func(tx moduledata.Tx) error {
				page, err := tx.List(moduledata.Query{Collection: "items", Limit: 20})
				if err == nil && page.Total != 2 {
					return errors.New("savepoint rollback leaked record")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if commit {
				err = outer.Commit()
			} else {
				err = outer.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			outside, err := s.OpenModule(t.Context(), definition)
			if err != nil {
				t.Fatal(err)
			}
			page, err := outside.List(t.Context(), moduledata.Query{Collection: "items", Limit: 20})
			want := 0
			if commit {
				want = 2
			}
			if err != nil || page.Total != want {
				t.Fatal("outer ownership lost", page, err)
			}
		})
	}
}

func TestModuleDataContextAndDefinitionCopies(t *testing.T) {
	s := testStore(t)
	definition := moduleDataDefinition("copies")
	n := moduleDataNamespace(t, s, definition)
	definition.Collections[0].Indexes[0] = "changed-by-caller"
	moduleDataPut(t, n, "items", moduleDataRecord("id", "c", "n"), 0)
	ctx, cancel := context.WithCancel(t.Context())
	_, err := n.Update(ctx, "actor", "cancel", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		if _, err := tx.Put("items", moduleDataRecord("canceled", "c", "n"), 0); err != nil {
			return nil, err
		}
		cancel()
		return json.RawMessage(`null`), nil
	})
	if !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
		t.Fatal("canceled callback committed", err)
	}
	if _, err := n.Get(t.Context(), "items", "canceled"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("canceled mutation persisted", err)
	}
	deadline, cancelDeadline := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancelDeadline()
	<-deadline.Done()
	if _, err := s.OpenModule(deadline, moduleDataDefinition("copies")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("Open lost context", err)
	}
}
