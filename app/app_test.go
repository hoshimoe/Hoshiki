package app_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/storage"
)

type wrappedRepository struct {
	storage.Repository
	notices atomic.Int32
}

func (r *wrappedRepository) LegacyNotice(ctx context.Context) (string, error) {
	r.notices.Add(1)
	return r.Repository.LegacyNotice(ctx)
}

func TestPublicAssemblyUsesInjectedRepository(t *testing.T) {
	cfg := app.Defaults()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "site.db")
	cfg.MediaDir = t.TempDir()
	db, err := storage.OpenSQLite(cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	provider := &wrappedRepository{Repository: db}
	runtime, err := app.New(cfg, app.Components{Store: provider})
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	w := httptest.NewRecorder()
	runtime.ServeHTTP(w, httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/", nil))
	if w.Code != http.StatusOK || provider.notices.Load() == 0 {
		t.Fatalf("injected backend not used: status=%d calls=%d", w.Code, provider.notices.Load())
	}
	// A listener can be owned by a composition module; cancellation must drain
	// the public runtime before the caller releases its database provider.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runtime.ServeListener(ctx, listener) }()
	request, _ := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/healthz", nil)
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		cancel()
		t.Fatalf("listener probe status %d", response.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runtime failed to drain")
	}
	if err = db.Ready(t.Context()); err != nil {
		t.Fatalf("runtime closed caller's provider: %v", err)
	}
}

func TestStandaloneRejectsMissingExternalProvider(t *testing.T) {
	cfg := app.Defaults()
	cfg.DatabaseDriver = "external"
	if _, err := app.OpenDefault(t.Context(), cfg); err == nil {
		t.Fatal("external backend silently fell back to SQLite")
	}
}

func TestCancelledStartupDoesNotConnectToSQLServer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, driver := range []string{"postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			cfg := app.Defaults()
			cfg.DatabaseDriver = driver
			// Deliberately malformed: cancellation wins before credentials are parsed
			// or a connector can start DNS, TLS or network work.
			cfg.Secrets.DatabaseDSN = "unused-connection-configuration"
			if _, err := app.OpenDefault(ctx, cfg); !errors.Is(err, context.Canceled) {
				t.Fatalf("startup ignored cancellation: %v", err)
			}
		})
	}
}
