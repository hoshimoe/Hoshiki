package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func adminUploadFixture(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	s, db, _ := fixture(t)
	const provider = "https://upload-fixture.invalid"
	member, err := db.ResolveMember(context.Background(), provider, "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Admins = []config.Admin{{Issuer: provider, Subject: "owner"}}
	s.auth = &browserFixtureAuth{origin: s.cfg.PublicURL, identity: auth.Identity{MemberID: member, Issuer: provider, Subject: "owner", CSRFToken: "fixture-csrf"}}
	return s, db
}

func uploadRequest(t *testing.T, s *Server, filename, contentType string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	header.Set("Content-Type", contentType)
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", s.cfg.PublicURL+"/api/v1/admin/media", &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("Origin", s.cfg.PublicURL)
	r.Header.Set("X-CSRF-Token", "fixture-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func zipFixture(t *testing.T) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	file, err := writer.Create("example.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte("inside the archive")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestUploadChecksRealTypeAndAttachmentDownloads(t *testing.T) {
	s, db := adminUploadFixture(t)
	cases := []struct {
		name, contentType string
		data              []byte
		want              int
	}{
		{"photo.jpg", "image/jpeg", jpegFixture(t), 201},
		{"notes.txt", "text/plain", []byte("Notes in UTF-8.\nSecond line."), 201},
		{"document.pdf", "application/pdf", []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n"), 201},
		{"archive.zip", "application/zip", zipFixture(t), 201},
		{"renamed.png", "image/png", []byte("<html><script>alert(1)</script></html>"), 422},
		{"renamed.jpg", "text/html", jpegFixture(t), 422},
		{"renamed.txt", "text/plain", jpegFixture(t), 422},
		{"active.svg", "image/svg+xml", []byte(`<svg onload="alert(1)"></svg>`), 422},
		{"active.html", "text/html", []byte("<html>active</html>"), 422},
		{"active.txt", "text/plain", []byte("<script>alert(1)</script>"), 422},
		{"binary.txt", "text/plain", []byte{'M', 'Z', 0, 0, 4}, 422},
		{"broken.zip", "application/zip", []byte("PK\x03\x04broken"), 422},
		{"bad.pdf", "application/pdf", []byte("text that is not PDF"), 422},
		{"bad.txt", "text/plain", []byte{0xff, 0xfe, 1, 2}, 422},
	}
	for _, test := range cases {
		t.Run(test.name+test.contentType, func(t *testing.T) {
			response := uploadRequest(t, s, test.name, test.contentType, test.data)
			if response.Code != test.want {
				t.Fatal(response.Code, response.Body.String())
			}
			if test.want != 201 {
				return
			}
			var item mediaItem
			if err := json.Unmarshal(response.Body.Bytes(), &item); err != nil {
				t.Fatal(err)
			}
			if test.contentType == "image/jpeg" && item.MIME != "image/jpeg" {
				t.Fatal("JPEG converted to another format", item.MIME)
			}
			entry, err := db.CreateEntry(context.Background(), "owner", store.EntryInput{Title: "Upload", Slug: store.ID(), Body: "[File](" + item.URL + ")"}, store.ID())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.publishEntry(context.Background(), "owner", entry.ID, entry.Revision, store.ID()); err != nil {
				t.Fatal(err)
			}
			media := request(s, "GET", item.URL, "")
			if media.Code != 200 || media.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal(media.Code, media.Header())
			}
			if test.contentType != "image/jpeg" && (!strings.HasPrefix(media.Header().Get("Content-Disposition"), "attachment;") || !strings.Contains(media.Header().Get("Content-Security-Policy"), "sandbox")) {
				t.Fatal("attachment can execute inline", media.Header())
			}
		})
	}
}

func TestLegacyStoredImageMIMECannotMakeActiveContentInline(t *testing.T) {
	s, db, cfg := fixture(t)
	data := []byte("<html><script>alert(1)</script></html>")
	id := store.ID()
	media := store.Media{ID: id, StorageKey: id, Name: "legacy.png", MIME: "image/png", Size: int64(len(data)), Checksum: checksum(data), CreatedAt: time.Now()}
	if err := os.WriteFile(filepath.Join(cfg.MediaDir, id), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.AddMedia(context.Background(), "owner", media); err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(context.Background(), "owner", store.EntryInput{Title: "Legacy", Slug: "legacy-download", Body: "[File](/media/" + id + "/legacy.png)"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.publishEntry(context.Background(), "owner", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	response := request(s, "GET", "/media/"+id+"/legacy.png", "")
	if response.Code != 200 || response.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(response.Header().Get("Content-Disposition"), "attachment;") || response.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(response.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("legacy MIME assertion bypassed byte checks", response.Code, response.Header())
	}
}
