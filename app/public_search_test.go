package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/storage"
)

func TestRuntimePublicSearchRefreshAfterExternalPublication(t *testing.T) {
	cfg := app.Defaults()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "site.db")
	db, err := storage.OpenSQLite(cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	runtime, err := app.NewContext(t.Context(), cfg, app.Components{Store: db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	e, err := db.CreateEntry(t.Context(), "author", storage.EntryInput{Slug: "external-publish", Title: "External publication"}, "create-external")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "author", e.ID, e.Revision, "publish-external"); err != nil {
		t.Fatal(err)
	}
	getIndex := func() *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		runtime.ServeHTTP(response, httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/search/index.json", nil))
		return response
	}
	if response := getIndex(); response.Code != 200 || strings.Contains(response.Body.String(), "External publication") {
		t.Fatal("index request performed an implicit database refresh", response.Code)
	}
	if err := runtime.RebuildPublicSearch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if response := getIndex(); response.Code != 200 || !strings.Contains(response.Body.String(), "External publication") {
		t.Fatal("external publication was not refreshed", response.Code, response.Body.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runtime.RebuildPublicSearch(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("public refresh lost cancellation", err)
	}
	if response := getIndex(); response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "External publication") {
		t.Fatal("failed refresh retained old public bytes", response.Code)
	}
}

type refreshHandler struct {
	err error
}

func (*refreshHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}
func (h *refreshHandler) RebuildPublicSearch(context.Context) error  { return h.err }

func TestRuntimePublicSearchRefreshDelegatesOrRejectsUnsupportedHandler(t *testing.T) {
	failure := errors.New("custom index refresh failed")
	runtime, err := app.New(app.Defaults(), app.Components{Handler: &refreshHandler{err: failure}})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.RebuildPublicSearch(t.Context()); !errors.Is(err, failure) {
		t.Fatal("custom refresh error lost", err)
	}
	runtime, err = app.New(app.Defaults(), app.Components{Handler: http.NotFoundHandler()})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.RebuildPublicSearch(t.Context()); err == nil {
		t.Fatal("unsupported handler silently accepted a refresh")
	}
}

type startupSearchRepository struct{ storage.Repository }

func (startupSearchRepository) Ready(context.Context) error { return nil }
func (startupSearchRepository) PublicSearchEntries(ctx context.Context) ([]storage.PublicSearchEntry, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestNewContextBoundsPublicSearchInitialization(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := app.NewContext(ctx, app.Defaults(), app.Components{Store: startupSearchRepository{}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("public index initialization discarded startup deadline", err)
	}
}
