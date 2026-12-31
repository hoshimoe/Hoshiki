package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/hoshimoe/hoshiki/identity"
	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/notify"
	"github.com/hoshimoe/hoshiki/internal/web"
	"github.com/hoshimoe/hoshiki/media"
	"github.com/hoshimoe/hoshiki/moduleapi"
	"github.com/hoshimoe/hoshiki/moduledata"
	"github.com/hoshimoe/hoshiki/modules"
	"github.com/hoshimoe/hoshiki/notification"
	"github.com/hoshimoe/hoshiki/permissions"
	"github.com/hoshimoe/hoshiki/storage"
)

type Config = config.Config
type Secrets = config.Secrets
type NotificationConfig = config.Notify
type OIDC = config.OIDC
type Administrator = config.Admin
type Setup = config.Setup
type Identity = identity.Identity
type IdentityService = identity.Service

func Defaults() Config                                { return config.Defaults() }
func LoadConfig(path, secrets string) (Config, error) { return config.Load(path, secrets) }

// Components are owned by the caller. Close, when provided to Run, is invoked
// after HTTP requests and background workers have stopped using the providers.
type Components struct {
	Store         storage.Repository
	Media         media.BlobStore
	Identity      IdentityService
	Notifications notification.SenderOptions
	// Modules adds trusted data modules to the built-in registrations. Removing
	// one stops opening it; its private stored data is retained.
	Modules []modules.Registration
	// DisabledModules omits selected registered modules while retaining their
	// stored data. Names must exist in the assembled registry.
	DisabledModules []string
	// Handler delegates HTTP composition to the factory. It owns readiness,
	// authentication and background work within that handler. Run still drains
	// its requests before invoking Close; non-serving commands require Store.
	Handler http.Handler
	Close   func() error
}

type Factory func(context.Context, Config) (Components, error)

func OpenDefault(ctx context.Context, cfg Config) (Components, error) {
	var unlock func() error
	var db *storage.SQL
	var err error
	switch cfg.DatabaseDriver {
	case "", "sqlite":
		if err = os.MkdirAll(filepath.Dir(cfg.DatabasePath), 0700); err != nil {
			return Components{}, err
		}
		lock := flock.New(cfg.DatabasePath + ".lock")
		locked, lockErr := lock.TryLock()
		if lockErr != nil {
			lock.Close()
			return Components{}, lockErr
		}
		if !locked {
			lock.Close()
			return Components{}, errors.New("site is in use; stop its service before running offline maintenance")
		}
		unlock = lock.Close
		db, err = storage.OpenSQLite(cfg.DatabasePath)
	case "postgres", "mysql":
		db, err = storage.OpenSQLContext(ctx, cfg.DatabaseDriver, cfg.Secrets.DatabaseDSN)
	default:
		return Components{}, errors.New("external storage requires an application provider")
	}
	if err != nil {
		if unlock != nil {
			unlock()
		}
		return Components{}, err
	}
	return Components{Store: db, Close: func() error {
		closeErr := db.Close()
		if unlock != nil {
			closeErr = errors.Join(closeErr, unlock())
		}
		return closeErr
	}}, nil
}

type Runtime struct {
	handler       http.Handler
	worker        *notify.Worker
	ownedIdentity *auth.Manager
	moduleData    *modules.Runtime
	bgMu          sync.Mutex
	bgCancel      context.CancelFunc
}

func externalBuiltinSupported(repo storage.Repository, id string) bool {
	switch id {
	case "friends":
		_, ok := repo.(storage.FriendRepository)
		return ok
	case "notices":
		_, ok := repo.(storage.NoticeRepository)
		return ok
	default:
		return false
	}
}

func assembleModules(cfgDisabled []string, components Components) (enabledReg *modules.Registry, disabledManifests []modules.Manifest, err error) {
	registrations := []modules.Registration{}
	_, hasModuleData := components.Store.(moduledata.Provider)
	if hasModuleData {
		registrations = append(registrations, modules.Builtins()...)
	} else {
		for _, builtin := range modules.Builtins() {
			if externalBuiltinSupported(components.Store, builtin.Manifest.ID) {
				registrations = append(registrations, builtin)
			}
		}
	}
	registrations = append(registrations, components.Modules...)
	complete, err := modules.New(registrations...)
	if err != nil {
		return nil, nil, err
	}
	known := map[string]bool{}
	for _, entry := range complete.Manifests() {
		known[entry.ID] = true
	}
	disabled := map[string]bool{}
	for _, id := range components.DisabledModules {
		if !known[id] || disabled[id] {
			return nil, nil, fmt.Errorf("unknown or repeated disabled module %q", id)
		}
		disabled[id] = true
	}
	for _, id := range cfgDisabled {
		if !known[id] {
			return nil, nil, fmt.Errorf("unknown disabled module %q", id)
		}
		disabled[id] = true
	}
	enabled := make([]modules.Registration, 0, len(registrations))
	disabledManifests = []modules.Manifest{}
	for _, entry := range registrations {
		if disabled[entry.Manifest.ID] {
			disabledManifests = append(disabledManifests, entry.Manifest)
		} else {
			enabled = append(enabled, entry)
		}
	}
	enabledReg, err = modules.New(enabled...)
	if err != nil {
		return nil, nil, err
	}
	return enabledReg, disabledManifests, nil
}

func moduleRegistry(components Components) (*modules.Registry, error) {
	reg, _, err := assembleModules(nil, components)
	return reg, err
}

// Initialize is the explicit schema lifecycle for assembled applications.
// Serving only opens the already initialized declarations and never migrates.
func Initialize(ctx context.Context, components Components) error {
	if components.Store == nil {
		return errors.New("storage provider is required")
	}
	registry, _, err := assembleModules(nil, components)
	if err != nil {
		return err
	}
	if err := configureModulePermissions(components, registry); err != nil {
		return err
	}
	if _, ok := components.Store.(moduledata.Provider); !ok && len(components.Modules) > 0 {
		return errors.New("registered modules require a module data provider")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = components.Store.Migrate(); err != nil {
		return err
	}
	if provider, ok := components.Store.(moduledata.Provider); ok {
		return registry.Migrate(ctx, provider)
	}
	return nil
}

func configureModulePermissions(components Components, registry *modules.Registry) error {
	definitions := registry.Permissions()
	provider, ok := components.Store.(permissions.Provider)
	if !ok {
		if len(definitions) > 0 {
			return errors.New("module permissions require a permission catalog provider")
		}
		return nil
	}
	known := map[string]bool{}
	for _, definition := range provider.PermissionCatalog() {
		known[definition.ID] = true
	}
	for _, definition := range definitions {
		known[definition.ID] = true
	}
	check := func(id string) error {
		if id != "" && !known[id] {
			return fmt.Errorf("module references unregistered permission %q", id)
		}
		return nil
	}
	for _, manifest := range registry.Manifests() {
		for _, operation := range manifest.Operations {
			if err := check(operation.Access.Permission); err != nil {
				return err
			}
		}
		if manifest.Events != nil {
			if err := check(manifest.Events.Permission); err != nil {
				return err
			}
		}
	}
	for _, contribution := range registry.Administration() {
		for _, section := range contribution.Sections {
			for _, id := range section.Permissions {
				if err := check(id); err != nil {
					return err
				}
			}
			for _, view := range section.Views {
				for _, id := range view.Permissions {
					if err := check(id); err != nil {
						return err
					}
				}
			}
		}
	}
	return provider.ConfigurePermissions(definitions)
}

// ModuleData returns only a registered namespace. Authorization belongs to the
// module's domain handlers; this is not a public browser data endpoint.
func (r *Runtime) ModuleData(id string) (moduledata.Namespace, error) {
	if r.moduleData == nil {
		return nil, moduledata.ErrNotFound
	}
	return r.moduleData.Data(id)
}
func (r *Runtime) Modules() []modules.Manifest {
	if r.moduleData == nil {
		return []modules.Manifest{}
	}
	return r.moduleData.Manifests()
}

// CallModule is the transport-independent equivalent of the module HTTP API.
// The embedding host must construct principal from its authenticated identity;
// never decode it from an untrusted operation request.
func (r *Runtime) CallModule(ctx context.Context, id, operation string, principal moduleapi.Principal, input json.RawMessage, key string) (json.RawMessage, error) {
	if r.moduleData == nil {
		return nil, moduleapi.ErrUnsupported
	}
	return r.moduleData.Call(ctx, id, operation, principal, input, key)
}

func (r *Runtime) ModuleEvents(ctx context.Context, id string, principal moduleapi.Principal, after int64, limit int) (moduledata.EventPage, error) {
	if r.moduleData == nil {
		return moduledata.EventPage{}, moduleapi.ErrUnsupported
	}
	return r.moduleData.Events(ctx, id, principal, after, limit)
}

func (r *Runtime) ModuleCatalog(principal moduleapi.Principal) []modules.Manifest {
	if r.moduleData == nil {
		return []modules.Manifest{}
	}
	return r.moduleData.Catalog(principal)
}

func New(cfg Config, components Components) (*Runtime, error) {
	return NewContext(context.Background(), cfg, components)
}

// NewContext bounds provider initialization with the caller's startup context.
func NewContext(ctx context.Context, cfg Config, components Components) (*Runtime, error) {
	return newRuntime(ctx, cfg, components, false)
}

// NewPublicReadOnly constructs a publishing view without authentication or
// notification initialization. The supplied repository must contain only
// validated public content and must reject writes independently of HTTP.
func NewPublicReadOnly(cfg Config, repository storage.Repository) (*Runtime, error) {
	return NewPublicReadOnlyWithComponents(context.Background(), cfg, Components{Store: repository})
}

// NewPublicReadOnlyWithComponents constructs a read-only publishing view with
// optional injected components such as a shared media.BlobStore.
func NewPublicReadOnlyWithComponents(ctx context.Context, cfg Config, components Components) (*Runtime, error) {
	cfg.OIDC = OIDC{}
	cfg.Admins = nil
	cfg.Setup = Setup{}
	cfg.Notify.Enabled = false
	components.Identity = nil
	components.Notifications = notification.SenderOptions{}
	components.Handler = nil
	return newRuntime(ctx, cfg, components, true)
}

func newRuntime(ctx context.Context, cfg Config, components Components, publicOnly bool) (*Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if components.Handler != nil {
		return &Runtime{handler: components.Handler}, nil
	}
	if components.Store == nil {
		return nil, errors.New("storage provider is required")
	}
	registry, disabledManifests, err := assembleModules(cfg.DisabledModules, components)
	if err != nil {
		return nil, err
	}
	if err = configureModulePermissions(components, registry); err != nil {
		return nil, err
	}
	if err := components.Store.Ready(ctx); err != nil {
		return nil, err
	}
	var dataModules *modules.Runtime
	if provider, ok := components.Store.(moduledata.Provider); ok {
		dataModules, err = registry.Open(ctx, provider)
		if err != nil {
			return nil, err
		}
	} else if len(components.Modules) > 0 {
		return nil, errors.New("registered modules require a module data provider")
	}
	var owned *auth.Manager
	identity := components.Identity
	if identity == nil {
		manager, err := auth.NewWithStore(components.Store, cfg)
		if err != nil {
			closeModuleRuntime(dataModules)
			return nil, err
		}
		manager.SetMemberResolver(components.Store.ResolveMember)
		identity, owned = manager, manager
	}
	var handler *web.Server
	if dataModules != nil {
		handler, err = web.NewContextWithExtensions(ctx, cfg, components.Store, identity, dataModules.Manifests(), registry.Administration(), publicOnly)
	} else if len(registry.Manifests()) > 0 || len(disabledManifests) > 0 {
		handler, err = web.NewContextWithExtensions(ctx, cfg, components.Store, identity, registry.Manifests(), registry.Administration(), publicOnly)
	} else if publicOnly {
		handler, err = web.NewPublicReadOnlyContext(ctx, cfg, components.Store, identity)
	} else {
		handler, err = web.NewContext(ctx, cfg, components.Store, identity)
	}
	if err != nil {
		if owned != nil {
			owned.Close()
		}
		closeModuleRuntime(dataModules)
		return nil, err
	}
	if dataModules != nil {
		handler.SetModuleRuntime(dataModules)
	}
	handler.SetDisabledDataModules(disabledManifests)
	if components.Media != nil {
		handler.SetMediaStore(components.Media)
	}
	if publicOnly {
		if dataModules != nil {
			if err = dataModules.StartReadOnly(ctx); err != nil {
				if owned != nil {
					owned.Close()
				}
				return nil, err
			}
		}
		return &Runtime{handler: handler, ownedIdentity: owned, moduleData: dataModules}, nil
	}
	worker, err := notify.NewWithSenderContext(ctx, components.Store, cfg, components.Notifications)
	if err != nil {
		if owned != nil {
			owned.Close()
		}
		closeModuleRuntime(dataModules)
		return nil, err
	}
	if dataModules != nil {
		if err = dataModules.Start(ctx); err != nil {
			worker.Stop()
			if owned != nil {
				owned.Close()
			}
			return nil, err
		}
	}
	return &Runtime{handler: handler, worker: worker, ownedIdentity: owned, moduleData: dataModules}, nil
}

func (r *Runtime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.handler.ServeHTTP(w, request)
}

// RebuildPublicSearch refreshes the browser search index after an externally
// owned publishing transaction commits. On failure the old index is invalidated.
// It is a no-op when database-backed public search is explicitly configured.
func (r *Runtime) RebuildPublicSearch(ctx context.Context) error {
	provider, ok := r.handler.(interface{ RebuildPublicSearch(context.Context) error })
	if !ok {
		return errors.New("HTTP handler does not support public search index rebuilds")
	}
	return provider.RebuildPublicSearch(ctx)
}

func (r *Runtime) Close() error {
	r.stopBackground()
	moduleErr := closeModuleRuntime(r.moduleData)
	if r.ownedIdentity != nil {
		return errors.Join(moduleErr, r.ownedIdentity.Close())
	}
	return moduleErr
}

func closeModuleRuntime(runtime *modules.Runtime) error {
	if runtime == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return runtime.Close(ctx)
}

// RunBackground runs this runtime's notification and module scheduler work when
// its HTTP handler is hosted by another server. Call it once instead of using
// ServeListener, cancel its context or call Close, and wait for it before
// releasing providers.
func (r *Runtime) RunBackground(ctx context.Context) error {
	if r.worker == nil {
		return nil
	}
	bgCtx, cancel := context.WithCancel(ctx)
	r.bgMu.Lock()
	r.bgCancel = cancel
	r.bgMu.Unlock()
	defer func() {
		cancel()
		r.bgMu.Lock()
		r.bgCancel = nil
		r.bgMu.Unlock()
	}()

	var wg sync.WaitGroup
	if runner, ok := r.handler.(interface{ RunCircleScheduler(context.Context) }); ok {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runner.RunCircleScheduler(bgCtx)
		}()
	}
	if runner, ok := r.handler.(interface{ RunEntryScheduler(context.Context) }); ok {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runner.RunEntryScheduler(bgCtx)
		}()
	}
	err := r.worker.Run(bgCtx)
	cancel()
	wg.Wait()
	return err
}

func (r *Runtime) stopBackground() {
	r.bgMu.Lock()
	cancel := r.bgCancel
	r.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if stopper, ok := r.handler.(interface{ StopBackground() }); ok {
		stopper.StopBackground()
	}
	if r.worker != nil {
		r.worker.Stop()
	}
}

// ServeListener takes ownership of listener and drains requests before returning.
// The caller can release its providers once this method has returned.
func (r *Runtime) ServeListener(ctx context.Context, listener net.Listener) error {
	return r.serveListener(ctx, listener, 25*time.Second)
}

func (r *Runtime) serveListener(ctx context.Context, listener net.Listener, shutdownTimeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		listener.Close()
		return err
	}
	var requests sync.WaitGroup
	var admission sync.Mutex
	stopping := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		admission.Lock()
		if stopping {
			admission.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		requests.Add(1)
		admission.Unlock()
		defer requests.Done()
		r.ServeHTTP(w, request)
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); _ = r.RunBackground(ctx) }()
	defer func() { r.stopBackground(); <-workerDone }()
	errorsCh := make(chan error, 1)
	go func() { errorsCh <- server.Serve(listener) }()
	var serveErr error
	serveReturned := false
	select {
	case serveErr = <-errorsCh:
		serveReturned = true
	case <-ctx.Done():
	}
	// Seal admission before waiting: a connection accepted just before shutdown
	// must not start using providers after the last active request has finished.
	admission.Lock()
	stopping = true
	admission.Unlock()
	r.stopBackground()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		_ = server.Close()
	}
	if !serveReturned {
		serveErr = <-errorsCh
	}
	// Closing connections cancels request contexts, but does not wait for their
	// handlers. Provider ownership cannot be returned until those users exit.
	requests.Wait()
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}

func Serve(ctx context.Context, cfg Config, components Components, version string) error {
	runtime, err := NewContext(ctx, cfg, components)
	if err != nil {
		return err
	}
	defer runtime.Close()
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	slog.Info("Hoshiki started", "address", listener.Addr().String(), "version", version)
	return runtime.ServeListener(ctx, listener)
}
