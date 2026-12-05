package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/app"
	"github.com/hoshimoe/hoshiki/media"
	"github.com/hoshimoe/hoshiki/storage"
	"modernc.org/sqlite"
)

type startupRepository struct{ storage.Repository }

func (startupRepository) Ready(ctx context.Context) error { return ctx.Err() }
func (startupRepository) NotificationsReady(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}
func (startupRepository) ConfigureNotifications(context.Context, bool, string) error {
	panic("initialization continued after deadline")
}

func TestNewContextBoundsProviderInitialization(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	cfg := app.Defaults()
	cfg.SearchMode = "server" // This fixture exercises notification startup only.
	_, err := app.NewContext(ctx, cfg, app.Components{Store: startupRepository{}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup deadline: %v", err)
	}
}

type publishingOnlyRepository struct {
	storage.Repository
	initializations int
}

func (r *publishingOnlyRepository) NotificationsReady(context.Context) error {
	r.initializations++
	return errors.New("read-only view cannot initialize delivery")
}
func (r *publishingOnlyRepository) ConfigureNotifications(context.Context, bool, string) error {
	r.initializations++
	return errors.New("read-only view cannot change delivery")
}

func TestPublicReadOnlyRuntimeDoesNotInitializeOrExposePrivateOperations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "published.db")
	writer, err := storage.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Migrate(); err != nil {
		t.Fatal(err)
	}
	public := storage.EntryInput{Kind: "post", Slug: "published", Title: "Published view", Body: "Visible article", Format: "markdown", Visibility: "public", AllowFeed: true}
	entry, err := writer.CreateEntry(t.Context(), "owner", public, "create-public")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writer.PublishEntry(t.Context(), "owner", entry.ID, entry.Revision, "publish-public"); err != nil {
		t.Fatal(err)
	}
	// A full repository is deliberately used here. HTTP still must not expose
	// unpublished content or authenticated operations in a public-only view.
	public.Slug, public.Title, public.Body = "draft", "Private draft marker", "Private body marker"
	if _, err = writer.CreateEntry(t.Context(), "owner", public, "create-draft"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	connector, err := sqlite.NewConnector("file:" + filepath.ToSlash(path) + "?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	raw := sql.OpenDB(connector)
	raw.SetMaxOpenConns(1)
	t.Cleanup(func() { raw.Close() })
	repository := &publishingOnlyRepository{Repository: storage.WrapSQL(raw, "sqlite")}
	cfg := app.Defaults()
	cfg.MediaDir = t.TempDir()
	cfg.OIDC = app.OIDC{Issuer: "https://identity.example.test", ClientID: "publishing-view"}
	runtime, err := app.NewPublicReadOnly(cfg, repository)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtime.Close() })
	if err := runtime.RunBackground(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/posts/published", 200}, {"HEAD", "/posts/published", 200},
		{"GET", "/posts/draft", 404},
		{"GET", "/api/v1/admin/entries", 503}, {"GET", "/index.php/api/v1/admin/entries", 503},
		{"GET", "/api/v1/me", 503}, {"GET", "/api/v1/avatar-preferences", 503},
		{"GET", "/api/v1/notifications/preferences", 503}, {"GET", "/api/v1/emotes/pack", 503},
		{"GET", "/auth/callback?code=secret", 503}, {"GET", "/notifications/verify?token=secret", 503},
		{"GET", "/posts/published?token=secret", 503},
		{"POST", "/api/v1/entries/" + entry.ID + "/comments", 503},
		{"PUT", "/api/v1/admin/reading-settings", 503},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := httptest.NewRequest(test.method, cfg.PublicURL+test.path, nil)
			request.Header.Set("Cookie", "__Host-hoshiki-session=private-session")
			request.Header.Set("Authorization", "Bearer private-credential")
			response := httptest.NewRecorder()
			runtime.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status %d, want %d", response.Code, test.status)
			}
			if strings.Contains(response.Body.String(), "Private draft marker") || strings.Contains(response.Body.String(), "Private body marker") {
				t.Fatal("read-only response exposed a draft")
			}
		})
	}
	wrongHost := httptest.NewRequest(http.MethodPost, "https://other.example.test/api/v1/admin/entries", nil)
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, wrongHost)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("read-only gate bypassed the Host policy: %d", response.Code)
	}
	if repository.initializations != 0 {
		t.Fatalf("read-only runtime initialized notification state %d times", repository.initializations)
	}
	if _, err := raw.ExecContext(t.Context(), "INSERT INTO settings(key,value) VALUES('forbidden','true')"); err == nil {
		t.Fatal("fixture did not enforce database read-only mode")
	}
}

func TestComposedHandlerOwnsReadinessAndRetainsCallerProviderOwnership(t *testing.T) {
	cfg := app.Defaults()
	closed := false
	runtime, err := app.New(cfg, app.Components{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		Close: func() error { closed = true; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	runtime.ServeHTTP(response, httptest.NewRequest(http.MethodGet, cfg.PublicURL, nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("composed handler not used: %d", response.Code)
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if closed {
		t.Fatal("Runtime closed a caller-owned component")
	}
}

type staticBlobStore map[string][]byte

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

func (s staticBlobStore) Put(context.Context, string, []byte) error { return errors.New("read-only") }
func (s staticBlobStore) Delete(context.Context, string) error      { return errors.New("read-only") }
func (s staticBlobStore) Stat(_ context.Context, key string) (media.ObjectInfo, error) {
	b, ok := s[key]
	if !ok {
		return media.ObjectInfo{}, media.ErrNotFound
	}
	return media.ObjectInfo{Size: int64(len(b)), ModTime: time.Unix(1700000000, 0).UTC()}, nil
}
func (s staticBlobStore) Open(_ context.Context, key string) (io.ReadSeekCloser, media.ObjectInfo, error) {
	b, ok := s[key]
	if !ok {
		return nil, media.ObjectInfo{}, media.ErrNotFound
	}
	return nopSeekCloser{bytes.NewReader(b)}, media.ObjectInfo{Size: int64(len(b)), ModTime: time.Unix(1700000000, 0).UTC()}, nil
}

func TestPublicReadOnlyWithComponentsServesInjectedBlobStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "public-blobs.db")
	db, err := storage.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	payload := []byte("hello from shared blob store")
	sum := sha256.Sum256(payload)
	m := storage.Media{
		ID:         "0123456789abcdef0123456789abcdef",
		StorageKey: "0123456789abcdef0123456789abcdef.txt", // gitleaks:allow synthetic storage key
		Name:       "guide.txt",
		MIME:       "text/plain",
		Size:       int64(len(payload)),
		Checksum:   hex.EncodeToString(sum[:]),
		CreatedAt:  time.Now().UTC(),
	}
	if err := db.AddMedia(t.Context(), "owner", m); err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(t.Context(), "owner", storage.EntryInput{
		Slug:       "help-guide",
		Title:      "Help Guide",
		Body:       "See /media/" + m.ID + "/guide.txt",
		Visibility: "public",
		MediaIDs:   []string{m.ID},
	}, "blob-ro-entry-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishEntry(t.Context(), "owner", entry.ID, entry.Revision, "blob-ro-pub-1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	connector, err := sqlite.NewConnector("file:" + filepath.ToSlash(path) + "?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	raw := sql.OpenDB(connector)
	raw.SetMaxOpenConns(1)
	t.Cleanup(func() { raw.Close() })

	cfg := app.Defaults()
	cfg.MediaDir = t.TempDir() // Empty local directory: blob exists ONLY in staticBlobStore!
	runtime, err := app.NewPublicReadOnlyWithComponents(t.Context(), cfg, app.Components{
		Store: &publishingOnlyRepository{Repository: storage.WrapSQL(raw, "sqlite")},
		Media: staticBlobStore{m.StorageKey: payload},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtime.Close() })

	rec := httptest.NewRecorder()
	runtime.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, cfg.PublicURL+"/media/"+m.ID+"/guide.txt", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatalf("read-only runtime did not serve injected blob: code=%d body=%q", rec.Code, rec.Body.String())
	}
}
