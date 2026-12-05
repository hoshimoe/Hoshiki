package modules_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/storage"
)

func operationRuntime(t *testing.T, entries ...modules.Registration) (*modules.Runtime, *storage.SQL) {
	t.Helper()
	db, err := storage.OpenSQLite(filepath.Join(t.TempDir(), "module.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	registry, err := modules.New(entries...)
	if err != nil {
		t.Fatal(err)
	}
	if err = registry.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	r, err := registry.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := r.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return r, db
}

func actionRegistration(id string, ops ...moduleapi.Operation) modules.Registration {
	return modules.Registration{Manifest: modules.Manifest{ID: id, Name: id, Version: "1.0", Data: moduledata.Definition{ID: id, Version: 1, Collections: []moduledata.Collection{{Name: "items"}}}}, Operations: ops, Events: &moduleapi.Access{Permission: "notes.write"}}
}

func TestModuleOperationsAuthorizationTransactionsAndEvents(t *testing.T) {
	var calls atomic.Int32
	count := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "count", Title: "Count", Kind: moduleapi.Query, Access: moduleapi.Access{Public: true}}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
		if c.Principal.MemberID != "" {
			return nil, errors.New("public query received personal identity")
		}
		page, err := c.Data.List(moduledata.Query{Collection: "items", Limit: 1})
		if err != nil {
			return nil, err
		}
		return moduleapi.Result(map[string]int{"total": page.Total})
	}}
	change := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "change", Title: "Change", Kind: moduleapi.Command, Access: moduleapi.Access{Permission: "notes.write"}, Emits: []string{"notes.changed"}}, Prepare: func(raw json.RawMessage) (json.RawMessage, error) {
		var in struct{ Value string }
		if err := moduleapi.Decode(raw, &in); err != nil {
			return nil, err
		}
		in.Value = strings.TrimSpace(in.Value)
		return moduleapi.Result(in)
	}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
		calls.Add(1)
		if _, err := c.Data.Put("items", moduledata.Record{ID: "one", Data: c.Input}, 0); err != nil {
			return nil, err
		}
		if err := c.Emit("notes.changed", map[string]string{"id": "one"}); err != nil {
			return nil, err
		}
		return moduleapi.Result(map[string]string{"id": "one"})
	}}
	badOutput := change
	badOutput.Name = "bad-output"
	badOutput.Prepare = nil
	badOutput.Handle = func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
		_, err := c.Data.Put("items", moduledata.Record{ID: "bad", Data: json.RawMessage(`{}`)}, 0)
		if err != nil {
			return nil, err
		}
		if err = c.Emit("notes.changed", map[string]bool{"bad": true}); err != nil {
			return nil, err
		}
		return json.RawMessage(`invalid`), nil
	}
	badRead := count
	badRead.Name = "write-from-query"
	badRead.Handle = func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
		_, err := c.Data.Put("items", moduledata.Record{ID: "read-write", Data: json.RawMessage(`{}`)}, 0)
		return json.RawMessage(`null`), err
	}
	badTopic := change
	badTopic.Name = "wrong-event"
	badTopic.Handle = func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
		return json.RawMessage(`null`), c.Emit("other.module", map[string]bool{})
	}
	r, _ := operationRuntime(t, actionRegistration("notes", count, change, badOutput, badRead, badTopic))
	principal := moduleapi.Principal{MemberID: "one", Permissions: []string{"notes.write"}}
	if _, err := r.Call(t.Context(), "notes", "count", principal, nil, ""); !errors.Is(err, moduledata.ErrNotReady) {
		t.Fatal("unstarted runtime served operations", err)
	}
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(t.Context(), "notes", "change", moduleapi.Principal{}, json.RawMessage(`{}`), "key-1234"); !errors.Is(err, moduleapi.ErrUnauthenticated) {
		t.Fatal(err)
	}
	if _, err := r.Call(t.Context(), "notes", "change", moduleapi.Principal{MemberID: "two"}, json.RawMessage(`{}`), "key-1234"); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal(err)
	}
	first, err := r.Call(t.Context(), "notes", "change", principal, json.RawMessage(`{"Value":" sample "}`), "key-1234")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Call(t.Context(), "notes", "change", principal, json.RawMessage(` { "Value" : "sample" } `), "key-1234")
	if err != nil || string(first) != string(second) || calls.Load() != 1 {
		t.Fatal("normalized retry replayed mutation", string(first), string(second), calls.Load(), err)
	}
	if _, err = r.Call(t.Context(), "notes", "change", principal, json.RawMessage(`{"Value":"different"}`), "key-1234"); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal(err)
	}
	if _, err = r.Call(t.Context(), "notes", "bad-output", principal, json.RawMessage(`{}`), "bad-output-key"); !errors.Is(err, moduleapi.ErrInvalidResult) {
		t.Fatal(err)
	}
	if _, err = r.Call(t.Context(), "notes", "write-from-query", principal, nil, ""); !errors.Is(err, moduledata.ErrInvalid) {
		t.Fatal("query wrote data", err)
	}
	if _, err = r.Call(t.Context(), "notes", "wrong-event", principal, nil, "wrong-event-key"); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal("undeclared event emitted", err)
	}
	page, err := r.Events(t.Context(), "notes", principal, 0, 100)
	if err != nil || len(page.Items) != 1 || page.Next != 1 {
		t.Fatal("failed/replayed operations appended events", page, err)
	}
	if page.Items[0].Actor != "one" || page.Items[0].Topic != "notes.changed" {
		t.Fatal(page)
	}
	if _, err = r.Events(t.Context(), "notes", moduleapi.Principal{MemberID: "two"}, 0, 100); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal("event stream leaked", err)
	}
	out, err := r.Call(t.Context(), "notes", "count", principal, nil, "")
	if err != nil || string(out) != `{"total":1}` {
		t.Fatal(string(out), err)
	}
	catalog := r.Catalog(moduleapi.Principal{})
	if len(catalog) != 1 || len(catalog[0].Operations) != 2 || catalog[0].Events != nil {
		t.Fatal("catalog did not apply access policy", catalog)
	}
}

func TestModuleLifecycleRollbackLifetimeAndShutdownDrain(t *testing.T) {
	order := []string{}
	failure := errors.New("start refused")
	first := actionRegistration("first")
	first.Start = func(context.Context, modules.Services) (modules.Stop, error) {
		order = append(order, "start-first")
		return func(context.Context) error { order = append(order, "stop-first"); return nil }, nil
	}
	second := actionRegistration("second")
	second.Manifest.Requires = []string{"first"}
	second.Start = func(context.Context, modules.Services) (modules.Stop, error) {
		order = append(order, "start-second")
		return func(context.Context) error { order = append(order, "stop-second"); return nil }, failure
	}
	r, _ := operationRuntime(t, second, first)
	if err := r.Start(t.Context()); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"start-first", "start-second", "stop-second", "stop-first"}) {
		t.Fatal(order)
	}
	if _, err := r.Call(t.Context(), "first", "missing", moduleapi.Principal{}, nil, ""); !errors.Is(err, moduleapi.ErrClosed) {
		t.Fatal("failed startup remained callable", err)
	}
	var lifetime context.Context
	var exited atomic.Bool
	started := make(chan struct{})
	query := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "wait", Title: "Wait", Kind: moduleapi.Query}, Handle: func(ctx context.Context, _ moduleapi.Call) (json.RawMessage, error) {
		close(started)
		<-ctx.Done()
		exited.Store(true)
		return nil, ctx.Err()
	}}
	entry := actionRegistration("active", query)
	entry.Start = func(ctx context.Context, s modules.Services) (modules.Stop, error) {
		lifetime = s.Context
		return func(context.Context) error {
			if !exited.Load() {
				return errors.New("cleanup ran before request drained")
			}
			return nil
		}, nil
	}
	active, _ := operationRuntime(t, entry)
	startup, cancel := context.WithCancel(t.Context())
	if err := active.Start(startup); err != nil {
		t.Fatal(err)
	}
	cancel()
	if lifetime.Err() != nil {
		t.Fatal("startup cancellation killed running module")
	}
	done := make(chan error, 1)
	go func() {
		_, err := active.Call(context.Background(), "active", "wait", moduleapi.Principal{MemberID: "one"}, nil, "")
		done <- err
	}()
	<-started
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := active.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if lifetime.Err() == nil {
		t.Fatal("module lifetime not canceled")
	}
	if _, err := active.Call(t.Context(), "active", "wait", moduleapi.Principal{MemberID: "one"}, nil, ""); !errors.Is(err, moduleapi.ErrClosed) {
		t.Fatal(err)
	}
}

func TestModuleReadOnlyActivationSkipsHooksAndCommands(t *testing.T) {
	called := false
	op := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "write", Title: "Write", Kind: moduleapi.Command}, Handle: func(context.Context, moduleapi.Call) (json.RawMessage, error) {
		called = true
		return json.RawMessage(`null`), nil
	}}
	entry := actionRegistration("readonly", op)
	entry.Start = func(context.Context, modules.Services) (modules.Stop, error) { called = true; return nil, nil }
	r, _ := operationRuntime(t, entry)
	if err := r.StartReadOnly(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(t.Context(), "readonly", "write", moduleapi.Principal{MemberID: "owner"}, nil, "readonly-key"); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal(err)
	}
	if called {
		t.Fatal("readonly runtime ran hook or mutation")
	}
	if err := r.Start(t.Context()); !errors.Is(err, moduledata.ErrConflict) {
		t.Fatal("readonly runtime changed mode", err)
	}
}

func TestModuleOperationRegistrationRejectsUnsafeContracts(t *testing.T) {
	valid := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "one", Title: "One", Kind: moduleapi.Query}, Handle: func(context.Context, moduleapi.Call) (json.RawMessage, error) { return json.RawMessage(`null`), nil }}
	for _, mutate := range []func(*moduleapi.Operation){func(op *moduleapi.Operation) { op.Handle = nil }, func(op *moduleapi.Operation) { op.Kind = "unknown" }, func(op *moduleapi.Operation) { op.Kind = moduleapi.Command; op.Access.Public = true }, func(op *moduleapi.Operation) { op.Emits = []string{"topic"} }, func(op *moduleapi.Operation) { op.Access.Public = true; op.Access.Admin = true }} {
		op := valid
		mutate(&op)
		if _, err := modules.New(actionRegistration("invalid", op)); !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("unsafe operation contract registered", op, err)
		}
	}
}

func TestModuleDependenciesExposeOnlyDeclaredOperationsAndReadOnlyEvents(t *testing.T) {
	op := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "create", Title: "Create", Kind: moduleapi.Command, Emits: []string{"item.created"}}, Handle: func(_ context.Context, c moduleapi.Call) (json.RawMessage, error) {
		if _, err := c.Data.Put("items", moduledata.Record{ID: "created", Data: json.RawMessage(`{}`)}, 0); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), c.Emit("item.created", map[string]string{"id": "created"})
	}}
	source := actionRegistration("source", op)
	consumer := actionRegistration("consumer")
	consumer.Manifest.Requires = []string{"source"}
	var services modules.Services
	consumer.Start = func(_ context.Context, s modules.Services) (modules.Stop, error) { services = s; return nil, nil }
	r, _ := operationRuntime(t, consumer, source, actionRegistration("other"))
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := services.Actions.Call(t.Context(), "other", "missing", moduleapi.Principal{MemberID: "member"}, nil, "anything"); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal("undeclared module invoked", err)
	}
	if _, err := services.EventSource("other"); !errors.Is(err, moduleapi.ErrForbidden) {
		t.Fatal("undeclared event source opened", err)
	}
	reader, err := services.EventSource("source")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reader.(moduledata.Namespace); ok {
		t.Fatal("event source also exposes writable namespace")
	}
	if _, err = services.Actions.Call(t.Context(), "source", "create", moduleapi.Principal{MemberID: "member"}, nil, "create-one"); err != nil {
		t.Fatal(err)
	}
	page, err := reader.Events(t.Context(), 0, 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
}

func TestModuleOperationPanicAndReentryRollback(t *testing.T) {
	var runtime *modules.Runtime
	var events moduledata.EventReader
	principal := moduleapi.Principal{MemberID: "member", Permissions: []string{"notes.write"}}
	op := moduleapi.Operation{Descriptor: moduleapi.Descriptor{Name: "change", Title: "Change", Kind: moduleapi.Command, Emits: []string{"item.changed"}}, Handle: func(ctx context.Context, call moduleapi.Call) (json.RawMessage, error) {
		if _, err := call.Data.Put("items", moduledata.Record{ID: "pending", Data: json.RawMessage(`{}`)}, 0); err != nil {
			return nil, err
		}
		if err := call.Emit("item.changed", true); err != nil {
			return nil, err
		}
		if string(call.Input) == `"panic"` {
			panic("private handler details")
		}
		if _, err := runtime.Call(ctx, "nested", "change", principal, nil, "nested-call"); !errors.Is(err, moduleapi.ErrReentrant) {
			return nil, errors.New("nested operation was not rejected")
		}
		if _, err := runtime.Events(ctx, "nested", principal, 0, 10); !errors.Is(err, moduleapi.ErrReentrant) {
			return nil, errors.New("nested event read was not rejected")
		}
		_, err := events.Events(ctx, 0, 10)
		return nil, err
	}}
	entry := actionRegistration("nested", op)
	entry.Start = func(_ context.Context, services modules.Services) (modules.Stop, error) {
		var err error
		events, err = services.EventSource("nested")
		return nil, err
	}
	runtime, _ = operationRuntime(t, entry)
	if err := runtime.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		input string
		want  error
	}{{`"panic"`, moduleapi.ErrHandler}, {`"nested"`, moduleapi.ErrReentrant}} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := runtime.Call(ctx, "nested", "change", principal, json.RawMessage(test.input), "rollback-key")
		cancel()
		if !errors.Is(err, test.want) {
			t.Fatal(test.input, err)
		}
	}
	namespace, err := runtime.Data("nested")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = namespace.Get(t.Context(), "items", "pending"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("failed handler committed data", err)
	}
	page, err := runtime.Events(t.Context(), "nested", principal, 0, 10)
	if err != nil || len(page.Items) != 0 || page.Next != 0 {
		t.Fatal("failed handler committed events", page, err)
	}
}
