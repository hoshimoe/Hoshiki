package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
	hmedia "github.com/hoshimoe/hoshiki/media"
)

func fixture(t *testing.T) (*Server, *store.Store, config.Config) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults()
	cfg.DatabasePath = filepath.Join(root, "site.db")
	cfg.MediaDir = filepath.Join(root, "media")
	if err := os.Mkdir(cfg.MediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	// Synthetic authentication services use these stable IDs. Real providers
	// create the same member records through ResolveMember before a session.
	for _, id := range []string{"reader", "other", "other-reader", "pending-author"} {
		if _, err := db.DB().Exec("INSERT INTO members VALUES(?,?,?,?,?,?)", id, "test", id, id, "public-"+id, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	manager, err := auth.New(db.DB(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	s, err := New(cfg, db, manager)
	if err != nil {
		t.Fatal(err)
	}
	return s, db, cfg
}

func request(server *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:26820"+path, strings.NewReader(body))
	w := httptest.NewRecorder()
	server.ServeHTTP(w, r)
	return w
}

func TestReadOnlyAndHostBoundary(t *testing.T) {
	s, _, _ := fixture(t)
	for _, path := range []string{"/api/v1/admin/entries", "/api/v1/admin/comments", "/api/v1/admin/export?scope=private"} {
		w := request(s, "GET", path, "")
		if w.Code != 401 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("protected response is cacheable")
		}
	}
	for path, status := range map[string]int{"/api/v1/admin/entries": 401, "/api/v1/entries/unknown/comments": 401} {
		if w := request(s, "POST", path, `{"title":"evil"}`); w.Code != status {
			t.Fatalf("anonymous mutation %s: %d", path, w.Code)
		}
	}
	w := request(s, "GET", "/api/v1/me", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	r := httptest.NewRequest("GET", "http://attacker.invalid/", nil)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal("untrusted Host accepted")
	}
}

func TestPublicRevisionAndMediaWithdrawal(t *testing.T) {
	s, db, cfg := fixture(t)
	ctx := context.Background()
	id := store.ID()
	data := []byte("public test media")
	m := store.Media{ID: id, StorageKey: id, Name: "sample.png", MIME: "image/png", Size: int64(len(data)), Checksum: checksum(data), CreatedAt: time.Now(), LegacyPath: "/usr/uploads/2020/sample.png"}
	if err := os.WriteFile(filepath.Join(cfg.MediaDir, id), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.AddMedia(ctx, "author", m); err != nil {
		t.Fatal(err)
	}
	in := store.EntryInput{Kind: "post", Slug: "public-post", Title: "Visible title", Body: "Visible body ![image](/media/" + id + "/sample.png)", Format: "markdown", Visibility: "public", AllowFeed: true, AllowComments: true, AuthorName: "Hoshi"}
	e, err := db.CreateEntry(ctx, "author", in, "create-1")
	if err != nil {
		t.Fatal(err)
	}
	if w := request(s, "GET", "/media/"+id+"/sample.png", ""); w.Code != 404 {
		t.Fatal("draft media leaked", w.Code)
	}
	e, err = db.PublishEntry(ctx, "author", e.ID, e.Revision, "publish-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/posts/public-post", "/feed/", "/sitemap.xml"} {
		w := request(s, "GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret-draft") {
			t.Fatal("private revision leaked")
		}
	}
	for _, path := range []string{"/media/" + id + "/sample.png", m.LegacyPath} {
		w := request(s, "GET", path, "")
		if w.Code != 200 || w.Body.String() != string(data) {
			t.Fatal("published media unavailable", path, w.Code)
		}
	}
	in.Title = "secret-draft"
	in.Body = "secret-draft"
	e, err = db.SaveEntry(ctx, "author", e.ID, e.Revision, in, "save-two")
	if err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/posts/public-post", "")
	if strings.Contains(w.Body.String(), "secret-draft") || !strings.Contains(w.Body.String(), "Visible body") {
		t.Fatal("autosave modified published revision")
	}
	e, err = db.SetEntryState(ctx, "author", e.ID, e.Revision, "draft", "withdraw-1")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "http://localhost:26820/media/"+id+"/sample.png", nil)
	r.Header.Set("If-None-Match", `"`+m.Checksum+`"`)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal("withdrawn media served or returned 304", w.Code)
	}
	if w = request(s, "GET", "/posts/public-post", ""); w.Code != 404 {
		t.Fatal("withdrawn post readable")
	}
}

func TestPublicationChecksMediaBeforeCommit(t *testing.T) {
	s, db, cfg := fixture(t)
	ctx := context.Background()
	id := store.ID()
	content := []byte("intact media")
	media := store.Media{ID: id, StorageKey: id, Name: "file.png", MIME: "image/png", Size: int64(len(content)), Checksum: checksum(content), CreatedAt: time.Now()}
	if err := db.AddMedia(ctx, "author", media); err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(ctx, "author", store.EntryInput{Slug: "media-check", Title: "Media check", Body: "![file](/media/" + id + "/file.png)", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range [][]byte{nil, []byte("short"), []byte("broken media")} {
		if changed != nil {
			if err = os.WriteFile(filepath.Join(cfg.MediaDir, id), changed, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = s.publishEntry(ctx, "author", entry.ID, entry.Revision, store.ID()); err == nil {
			t.Fatal("published missing or corrupted media")
		}
		stored, readErr := db.Entry(ctx, entry.ID, false)
		if readErr != nil || stored.Revision != entry.Revision || stored.Status != "draft" {
			t.Fatalf("failed publication changed entry: %#v %v", stored, readErr)
		}
	}
	if err = os.WriteFile(filepath.Join(cfg.MediaDir, id), content, 0600); err != nil {
		t.Fatal(err)
	}
	key := store.ID()
	published, err := s.publishEntry(ctx, "author", entry.ID, entry.Revision, key)
	if err != nil || published.Status != "published" {
		t.Fatalf("valid media publication: %#v %v", published, err)
	}
	repeated, err := s.publishEntry(ctx, "author", entry.ID, entry.Revision, key)
	if err != nil || repeated.Revision != published.Revision {
		t.Fatalf("publication replay: %#v %v", repeated, err)
	}
}

func TestPublishingChecksTheFilesReadersSee(t *testing.T) {
	site := newCommentAuthorizationSite(t)
	site.as("owner")
	blobs := newMemoryBlobStore()
	site.s.SetMediaStore(blobs)
	content := []byte("synthetic image!")
	sum := sha256.Sum256(content)
	add := func(stored []byte) string {
		id := store.ID()
		if stored != nil {
			if err := blobs.Put(t.Context(), id, stored); err != nil {
				t.Fatal(err)
			}
		}
		if err := site.db.AddMedia(t.Context(), site.members["owner"], store.Media{ID: id, StorageKey: id, Name: "file.png", MIME: "image/png", Size: int64(len(content)), Checksum: hex.EncodeToString(sum[:])}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	gone, whole, noFile, short := store.ID(), add(content), add(nil), add(content[:1])
	altered := add([]byte("synthetic image?"))
	public := site.s.cfg.PublicURL
	image := func(address string) string { return "![file](" + address + "/file.png)" }
	for name, test := range map[string]struct {
		body, translation, cover, missing string
	}{
		"whole":                     {body: image("/media/" + whole)},
		"whole, full address":       {body: image(public + "/media/" + whole)},
		"gone":                      {body: image("/media/" + gone), missing: gone},
		"gone, full address":        {body: image(public + "/media/" + gone), missing: gone},
		"gone, relative address":    {body: image("../media/" + gone), missing: gone},
		"gone, link":                {body: "[file](" + public + "/media/" + gone + "/file.png)", missing: gone},
		"gone, translation":         {body: "text", translation: image(public + "/media/" + gone), missing: gone},
		"gone, another site":        {body: image("https://other.example/media/" + gone)},
		"gone, inline code":         {body: "`" + image("/media/"+gone) + "`"},
		"gone, code block":          {body: "```md\n" + image("/media/"+gone) + "\n```"},
		"gone, code block and link": {body: "```md\n" + image("/media/"+gone) + "\n```\n\n" + image("/media/"+gone), missing: gone},
		"no file":                   {body: image("/media/" + noFile), missing: noFile},
		"no file, relative address": {body: image("../media/" + noFile), missing: noFile},
		"no file, code block":       {body: "```md\n" + image("/media/"+noFile) + "\n```"},
		"no file, cover":            {body: "text", cover: noFile, missing: noFile},
		"short file":                {body: image("/media/" + short), missing: short},
		"altered file":              {body: image("/media/" + altered), missing: altered},
	} {
		t.Run(name, func(t *testing.T) {
			in := store.EntryInput{Slug: store.ID(), Title: "Image", Body: test.body, CoverMediaID: test.cover, Visibility: "public"}
			if test.translation != "" {
				in.Translations = []store.EntryTranslation{{Lang: "ja", Title: "Image", Body: test.translation}}
			}
			entry, err := site.db.CreateEntry(t.Context(), site.members["owner"], in, store.ID())
			if err != nil {
				t.Fatal(err)
			}
			w := publishOverHTTP(site, entry)
			if test.missing == "" {
				if w.Code != http.StatusOK {
					t.Fatalf("publication: %d %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "media_missing") || !strings.Contains(w.Body.String(), test.missing) {
				t.Fatalf("publication: %d %s", w.Code, w.Body)
			}
			if after, err := site.db.Entry(t.Context(), entry.ID, false); err != nil || after.Status != "draft" || after.Revision != entry.Revision {
				t.Fatalf("the refused draft changed: %#v %v", after, err)
			}
		})
	}
}

// A record may come back without its file, for example by importing the old site
// before copying its files.
func TestPublishingWaitsForTheFileOfARecordThatCameBack(t *testing.T) {
	site := newCommentAuthorizationSite(t)
	site.as("owner")
	blobs := newMemoryBlobStore()
	site.s.SetMediaStore(blobs)
	content := []byte("synthetic image!")
	sum := sha256.Sum256(content)
	id := store.ID()
	entry, err := site.db.CreateEntry(t.Context(), site.members["owner"], store.EntryInput{Slug: "back", Title: "Back", Body: "![file](" + site.s.cfg.PublicURL + "/media/" + id + "/file.png)", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err = site.db.AddMedia(t.Context(), site.members["owner"], store.Media{ID: id, StorageKey: id, Name: "file.png", MIME: "image/png", Size: int64(len(content)), Checksum: hex.EncodeToString(sum[:])}); err != nil {
		t.Fatal(err)
	}
	for _, stored := range [][]byte{nil, content[:1]} {
		if stored != nil {
			if err = blobs.Put(t.Context(), id, stored); err != nil {
				t.Fatal(err)
			}
		}
		if w := publishOverHTTP(site, entry); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("published with %d of %d bytes: %d %s", len(stored), len(content), w.Code, w.Body)
		}
	}
	// A storage that cannot answer is not a missing file: the request may be repeated.
	site.s.SetMediaStore(unavailableBlobStore{blobs})
	if w := publishOverHTTP(site, entry); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable storage: %d %s", w.Code, w.Body)
	}
	site.s.SetMediaStore(blobs)
	if err = blobs.Put(t.Context(), id, content); err != nil {
		t.Fatal(err)
	}
	if w := publishOverHTTP(site, entry); w.Code != http.StatusOK {
		t.Fatalf("the complete file: %d %s", w.Code, w.Body)
	}
	if public, err := site.db.MediaPublic(t.Context(), id); err != nil || !public {
		t.Fatalf("readers cannot get the file: %v", err)
	}
}

type unavailableBlobStore struct{ *memoryBlobStore }

func (unavailableBlobStore) Stat(context.Context, string) (hmedia.ObjectInfo, error) {
	return hmedia.ObjectInfo{}, errors.New("storage does not answer")
}

func publishOverHTTP(site *commentAuthorizationSite, entry store.Entry) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, site.s.cfg.PublicURL+"/api/v1/entries/"+entry.ID+"/publish", strings.NewReader(fmt.Sprintf(`{"revision":%d}`, entry.Revision)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", store.ID())
	r.Header.Set("X-CSRF-Token", "test-csrf")
	w := httptest.NewRecorder()
	site.s.ServeHTTP(w, r)
	return w
}

func TestPublicationRejectsSymlinkMedia(t *testing.T) {
	s, _, cfg := fixture(t)
	content := []byte("outside bytes")
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, content, 0600); err != nil {
		t.Fatal(err)
	}
	id := store.ID()
	if err := os.Symlink(outside, filepath.Join(cfg.MediaDir, id)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := s.verifyMedia(context.Background(), store.Media{StorageKey: id, Size: int64(len(content)), Checksum: checksum(content)}); err == nil {
		t.Fatal("accepted a symbolic link as immutable media")
	}
}

func TestRepeatedUploadReusesFileAndCleansRetry(t *testing.T) {
	s, db, cfg := fixture(t)
	data := []byte("image content")
	upload := func(data []byte, key string) (store.Media, string, error) {
		id := store.ID()
		m := store.Media{ID: id, StorageKey: id, Name: "image.png", MIME: "image/png", Size: int64(len(data)), Checksum: checksum(data), CreatedAt: time.Now()}
		path := filepath.Join(cfg.MediaDir, id)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		stored, err := s.saveUploadedMedia(context.Background(), "author", m, key)
		return stored, path, err
	}
	key := store.ID()
	first, originalPath, err := upload(data, key)
	if err != nil {
		t.Fatal(err)
	}
	retry, retryPath, err := upload(data, key)
	if err != nil || retry.ID != first.ID {
		t.Fatalf("repeated upload %v %v", retry, err)
	}
	if _, err = os.Stat(retryPath); !os.IsNotExist(err) {
		t.Fatal("retry left an unreferenced file")
	}
	if _, err = os.Stat(originalPath); err != nil {
		t.Fatal("original upload was removed")
	}
	_, differentPath, err := upload([]byte("different image"), key)
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("different payload accepted: %v", err)
	}
	if _, err = os.Stat(differentPath); !os.IsNotExist(err) {
		t.Fatal("conflicting upload left an unreferenced file")
	}
	_, total, err := db.ListMedia(context.Background(), 1, 100)
	if err != nil || total != 1 {
		t.Fatalf("media count=%d err=%v", total, err)
	}
	if err = os.Remove(originalPath); err != nil {
		t.Fatal(err)
	}
	_, retryPath, err = upload(data, key)
	if err == nil {
		t.Fatal("retry claimed success when the canonical file was missing")
	}
	if _, err = os.Stat(retryPath); !os.IsNotExist(err) {
		t.Fatal("failed replay left its new file")
	}
}

func TestTaxonomyKindsAndInvalidDateRoutes(t *testing.T) {
	s, db, _ := fixture(t)
	for _, kind := range []string{"category", "tag"} {
		in := store.EntryInput{Slug: "entry-" + kind, Title: "Only-" + kind, Body: "Body", Visibility: "public", Taxonomies: []store.Taxonomy{{Kind: kind, Name: "Same name", Slug: "same"}}}
		e, err := db.CreateEntry(context.Background(), "author", in, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.PublishEntry(context.Background(), "author", e.ID, e.Revision, store.ID()); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"category", "tag"} {
		response := request(s, "GET", "/"+kind+"/same/", "")
		other := "category"
		if kind == "category" {
			other = "tag"
		}
		if response.Code != 200 || !strings.Contains(response.Body.String(), "Only-"+kind) || strings.Contains(response.Body.String(), "Only-"+other) {
			t.Fatalf("mixed taxonomy kinds at %s: %d %s", kind, response.Code, response.Body.String())
		}
	}
	for _, path := range []string{"/date/nope/", "/date/2026/13/", "/date/2026/11/01/", "/tag/", "/category/"} {
		if response := request(s, "GET", path, ""); response.Code != 404 {
			t.Fatalf("malformed archive path %s returned %d", path, response.Code)
		}
	}
}

func TestBoundedInputAndRendering(t *testing.T) {
	s, db, _ := fixture(t)
	ctx := context.Background()
	in := store.EntryInput{Kind: "post", Slug: "xss", Title: `<script>alert(1)</script>`, Body: `<img src=x onerror="alert(1)"><script>alert(1)</script>safe`, Format: "html", Visibility: "public", AllowFeed: true}
	e, err := db.CreateEntry(ctx, "author", in, "create-xss")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(ctx, "author", e.ID, e.Revision, "publish-xss"); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/posts/xss", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "<script>alert") || strings.Contains(w.Body.String(), "onerror=") {
		t.Fatal("render XSS", w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "object-src 'none'") {
		t.Fatal("CSP missing")
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"body":"`+strings.Repeat("a", 2<<20)+`"}`))
	var v map[string]any
	if decode(r, &v) == nil {
		t.Fatal("oversized request accepted")
	}
	r = httptest.NewRequest("POST", "/", strings.NewReader(`{} {}`))
	if decode(r, &v) == nil {
		t.Fatal("multiple JSON documents accepted")
	}
	if w = request(s, "GET", "/readyz", ""); w.Code != 200 {
		t.Fatal("ready", w.Code)
	}
	if _, err = db.DB().Exec("UPDATE hoshiki_schema SET version=99"); err != nil {
		t.Fatal(err)
	}
	if w = request(s, "GET", "/readyz", ""); w.Code != 503 {
		t.Fatal("incompatible schema reported ready")
	}
	if w = request(s, "GET", "/healthz", ""); w.Code != 200 {
		t.Fatal("liveness tied to schema")
	}
	var output any
	if err = json.Unmarshal(request(s, "GET", "/api/v1/me", "").Body.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
}

func TestThemeSwitchKeepsContentAndChangesAssets(t *testing.T) {
	s, db, _ := fixture(t)
	if w := request(s, "GET", "/", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "/themes/celestia/assets/celestia.css") {
		t.Fatal("celestia theme not rendered", w.Code)
	}
	if err := db.SetTheme(context.Background(), "operator", "forum", "theme-forum-key"); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/themes/forum/assets/forum.css") {
		t.Fatal("active theme unchanged", w.Code)
	}
	if w = request(s, "GET", "/themes/forum/assets/forum.css", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `body[data-theme="forum"]`) {
		t.Fatal("theme asset unavailable")
	}
	// Legacy removed built-in theme IDs gracefully fall back to celestia.
	for _, legacy := range []string{"paper", "midnight", "lumen"} {
		if err := db.SetTheme(context.Background(), "operator", legacy, "theme-legacy-"+legacy); err != nil {
			t.Fatal(err)
		}
		if lw := request(s, "GET", "/", ""); lw.Code != 200 || !strings.Contains(lw.Body.String(), "/themes/celestia/assets/celestia.css") {
			t.Fatalf("legacy theme %s did not fall back to celestia: status=%d", legacy, lw.Code)
		}
	}
	if w = request(s, "GET", "/api/v1/admin/themes", ""); w.Code != 401 {
		t.Fatal("theme administration leaked")
	}
	if w = request(s, "PUT", "/api/v1/admin/theme", `{"id":"celestia"}`); w.Code != 401 {
		t.Fatal("theme selection unauthenticated")
	}
}

func TestSiteTimezoneAndPrivateCSP(t *testing.T) {
	s, _, _ := fixture(t)
	e := s.entryView(store.Entry{Kind: "post", Slug: "date", PublishedAt: time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC)})
	if e.Date != "2026.11.17" {
		t.Fatal("site timezone not applied", e.Date)
	}
	// Without configuration no page allows a third-party script or beacon.
	if policy := request(s, "GET", "/", "").Header().Get("Content-Security-Policy"); !strings.Contains(policy, "script-src 'self';") || !strings.Contains(policy, "connect-src 'self';") {
		t.Fatal("default public policy allows third-party origins", policy)
	}
	s.cfg.PublicCSP = config.PublicCSP{ScriptSrc: []string{"https://static.analytics.example"}, ConnectSrc: []string{"https://beacon.analytics.example"}}
	if policy := request(s, "GET", "/", "").Header().Get("Content-Security-Policy"); !strings.Contains(policy, "script-src 'self' https://static.analytics.example;") || !strings.Contains(policy, "connect-src 'self' https://beacon.analytics.example;") {
		t.Fatal("configured public analytics blocked", policy)
	}
	for _, path := range []string{"/admin", "/api/v1/me", "/login", "/auth/login", "/account", "/settings", "/write", "/notifications/verify"} {
		if w := request(s, "GET", path, ""); strings.Contains(w.Header().Get("Content-Security-Policy"), "analytics.example") {
			t.Fatal("third-party script allowed in private flow", path)
		}
	}
}
