// Package modules assembles trusted application modules and their private data.
// Registration is a deployment decision, not permission for uploaded code to run.
package modules

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/adminui"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/permissions"
)

type Manifest struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Version     string                   `json:"version"`
	Requires    []string                 `json:"requires,omitempty"`
	Data        moduledata.Definition    `json:"data"`
	Operations  []moduleapi.Descriptor   `json:"operations,omitempty"`
	Events      *moduleapi.Access        `json:"events,omitempty"`
	Permissions []permissions.Definition `json:"permissions,omitempty"`
}

type Registration struct {
	Manifest   Manifest
	Migrate    func(moduledata.Tx, int) error
	Operations []moduleapi.Operation
	Events     *moduleapi.Access
	Start      Starter
	Admin      *adminui.Contribution
}

// Registry owns copied declarations in dependency order. It does not own the
// provider or delete stored data when a registration is removed.
type Registry struct{ entries []Registration }
type Runtime struct {
	runtimeState
	manifests   []Manifest
	data        map[string]moduledata.Namespace
	entries     []Registration
	operations  map[string]map[string]moduleapi.Operation
	eventAccess map[string]moduleapi.Access
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)

func copyManifest(m Manifest) Manifest {
	m.Operations = slices.Clone(m.Operations)
	for i := range m.Operations {
		m.Operations[i] = copyDescriptor(m.Operations[i])
	}
	if m.Events != nil {
		a := *m.Events
		m.Events = &a
	}
	m.Requires = slices.Clone(m.Requires)
	m.Permissions = slices.Clone(m.Permissions)
	m.Data.Collections = slices.Clone(m.Data.Collections)
	for i := range m.Data.Collections {
		m.Data.Collections[i].Indexes = slices.Clone(m.Data.Collections[i].Indexes)
	}
	return m
}

func validate(m Manifest) error {
	if len(m.ID) > 64 || !identifier.MatchString(m.ID) || m.Data.ID != m.ID || strings.TrimSpace(m.Name) == "" || len(m.Name) > 200 || strings.TrimSpace(m.Version) == "" || len(m.Version) > 64 || !utf8.ValidString(m.Name+m.Version) || strings.ContainsAny(m.Name+m.Version, "\r\n\x00") || m.Data.Version < 1 || m.Data.Version > math.MaxInt32 || len(m.Data.Collections) < 1 || len(m.Data.Collections) > moduledata.MaxCollections {
		return moduledata.ErrInvalid
	}
	seen := map[string]bool{}
	for _, collection := range m.Data.Collections {
		if !identifier.MatchString(collection.Name) || len(collection.Name) > 48 || seen[collection.Name] || len(collection.Indexes) > moduledata.MaxIndexes {
			return moduledata.ErrInvalid
		}
		seen[collection.Name] = true
		indexes := map[string]bool{}
		for _, index := range collection.Indexes {
			if !identifier.MatchString(index) || len(index) > 48 || indexes[index] {
				return moduledata.ErrInvalid
			}
			indexes[index] = true
		}
	}
	return nil
}

// New rejects duplicate IDs, missing dependencies and cycles before accessing
// persistence. The same module cannot silently replace another registration.
func New(registrations ...Registration) (*Registry, error) {
	if len(registrations) > 128 {
		return nil, moduledata.ErrInvalid
	}
	byID := map[string]Registration{}
	permissionIDs := map[string]bool{}
	sections := map[string]bool{"entries": true, "comments": true, "media": true, "roles": true, "settings": true}
	for _, entry := range registrations {
		m := copyManifest(entry.Manifest)
		if err := validate(m); err != nil {
			return nil, fmt.Errorf("module %q: %w", m.ID, err)
		}
		if _, exists := byID[m.ID]; exists {
			return nil, fmt.Errorf("duplicate module %q: %w", m.ID, moduledata.ErrConflict)
		}
		entry.Manifest = m
		if len(m.Permissions) > 64 {
			return nil, moduledata.ErrInvalid
		}
		for _, p := range m.Permissions {
			if !permissions.ValidID(p.ID) || !strings.HasPrefix(p.ID, m.ID+".") || permissionIDs[p.ID] || strings.TrimSpace(p.Title) == "" || len(p.Title) > 200 || !utf8.ValidString(p.Title) || strings.ContainsAny(p.Title, "\r\n\x00") {
				return nil, fmt.Errorf("module %q permission: %w", m.ID, moduledata.ErrInvalid)
			}
			permissionIDs[p.ID] = true
		}
		if err := adminui.Validate(m.ID, entry.Admin); err != nil {
			return nil, fmt.Errorf("module %q administration: %w", m.ID, err)
		}
		entry.Admin = adminui.Copy(entry.Admin)
		if entry.Admin != nil {
			for _, section := range entry.Admin.Sections {
				if sections[section.ID] {
					return nil, fmt.Errorf("admin section %q: %w", section.ID, moduledata.ErrConflict)
				}
				sections[section.ID] = true
			}
		}
		if err := validateOperations(&entry); err != nil {
			return nil, fmt.Errorf("module %q operations: %w", m.ID, err)
		}
		byID[m.ID] = entry
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	state := map[string]int{}
	ordered := []Registration{}
	var visit func(string) error
	visit = func(id string) error {
		if state[id] == 2 {
			return nil
		}
		if state[id] == 1 {
			return fmt.Errorf("module dependency cycle at %q: %w", id, moduledata.ErrInvalid)
		}
		entry, exists := byID[id]
		if !exists {
			return fmt.Errorf("missing module %q: %w", id, moduledata.ErrNotReady)
		}
		state[id] = 1
		seen := map[string]bool{}
		for _, dependency := range entry.Manifest.Requires {
			if dependency == id || seen[dependency] {
				return moduledata.ErrInvalid
			}
			seen[dependency] = true
			if err := visit(dependency); err != nil {
				return err
			}
		}
		state[id] = 2
		ordered = append(ordered, entry)
		return nil
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return &Registry{entries: ordered}, nil
}

// Administration returns copies of enabled modules' UI declarations. Their
// templates and asset bytes are not part of the public HTTP module catalog.
func (r *Registry) Administration() map[string]*adminui.Contribution {
	out := map[string]*adminui.Contribution{}
	for _, entry := range r.entries {
		if entry.Admin != nil {
			out[entry.Manifest.ID] = adminui.Copy(entry.Admin)
		}
	}
	return out
}

func (r *Registry) Permissions() []permissions.Definition {
	out := []permissions.Definition{}
	for _, entry := range r.entries {
		out = append(out, entry.Manifest.Permissions...)
	}
	return out
}

func (r *Registry) Manifests() []Manifest {
	out := make([]Manifest, 0, len(r.entries))
	for _, entry := range r.entries {
		out = append(out, copyManifest(entry.Manifest))
	}
	return out
}

// Migrate runs only on explicit initialization. Each namespace upgrade is
// atomic; a failed dependency stops later modules. Earlier completed namespace
// upgrades remain committed and are safe to retry.
func (r *Registry) Migrate(ctx context.Context, provider moduledata.Provider) error {
	if provider == nil {
		return errors.New("module storage provider is required")
	}
	for _, entry := range r.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := provider.MigrateModule(ctx, copyManifest(entry.Manifest).Data, entry.Migrate); err != nil {
			return fmt.Errorf("initialize module %q: %w", entry.Manifest.ID, err)
		}
	}
	return nil
}

// Open validates every registered data version. It never creates tables or
// upgrades data during request serving.
func (r *Registry) Open(ctx context.Context, provider moduledata.Provider) (*Runtime, error) {
	if provider == nil {
		return nil, errors.New("module storage provider is required")
	}
	lifetime, cancel := context.WithCancel(context.Background())
	out := &Runtime{runtimeState: runtimeState{lifetime: lifetime, cancel: cancel, done: make(chan struct{})}, manifests: r.Manifests(), data: map[string]moduledata.Namespace{}, entries: r.entries, operations: map[string]map[string]moduleapi.Operation{}, eventAccess: map[string]moduleapi.Access{}}
	for _, entry := range r.entries {
		if err := ctx.Err(); err != nil {
			cancel()
			return nil, err
		}
		data, err := provider.OpenModule(ctx, copyManifest(entry.Manifest).Data)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("open module %q: %w", entry.Manifest.ID, err)
		}
		if data == nil {
			cancel()
			return nil, moduledata.ErrNotReady
		}
		out.data[entry.Manifest.ID] = data
		out.operations[entry.Manifest.ID] = map[string]moduleapi.Operation{}
		for _, op := range entry.Operations {
			out.operations[entry.Manifest.ID][op.Name] = op
		}
		if entry.Events != nil {
			out.eventAccess[entry.Manifest.ID] = *entry.Events
		}
	}
	return out, nil
}

func (r *Runtime) Manifests() []Manifest {
	out := make([]Manifest, 0, len(r.manifests))
	for _, m := range r.manifests {
		out = append(out, copyManifest(m))
	}
	return out
}
func (r *Runtime) Data(id string) (moduledata.Namespace, error) {
	r.gate.Lock()
	closed := r.closed
	r.gate.Unlock()
	if closed {
		return nil, moduleapi.ErrClosed
	}
	data, ok := r.data[id]
	if !ok {
		return nil, moduledata.ErrNotFound
	}
	return data, nil
}
