package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules/friends"
)

func moduleEventNamespace(t *testing.T, s *Store, id string) moduledata.Namespace {
	t.Helper()
	return moduleDataNamespace(t, s, moduleDataDefinition(id))
}

func moduleEventPage(t *testing.T, ns moduledata.Namespace, after int64, limit int) moduledata.EventPage {
	t.Helper()
	reader, ok := ns.(moduledata.EventReader)
	if !ok {
		t.Fatal("SQL namespace does not expose the optional event reader")
	}
	page, err := reader.Events(t.Context(), after, limit)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func moduleEventEmit(tx moduledata.Tx, topic string, data json.RawMessage) error {
	writer, ok := tx.(moduledata.EventWriter)
	if !ok {
		return errors.New("SQL transaction does not expose the optional event writer")
	}
	return writer.Emit(topic, data)
}

func moduleEventUpdate(t *testing.T, ns moduledata.Namespace, key string, callback func(moduledata.Tx) error) {
	t.Helper()
	_, err := ns.Update(t.Context(), "actor", "records.change", key, json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), callback(tx)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestModuleEventOrderingIsolationPagingAndReplay(t *testing.T) {
	s := testStore(t)
	a := moduleEventNamespace(t, s, "events-one")
	b := moduleEventNamespace(t, s, "events-two")
	data := json.RawMessage(`{"text":"private original"}`)
	key := ID()
	moduleEventUpdate(t, a, key, func(tx moduledata.Tx) error {
		if _, err := tx.Put("items", moduleDataRecord("one", "c", "name"), 0); err != nil {
			return err
		}
		if err := moduleEventEmit(tx, "record.created", data); err != nil {
			return err
		}
		data[9] = 'X'
		return moduleEventEmit(tx, "record-index.updated", json.RawMessage(`null`))
	})
	moduleEventUpdate(t, b, key, func(tx moduledata.Tx) error {
		return moduleEventEmit(tx, "record.created", json.RawMessage(`{"private":"other namespace"}`))
	})
	first := moduleEventPage(t, a, 0, 1)
	if len(first.Items) != 1 || first.Next != 1 || first.Items[0].Sequence != 1 || string(first.Items[0].Data) != `{"text":"private original"}` {
		t.Fatalf("copied first event: %+v", first)
	}
	if event := first.Items[0]; event.Actor != "actor" || event.Operation != "records.change" || event.Topic != "record.created" || event.CreatedAt.IsZero() || event.CreatedAt.Location() != time.UTC {
		t.Fatalf("event metadata: %+v", event)
	}
	second := moduleEventPage(t, a, first.Next, 100)
	if len(second.Items) != 1 || second.Items[0].Topic != "record-index.updated" || second.Next != 2 {
		t.Fatalf("second page: %+v", second)
	}
	empty := moduleEventPage(t, a, second.Next, 20)
	if empty.Items == nil || len(empty.Items) != 0 || empty.Next != 2 {
		t.Fatalf("empty page: %+v", empty)
	}
	foreign := moduleEventPage(t, b, 0, 100)
	if len(foreign.Items) != 1 || foreign.Next != 1 || string(foreign.Items[0].Data) != `{"private":"other namespace"}` {
		t.Fatalf("crossed namespace boundary: %+v", foreign)
	}
	called := false
	result, err := a.Update(t.Context(), "actor", "records.change", key, json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		called = true
		return nil, moduleEventEmit(tx, "must.not.emit", json.RawMessage(`{}`))
	})
	if err != nil || called || string(result) != `{"ok":true}` || moduleEventPage(t, a, 0, 100).Next != 2 {
		t.Fatal("replay called the writer or changed the journal", called, string(result), err)
	}
	_, err = a.Update(t.Context(), "actor", "records.change", key, json.RawMessage(`{"different":true}`), func(moduledata.Tx) (json.RawMessage, error) {
		called = true
		return json.RawMessage(`null`), nil
	})
	if !errors.Is(err, moduledata.ErrConflict) || called {
		t.Fatal("different payload replay", err)
	}
	reader := a.(moduledata.EventReader)
	for _, invalid := range []struct {
		after int64
		limit int
	}{{-1, 1}, {0, 0}, {0, 101}} {
		if _, err := reader.Events(t.Context(), invalid.after, invalid.limit); !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("invalid cursor/limit accepted", invalid, err)
		}
	}
	if page := moduleEventPage(t, a, math.MaxInt64, 100); page.Next != math.MaxInt64 || len(page.Items) != 0 {
		t.Fatal("future empty cursor changed", page)
	}
}

func TestModuleEventRollbackCancellationAndConcurrentCAS(t *testing.T) {
	s := testStore(t)
	ns := moduleEventNamespace(t, s, "event-atomic")
	callbackError := errors.New("callback failed")
	for _, mode := range []string{"callback", "result", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err := ns.Update(ctx, "actor", "failed", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
				if _, err := tx.Put("items", moduleDataRecord(mode, "c", "n"), 0); err != nil {
					return nil, err
				}
				if err := moduleEventEmit(tx, "record.created", json.RawMessage(`{}`)); err != nil {
					return nil, err
				}
				switch mode {
				case "callback":
					return nil, callbackError
				case "result":
					return json.RawMessage(`{`), nil
				default:
					cancel()
					return json.RawMessage(`null`), nil
				}
			})
			if err == nil || mode == "callback" && !errors.Is(err, callbackError) || mode == "result" && !errors.Is(err, moduledata.ErrInvalid) || mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("failure not returned", err)
			}
			if _, err := ns.Get(t.Context(), "items", mode); !errors.Is(err, moduledata.ErrNotFound) {
				t.Fatal("failed callback left a record", err)
			}
			if page := moduleEventPage(t, ns, 0, 100); page.Next != 0 || len(page.Items) != 0 {
				t.Fatal("failed callback left an event/cursor", page)
			}
		})
	}
	first := moduleDataPut(t, ns, "items", moduleDataRecord("cas", "c", "original"), 0)
	var group sync.WaitGroup
	results := make(chan error, 6)
	for i := range 6 {
		group.Go(func() {
			_, err := ns.Update(t.Context(), "actor", "cas", fmt.Sprint(i), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
				if err := moduleEventEmit(tx, "record.changed", json.RawMessage(fmt.Sprintf(`{"winner":%d}`, i))); err != nil {
					return nil, err
				}
				record := moduleDataRecord("cas", "c", fmt.Sprint(i))
				_, err := tx.Put("items", record, first.Revision)
				return json.RawMessage(`null`), err
			})
			results <- err
		})
	}
	group.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, moduledata.ErrConflict) {
			t.Fatal(err)
		}
	}
	page := moduleEventPage(t, ns, 0, 100)
	if successes != 1 || len(page.Items) != 1 || page.Next != 1 {
		t.Fatal("CAS losers emitted or rollback consumed sequence", successes, page)
	}
	var value struct {
		Winner int `json:"winner"`
	}
	if err := json.Unmarshal(page.Items[0].Data, &value); err != nil {
		t.Fatal(err)
	}
	record, err := ns.Get(t.Context(), "items", "cas")
	if err != nil || record.Revision != first.Revision+1 || record.Indexes["name"] != fmt.Sprint(value.Winner) {
		t.Fatal("event and CAS winner disagree", record, page, err)
	}
	var receipts int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM module_mutations WHERE namespace_id=? AND operation=?", "event-atomic", "cas").Scan(&receipts); err != nil || receipts != 1 {
		t.Fatal("receipt did not commit atomically", receipts, err)
	}
}

func TestModuleEventValidationReadOnlyAndCallbackLifetime(t *testing.T) {
	s := testStore(t)
	ns := moduleEventNamespace(t, s, "event-validation")
	for _, test := range []struct {
		topic string
		data  json.RawMessage
	}{{"", json.RawMessage(`{}`)}, {"Upper", json.RawMessage(`{}`)}, {"with_underscore", json.RawMessage(`{}`)}, {"a..b", json.RawMessage(`{}`)}, {"a-", json.RawMessage(`{}`)}, {strings.Repeat("a", 97), json.RawMessage(`{}`)}, {"valid", json.RawMessage(`{`)}, {"valid", json.RawMessage{'"', 0xff, '"'}}, {"valid", json.RawMessage(`"` + strings.Repeat("x", moduledata.MaxEventBytes-1) + `"`)}} {
		_, err := ns.Update(t.Context(), "actor", "invalid", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
			return json.RawMessage(`null`), moduleEventEmit(tx, test.topic, test.data)
		})
		if !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("invalid emission accepted", test.topic, len(test.data), err)
		}
	}
	var retained moduledata.EventWriter
	moduleEventUpdate(t, ns, ID(), func(tx moduledata.Tx) error {
		retained = tx.(moduledata.EventWriter)
		return moduleEventEmit(tx, strings.Repeat("a", 96), json.RawMessage(`"`+strings.Repeat("x", moduledata.MaxEventBytes-2)+`"`))
	})
	if err := retained.Emit("expired", json.RawMessage(`{}`)); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("retained writer accepted emission", err)
	}
	if err := ns.View(t.Context(), func(tx moduledata.Tx) error {
		if err := moduleEventEmit(tx, "readonly", json.RawMessage(`{}`)); !errors.Is(err, moduledata.ErrInvalid) {
			return fmt.Errorf("view emitted: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	definition := moduleDataDefinition("event-migration")
	if err := s.MigrateModule(t.Context(), definition, func(tx moduledata.Tx, _ int) error {
		return moduleEventEmit(tx, "migration", json.RawMessage(`{}`))
	}); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatal("migration emitted", err)
	}
	if _, err := s.OpenModule(t.Context(), definition); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("failed migration committed", err)
	}
	_, err := ns.Update(t.Context(), "actor", "too-many", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		for range moduledata.MaxEventsPerUpdate + 1 {
			if err := moduleEventEmit(tx, "many", json.RawMessage(`null`)); err != nil {
				return nil, err
			}
		}
		return json.RawMessage(`null`), nil
	})
	if !errors.Is(err, moduledata.ErrInvalid) || moduleEventPage(t, ns, 0, 100).Next != 1 {
		t.Fatal("overfull transaction committed events", err)
	}
	moduleEventUpdate(t, ns, ID(), func(tx moduledata.Tx) error {
		for range moduledata.MaxEventsPerUpdate {
			if err := moduleEventEmit(tx, "many", json.RawMessage(`null`)); err != nil {
				return err
			}
		}
		return nil
	})
	if page := moduleEventPage(t, ns, 1, 100); len(page.Items) != 64 || page.Next != 65 {
		t.Fatal("event limit boundary", page)
	}
}

func TestModuleEventOldSchemaFailsClosedUntilExplicitInit(t *testing.T) {
	s := testStore(t)
	definition := moduleDataDefinition("event-old")
	ns := moduleDataNamespace(t, s, definition)
	if _, err := s.db.ExecContext(t.Context(), "DROP TABLE module_events"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenModule(t.Context(), definition); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("old schema opened", err)
	}
	if _, err := ns.(moduledata.EventReader).Events(t.Context(), 0, 10); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("old schema events did not fail closed", err)
	}
	called := false
	_, err := ns.Update(t.Context(), "actor", "missing-tables", ID(), json.RawMessage(`{}`), func(tx moduledata.Tx) (json.RawMessage, error) {
		called = true
		return json.RawMessage(`null`), moduleEventEmit(tx, "missing", json.RawMessage(`{}`))
	})
	if !errors.Is(err, moduledata.ErrNotReady) || called {
		t.Fatal("old schema entered write callback", called, err)
	}
	if err := s.EnsureModuleData(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenModule(t.Context(), definition); err != nil {
		t.Fatal("explicit init did not restore readiness", err)
	}
	if _, err := s.db.ExecContext(t.Context(), "ALTER TABLE module_events RENAME COLUMN created_at TO old_created_at"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenModule(t.Context(), definition); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("incomplete event table opened", err)
	}
}

func TestModuleEventBoundTransactionOwnsCommitAndCursor(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprint(commit), func(t *testing.T) {
			s := testStore(t)
			definition := moduleDataDefinition("event-bound")
			ns := moduleDataNamespace(t, s, definition)
			outer, err := s.DB().BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			defer outer.Rollback()
			bound, err := BindSQL(outer, s.Driver()).OpenModule(t.Context(), definition)
			if err != nil {
				t.Fatal(err)
			}
			moduleEventUpdate(t, bound, ID(), func(tx moduledata.Tx) error {
				_, err := tx.Put("items", moduleDataRecord("one", "c", "n"), 0)
				if err != nil {
					return err
				}
				return moduleEventEmit(tx, "record.created", json.RawMessage(`{}`))
			})
			if page := moduleEventPage(t, bound, 0, 10); page.Next != 1 {
				t.Fatal("bound transaction cannot read its journal", page)
			}
			if commit {
				err = outer.Commit()
			} else {
				err = outer.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			want := int64(0)
			if commit {
				want = 1
			}
			if page := moduleEventPage(t, ns, 0, 10); page.Next != want {
				t.Fatal("nested update committed outside caller ownership", page)
			}
			if !commit {
				moduleEventUpdate(t, ns, ID(), func(tx moduledata.Tx) error { return moduleEventEmit(tx, "after.rollback", json.RawMessage(`{}`)) })
				if page := moduleEventPage(t, ns, 0, 10); page.Next != 1 {
					t.Fatal("outer rollback consumed sequence", page)
				}
			}
		})
	}
}

func TestModuleEventSnapshotRoundTripConflictAndAtomicValidation(t *testing.T) {
	s := testStore(t)
	ns := moduleEventNamespace(t, s, "event-snapshot")
	moduleEventUpdate(t, ns, ID(), func(tx moduledata.Tx) error {
		if _, err := tx.Put("items", moduleDataRecord("one", "c", "n"), 0); err != nil {
			return err
		}
		for range 3 {
			if err := moduleEventEmit(tx, "record.created", json.RawMessage(`{"private":"journal"}`)); err != nil {
				return err
			}
		}
		return nil
	})
	full, err := s.ExportSnapshot(t.Context(), false)
	if err != nil || len(full.Modules) != 1 || full.Modules[0].EventSequence != 3 || len(full.Modules[0].Events) != 3 {
		t.Fatal("private snapshot lost journal", full.Modules, err)
	}
	public, err := s.ExportSnapshot(t.Context(), true)
	if err != nil || len(public.Modules) != 0 {
		t.Fatal("private journal entered public snapshot", public.Modules, err)
	}
	target := testStore(t)
	if _, err := target.ImportSnapshot(t.Context(), full); err != nil {
		t.Fatal(err)
	}
	got, err := target.ExportSnapshot(t.Context(), false)
	if err != nil || !reflect.DeepEqual(full.Modules, got.Modules) {
		t.Fatal("portable journal changed", got.Modules, err)
	}
	clone := func() Snapshot {
		var value Snapshot
		raw, err := json.Marshal(full)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		value.Source, value.Checksum = ID(), ID()
		return value
	}
	backup := clone()
	for i := range backup.Modules[0].Events {
		backup.Modules[0].Events[i].CreatedAt = backup.Modules[0].Events[i].CreatedAt.In(time.FixedZone("JST", 9*60*60))
	}
	if _, err := target.ImportSnapshot(t.Context(), backup); err != nil {
		t.Fatal("identical journal replay/time-zone normalization conflicts", err)
	}
	for _, mode := range []string{"duplicate", "reverse", "cursor", "payload", "topic", "gap"} {
		t.Run(mode, func(t *testing.T) {
			broken := clone()
			switch mode {
			case "duplicate":
				broken.Modules[0].Events[1].Sequence = 1
			case "reverse":
				broken.Modules[0].Events[0], broken.Modules[0].Events[1] = broken.Modules[0].Events[1], broken.Modules[0].Events[0]
			case "cursor":
				broken.Modules[0].EventSequence = 2
			case "payload":
				broken.Modules[0].Events[0].Data = json.RawMessage(`{`)
			case "topic":
				broken.Modules[0].Events[0].Topic = "Invalid"
			case "gap":
				broken.Modules[0].Events = broken.Modules[0].Events[1:]
			}
			fresh := testStore(t)
			if _, err := fresh.ImportSnapshot(t.Context(), broken); !errors.Is(err, ErrInvalid) {
				t.Fatal("invalid journal accepted", err)
			}
			if _, err := fresh.OpenModule(t.Context(), broken.Modules[0].Definition); !errors.Is(err, moduledata.ErrNotReady) {
				t.Fatal("invalid journal import committed namespace/records", err)
			}
		})
	}
	broken := clone()
	broken.Modules[0].Events[0].Data = json.RawMessage(`{"changed":true}`)
	if _, err := target.ImportSnapshot(t.Context(), broken); !errors.Is(err, ErrConflict) {
		t.Fatal("journal fact overwritten", err)
	}
	opened, err := target.OpenModule(t.Context(), full.Modules[0].Definition)
	if err != nil {
		t.Fatal(err)
	}
	moduleEventUpdate(t, opened, ID(), func(tx moduledata.Tx) error { return moduleEventEmit(tx, "record.updated", json.RawMessage(`null`)) })
	if page := moduleEventPage(t, opened, 3, 100); len(page.Items) != 1 || page.Next != 4 {
		t.Fatal("restored cursor was reused or restore emitted extra events", page)
	}
	if _, err := target.ImportSnapshot(t.Context(), clone()); !errors.Is(err, ErrConflict) {
		t.Fatal("older snapshot rolled back event cursor", err)
	}
}

func TestModuleEventFriendsPortableJournalUsesOnlyTheFriendProjection(t *testing.T) {
	s := testStore(t)
	removed, err := s.CreateFriend(t.Context(), "owner", FriendInput{Name: "Removed", URL: "https://removed.example/", Visible: true}, ID())
	if err != nil {
		t.Fatal(err)
	}
	removed.Name = "Changed"
	removed, err = s.UpdateFriend(t.Context(), "owner", removed.ID, removed.Revision, removed.FriendInput, ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFriend(t.Context(), "owner", removed.ID, removed.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	survivor, err := s.CreateFriend(t.Context(), "owner", FriendInput{Name: "Survivor", URL: "https://survivor.example/", Visible: false}, ID())
	if err != nil {
		t.Fatal(err)
	}
	backup, err := s.ExportSnapshot(t.Context(), false)
	if err != nil || len(backup.Friends) != 1 || len(backup.Modules) != 1 {
		t.Fatal("friend projection/journal missing", backup.Friends, backup.Modules, err)
	}
	journal := backup.Modules[0]
	if journal.Definition.ID != "friends" || len(journal.Records) != 0 || len(journal.Events) != 4 || journal.EventSequence != 4 {
		t.Fatal("friend records duplicated or journal lost", journal)
	}
	target := testStore(t)
	if _, err := target.ImportSnapshot(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	loaded, err := target.Friend(t.Context(), survivor.ID)
	if err != nil || !reflect.DeepEqual(loaded, survivor) {
		t.Fatal("friend projection changed on restore", loaded, err)
	}
	if _, err := target.Friend(t.Context(), removed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted friend restored through event snapshot", err)
	}
	ns, err := target.OpenModule(t.Context(), friends.Definition())
	if err != nil {
		t.Fatal(err)
	}
	if page := moduleEventPage(t, ns, 0, 100); !reflect.DeepEqual(page.Items, journal.Events) || page.Next != 4 {
		t.Fatal("friend restore emitted or changed facts", page)
	}
	if _, err := target.CreateFriend(t.Context(), "owner", FriendInput{Name: "Next", URL: "https://next.example/", Visible: true}, ID()); err != nil {
		t.Fatal(err)
	}
	if page := moduleEventPage(t, ns, 4, 100); len(page.Items) != 1 || page.Next != 5 {
		t.Fatal("friend cursor went backwards after portable restore", page)
	}
	backup.Source, backup.Checksum = ID(), ID()
	if _, err := target.ImportSnapshot(t.Context(), backup); !errors.Is(err, ErrConflict) {
		t.Fatal("old friend journal overwrote newer cursor", err)
	}
	for _, mode := range []string{"records", "definition", "duplicate", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			var invalid Snapshot
			raw, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &invalid); err != nil {
				t.Fatal(err)
			}
			invalid.Source, invalid.Checksum = ID(), ID()
			want := ErrInvalid
			switch mode {
			case "records":
				invalid.Modules[0].Records = []moduledata.StoredRecord{{Collection: "links", Record: moduledata.Record{ID: "injected", Data: json.RawMessage(`{}`)}}}
			case "definition":
				invalid.Modules[0].Definition.Version++
				want = ErrConflict
			case "duplicate":
				invalid.Modules = append(invalid.Modules, invalid.Modules[0])
			case "conflict":
				invalid.Modules[0].Events[0].Data = json.RawMessage(`{"changed":true}`)
				want = ErrConflict
			}
			fresh := testStore(t)
			if mode == "conflict" {
				if _, err := fresh.ImportSnapshot(t.Context(), backup); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := fresh.ImportSnapshot(t.Context(), invalid); !errors.Is(err, want) {
				t.Fatal("invalid friend journal accepted", mode, err)
			}
			if mode != "conflict" {
				if _, err := fresh.Friend(t.Context(), survivor.ID); !errors.Is(err, ErrNotFound) {
					t.Fatal("failed event-only restore committed friend data", err)
				}
			}
		})
	}
}

func TestModuleEventSnapshotItemBudgetBoundary(t *testing.T) {
	total := maxModuleSnapshotItems - 1
	if err := addModuleSnapshotItems(&total, 1); err != nil || total != maxModuleSnapshotItems {
		t.Fatal("exact portable limit refused", total, err)
	}
	if err := addModuleSnapshotItems(&total, 1); !errors.Is(err, ErrInvalid) || total != maxModuleSnapshotItems {
		t.Fatal("oversized portable data accepted or budget changed", total, err)
	}
	if err := addModuleSnapshotItems(&total, 0); err != nil {
		t.Fatal("empty namespace exceeded exact budget", err)
	}
	total = 0
	if err := addModuleSnapshotItems(&total, maxModuleSnapshotItems+1); !errors.Is(err, ErrInvalid) || total != 0 {
		t.Fatal("single oversized namespace accepted", total, err)
	}
	if err := addModuleSnapshotItems(&total, -1); !errors.Is(err, ErrInvalid) || total != 0 {
		t.Fatal("negative budget addition accepted", total, err)
	}
}
