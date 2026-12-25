package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestAdminMediaDeletion(t *testing.T) {
	site := newCommentAuthorizationSite(t)
	s, db := site.s, site.db
	ownerID := site.members["owner"]

	saveFile := func(name string) store.Media {
		raw := tinyPNGBytes(t)
		m := store.Media{
			ID:         store.ID(),
			StorageKey: store.ID(),
			Name:       name,
			MIME:       "image/png",
			Size:       int64(len(raw)),
			Checksum:   checksum(raw),
			CreatedAt:  time.Now().UTC(),
		}
		if err := s.blobs.Put(t.Context(), m.StorageKey, raw); err != nil {
			t.Fatal(err)
		}
		if err := db.AddMedia(t.Context(), ownerID, m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	doDelete := func(id, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, s.cfg.PublicURL+"/api/v1/admin/media/"+id, nil)
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("X-CSRF-Token", "test-csrf")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		return w
	}

	site.as("owner")

	// 1. Success removes DB row, blob file, and cached thumbnail; GET /media returns 404.
	unused := saveFile("unused.png")
	thumbDir := filepath.Join(s.cfg.MediaDir, ".thumbnails")
	if err := os.MkdirAll(thumbDir, 0700); err != nil {
		t.Fatal(err)
	}
	thumbPath := filepath.Join(thumbDir, thumbnailKey(unused, 320)+".image")
	if err := os.WriteFile(thumbPath, []byte("thumb"), 0600); err != nil {
		t.Fatal(err)
	}
	delKey := store.ID()
	w := doDelete(unused.ID, delKey)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":true`) {
		t.Fatalf("expected 200 deleted, got %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(s.cfg.MediaDir, unused.StorageKey)); !os.IsNotExist(err) {
		t.Fatalf("expected blob removed, stat err=%v", err)
	}
	if _, err := os.Stat(thumbPath); !os.IsNotExist(err) {
		t.Fatalf("expected thumbnail removed, stat err=%v", err)
	}
	if getW := request(s, http.MethodGet, "/media/"+unused.ID+"/unused.png", ""); getW.Code != http.StatusNotFound {
		t.Fatalf("expected GET deleted media 404, got %d", getW.Code)
	}
	// Idempotent replay succeeds with 200.
	if replayW := doDelete(unused.ID, delKey); replayW.Code != http.StatusOK {
		t.Fatalf("expected replay 200, got %d %s", replayW.Code, replayW.Body.String())
	}

	// 2. Unknown ID returns 404.
	if w := doDelete(store.ID(), store.ID()); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown media, got %d %s", w.Code, w.Body.String())
	}

	// 3. Referenced by an entry's current revision returns 409 hoshiki.media_in_use.
	usedByEntry := saveFile("entry.png")
	if _, err := db.CreateEntry(t.Context(), ownerID, store.EntryInput{
		Kind: "post", Slug: "with-image", Title: "With Image",
		Body:   "![img](/media/" + usedByEntry.ID + "/entry.png)",
		Format: "markdown", Visibility: "public", AllowComments: true, AllowFeed: true,
	}, store.ID()); err != nil {
		t.Fatal(err)
	}
	w = doDelete(usedByEntry.ID, store.ID())
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for in-use entry media, got %d %s", w.Code, w.Body.String())
	}
	var errBody struct {
		Error struct {
			Code  string           `json:"code"`
			Usage store.MediaUsage `json:"usage"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &errBody); err != nil {
		t.Fatal(err)
	}
	if errBody.Error.Code != "hoshiki.media_in_use" || errBody.Error.Usage.Entries != 1 {
		t.Fatalf("unexpected 409 payload: %s", w.Body.String())
	}

	// 4. Active emote media returns 409.
	emoteMedia := saveFile("emote.png")
	if _, err := db.DB().Exec("INSERT INTO emotes(id,owner_id,site_owned,label,media_id,status,created_at) VALUES(?,?,?,?,?,?,?)",
		store.ID(), "", 1, "smile", emoteMedia.ID, "active", "2026-12-25T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if w := doDelete(emoteMedia.ID, store.ID()); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "hoshiki.media_in_use") {
		t.Fatalf("expected 409 for active emote media, got %d %s", w.Code, w.Body.String())
	}

	// 5. Media referenced only by a historic (superseded) revision deletes cleanly.
	historic := saveFile("historic.png")
	he, err := db.CreateEntry(t.Context(), ownerID, store.EntryInput{
		Kind: "post", Slug: "historic-img", Title: "Historic",
		Body:   "![old](/media/" + historic.ID + "/historic.png)",
		Format: "markdown", Visibility: "public", AllowComments: true, AllowFeed: true,
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveEntry(t.Context(), ownerID, he.ID, he.Revision, store.EntryInput{
		Kind: "post", Slug: "historic-img", Title: "Historic",
		Body: "removed image", Format: "markdown", Visibility: "public", AllowComments: true, AllowFeed: true,
	}, store.ID()); err != nil {
		t.Fatal(err)
	}
	if w := doDelete(historic.ID, store.ID()); w.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting historic-only media, got %d %s", w.Code, w.Body.String())
	}

	// 6. Member without media.manage gets 403.
	site.as("author")
	if w := site.call(http.MethodDelete, "/api/v1/admin/media/"+store.ID(), "", true); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without media.manage, got %d %s", w.Code, w.Body.String())
	}
}
