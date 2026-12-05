package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"image"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
	hmedia "github.com/hoshimoe/hoshiki/media"
)

type memoryBlobStore struct {
	mu    sync.RWMutex
	items map[string]struct {
		data []byte
		mod  time.Time
	}
}

func newMemoryBlobStore() *memoryBlobStore {
	return &memoryBlobStore{items: map[string]struct {
		data []byte
		mod  time.Time
	}{}}
}

type bytesReadSeekCloser struct {
	*bytes.Reader
}

func (bytesReadSeekCloser) Close() error { return nil }

func (m *memoryBlobStore) Put(ctx context.Context, key string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := hmedia.ValidateKey(key); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[key] = struct {
		data []byte
		mod  time.Time
	}{data: append([]byte(nil), data...), mod: time.Now().UTC()}
	return nil
}

func (m *memoryBlobStore) Stat(ctx context.Context, key string) (hmedia.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return hmedia.ObjectInfo{}, err
	}
	if err := hmedia.ValidateKey(key); err != nil {
		return hmedia.ObjectInfo{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	item, ok := m.items[key]
	if !ok {
		return hmedia.ObjectInfo{}, hmedia.ErrNotFound
	}
	return hmedia.ObjectInfo{Size: int64(len(item.data)), ModTime: item.mod}, nil
}

func (m *memoryBlobStore) Open(ctx context.Context, key string) (io.ReadSeekCloser, hmedia.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, hmedia.ObjectInfo{}, err
	}
	if err := hmedia.ValidateKey(key); err != nil {
		return nil, hmedia.ObjectInfo{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	item, ok := m.items[key]
	if !ok {
		return nil, hmedia.ObjectInfo{}, hmedia.ErrNotFound
	}
	copied := append([]byte(nil), item.data...)
	return bytesReadSeekCloser{bytes.NewReader(copied)}, hmedia.ObjectInfo{Size: int64(len(copied)), ModTime: item.mod}, nil
}

func (m *memoryBlobStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := hmedia.ValidateKey(key); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func TestInjectedBlobStoreHandlesUploadThumbnailEmoteAndExport(t *testing.T) {
	site := newAdminSite(t)
	blobs := newMemoryBlobStore()
	site.s.SetMediaStore(blobs)
	csrf := site.s.auth.(*browserFixtureAuth).identity.CSRFToken
	ownerCookie := &http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"}

	// Upload an image via admin media endpoint.
	imgData := jpegFixture(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "shared.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(imgData); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, site.s.cfg.PublicURL+"/api/v1/admin/media", &body)
	req.AddCookie(ownerCookie)
	req.Header.Set("Origin", site.s.cfg.PublicURL)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Idempotency-Key", "blob-upload-key-1")
	rec := httptest.NewRecorder()
	site.s.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
	}
	var uploaded struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil || uploaded.ID == "" {
		t.Fatalf("decode upload: %v %s", err, rec.Body.String())
	}

	// Verify local MediaDir contains zero original files (all stored in BlobStore).
	entries, err := os.ReadDir(site.s.cfg.MediaDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			t.Fatalf("expected no original media files on local disk, found %s", entry.Name())
		}
	}

	// Publish an entry referencing the uploaded media (exercises verifyMedia against BlobStore).
	entry, err := site.db.CreateEntry(context.Background(), "owner", store.EntryInput{
		Slug:       "blob-post",
		Title:      "Blob Post",
		Body:       "![img](" + uploaded.URL + ")",
		Format:     "markdown",
		Visibility: "public",
		MediaIDs:   []string{uploaded.ID},
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := site.s.publishEntry(context.Background(), "owner", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatalf("publishEntry with BlobStore failed: %v", err)
	}

	// Serve original media publicly.
	orig := request(site.s, http.MethodGet, uploaded.URL, "")
	if orig.Code != 200 || orig.Header().Get("Content-Type") != "image/jpeg" || orig.Header().Get("ETag") == "" {
		t.Fatalf("serve original failed: %d ct=%s", orig.Code, orig.Header().Get("Content-Type"))
	}

	// Serve resized thumbnail (source read from BlobStore, cached locally under .thumbnails).
	thumb := request(site.s, http.MethodGet, uploaded.URL+"?width=320", "")
	if thumb.Code != 200 || thumb.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumbnail failed: %d %s", thumb.Code, thumb.Body.String())
	}
	cfgImg, _, err := image.DecodeConfig(bytes.NewReader(thumb.Body.Bytes()))
	if err != nil || cfgImg.Width != 320 {
		t.Fatalf("unexpected thumbnail dimensions: %+v err=%v", cfgImg, err)
	}
	thumbDir := filepath.Join(site.s.cfg.MediaDir, ".thumbnails")
	thumbFiles, err := os.ReadDir(thumbDir)
	if err != nil || len(thumbFiles) != 1 {
		t.Fatalf("expected 1 local cached thumbnail, got %d err=%v", len(thumbFiles), err)
	}

	// Upload and serve an emote via BlobStore.
	smallPNG := png1x1(t)
	var emoteBody bytes.Buffer
	emw := multipart.NewWriter(&emoteBody)
	_ = emw.WriteField("scope", "site")
	_ = emw.WriteField("label", "Blob Emote")
	epart, err := emw.CreateFormFile("file", "emote.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := epart.Write(smallPNG); err != nil {
		t.Fatal(err)
	}
	_ = emw.Close()
	ereq := httptest.NewRequest(http.MethodPost, site.s.cfg.PublicURL+"/api/v1/emotes/upload", &emoteBody)
	ereq.AddCookie(ownerCookie)
	ereq.Header.Set("Origin", site.s.cfg.PublicURL)
	ereq.Header.Set("X-CSRF-Token", csrf)
	ereq.Header.Set("Content-Type", emw.FormDataContentType())
	ereq.Header.Set("Idempotency-Key", "blob-emote-key-1")
	erec := httptest.NewRecorder()
	site.s.ServeHTTP(erec, ereq)
	if erec.Code != 201 {
		t.Fatalf("emote upload failed: %d %s", erec.Code, erec.Body.String())
	}
	var emoteResp struct {
		Item struct {
			URL string `json:"url"`
		} `json:"item"`
	}
	if err := json.Unmarshal(erec.Body.Bytes(), &emoteResp); err != nil || emoteResp.Item.URL == "" {
		t.Fatalf("decode emote: %v %s", err, erec.Body.String())
	}
	eserve := request(site.s, http.MethodGet, emoteResp.Item.URL, "")
	if eserve.Code != 200 || eserve.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("emote serve failed: %d ct=%s", eserve.Code, eserve.Header().Get("Content-Type"))
	}

	// Export public archive using BlobStore.
	expRec := site.get("owner", "/api/v1/admin/export?scope=public")
	if expRec.Code != 200 {
		t.Fatalf("export failed: %d %s", expRec.Code, expRec.Body.String())
	}
	gz, err := gzip.NewReader(bytes.NewReader(expRec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	foundMedia := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(hdr.Name, "media/") && strings.Contains(hdr.Name, uploaded.ID) {
			foundMedia = true
		}
	}
	if !foundMedia {
		t.Fatal("exported tar.gz missing uploaded media blob")
	}
}

func png1x1(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	data, _, _, err := encodeStaticImage(img, "png")
	if err != nil {
		t.Fatal(err)
	}
	return data
}
