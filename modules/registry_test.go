package modules_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
)

func registration(id string, dependencies ...string) modules.Registration {
	return modules.Registration{Manifest: modules.Manifest{ID: id, Name: "Module " + id, Version: "1.0", Requires: dependencies, Data: moduledata.Definition{ID: id, Version: 1, Collections: []moduledata.Collection{{Name: "items", Indexes: []string{"name"}}}}}}
}

type registryProvider struct {
	migrated, opened []string
	failed           string
	mutate           bool
}

func (p *registryProvider) MigrateModule(ctx context.Context, d moduledata.Definition, callback func(moduledata.Tx, int) error) error {
	p.migrated = append(p.migrated, d.ID)
	if p.mutate {
		d.Collections[0].Name = "provider-mutated"
		d.Collections[0].Indexes[0] = "provider-mutated"
	}
	if d.ID == p.failed {
		return moduledata.ErrConflict
	}
	return ctx.Err()
}
func (p *registryProvider) OpenModule(ctx context.Context, d moduledata.Definition) (moduledata.Namespace, error) {
	p.opened = append(p.opened, d.ID)
	if p.mutate {
		d.Collections[0].Name = "provider-mutated"
		d.Collections[0].Indexes[0] = "provider-mutated"
	}
	return registryNamespace{}, ctx.Err()
}

type registryNamespace struct{}

func (registryNamespace) Get(context.Context, string, string) (moduledata.Record, error) {
	return moduledata.Record{}, moduledata.ErrNotFound
}
func (registryNamespace) List(context.Context, moduledata.Query) (moduledata.Page, error) {
	return moduledata.Page{Items: []moduledata.Record{}}, nil
}
func (registryNamespace) View(context.Context, func(moduledata.Tx) error) error { return nil }
func (registryNamespace) Update(context.Context, string, string, string, json.RawMessage, func(moduledata.Tx) (json.RawMessage, error)) (json.RawMessage, error) {
	return json.RawMessage(`null`), nil
}

func TestModuleRegistryRejectsBrokenDependencyGraphs(t *testing.T) {
	for _, test := range []struct {
		name          string
		registrations []modules.Registration
		want          error
	}{
		{"duplicate", []modules.Registration{registration("one"), registration("one")}, moduledata.ErrConflict},
		{"missing", []modules.Registration{registration("one", "missing")}, moduledata.ErrNotReady},
		{"cycle", []modules.Registration{registration("one", "two"), registration("two", "one")}, moduledata.ErrInvalid},
		{"self", []modules.Registration{registration("one", "one")}, moduledata.ErrInvalid},
		{"duplicate-dependency", []modules.Registration{registration("one"), registration("two", "one", "one")}, moduledata.ErrInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := modules.New(test.registrations...); !errors.Is(err, test.want) {
				t.Fatal("invalid registry accepted", err)
			}
		})
	}
	for _, bad := range []func(*modules.Manifest){func(m *modules.Manifest) { m.Data.ID = "other" }, func(m *modules.Manifest) { m.Data.Version = 0 }, func(m *modules.Manifest) { m.Name = "" }, func(m *modules.Manifest) { m.Data.Collections[0].Indexes = []string{"same", "same"} }} {
		entry := registration("invalid")
		bad(&entry.Manifest)
		if _, err := modules.New(entry); !errors.Is(err, moduledata.ErrInvalid) {
			t.Fatal("invalid manifest accepted", err)
		}
	}
}

func TestModuleRegistryCopiesDeclarationsAndPreservesDependencyOrder(t *testing.T) {
	first, second := registration("dependency"), registration("consumer", "dependency")
	r, err := modules.New(second, first)
	if err != nil {
		t.Fatal(err)
	}
	first.Manifest.Data.Collections[0].Name = "caller-mutated"
	first.Manifest.Data.Collections[0].Indexes[0] = "caller-mutated"
	second.Manifest.Requires[0] = "missing"
	manifests := r.Manifests()
	if manifests[0].ID != "dependency" || manifests[0].Data.Collections[0].Name != "items" || manifests[1].Requires[0] != "dependency" {
		t.Fatal("input mutation changed registry", manifests)
	}
	manifests[0].Data.Collections[0].Indexes[0] = "output-mutated"
	manifests[1].Requires[0] = "missing"
	provider := &registryProvider{}
	if err := r.Migrate(t.Context(), provider); err != nil {
		t.Fatal(err)
	}
	runtime, err := r.Open(t.Context(), provider)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(provider.migrated, []string{"dependency", "consumer"}) || !reflect.DeepEqual(provider.opened, provider.migrated) {
		t.Fatal("dependency order", provider)
	}
	listed := runtime.Manifests()
	listed[0].Data.Collections[0].Indexes[0] = "runtime-mutated"
	if runtime.Manifests()[0].Data.Collections[0].Indexes[0] != "name" {
		t.Fatal("runtime manifest mutation leaked")
	}
	if _, err := runtime.Data("missing"); !errors.Is(err, moduledata.ErrNotFound) {
		t.Fatal("unregistered module exposed", err)
	}
	provider.failed = "dependency"
	provider.migrated = nil
	if err := r.Migrate(t.Context(), provider); !errors.Is(err, moduledata.ErrConflict) || len(provider.migrated) != 1 {
		t.Fatal("failed dependency did not stop consumers", provider, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	provider.opened = nil
	if _, err := r.Open(ctx, provider); !errors.Is(err, context.Canceled) || len(provider.opened) != 0 {
		t.Fatal("canceled registry accessed provider", provider, err)
	}
}

func TestModuleRegistryProviderCannotMutateOwnedDefinitions(t *testing.T) {
	r, err := modules.New(registration("isolated"))
	if err != nil {
		t.Fatal(err)
	}
	provider := &registryProvider{mutate: true}
	if err := r.Migrate(t.Context(), provider); err != nil {
		t.Fatal(err)
	}
	if got := r.Manifests()[0].Data.Collections[0]; got.Name != "items" || got.Indexes[0] != "name" {
		t.Fatal("provider mutation changed registry during migration", got)
	}
	runtime, err := r.Open(t.Context(), provider)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Manifests()[0].Data.Collections[0]; got.Name != "items" || got.Indexes[0] != "name" {
		t.Fatal("provider mutation changed registry during open", got)
	}
	if runtime.Manifests()[0].Data.Collections[0].Name != "items" {
		t.Fatal("provider mutation changed runtime manifest")
	}
}
