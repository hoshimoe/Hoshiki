package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type browserFixtureAuth struct {
	origin   string
	identity auth.Identity
	readers  map[string]auth.Identity
}

func (f *browserFixtureAuth) Enabled() bool                                   { return true }
func (f *browserFixtureAuth) Login(w http.ResponseWriter, r *http.Request)    { http.NotFound(w, r) }
func (f *browserFixtureAuth) Callback(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
func (f *browserFixtureAuth) Logout(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
func (f *browserFixtureAuth) Current(r *http.Request, _ bool) (*auth.Identity, error) {
	cookie, err := r.Cookie("hoshiki-session")
	if err != nil {
		return nil, auth.ErrUnauthenticated
	}
	if cookie.Value != "synthetic-admin-session" {
		identity, ok := f.readers[cookie.Value]
		if !ok {
			return nil, auth.ErrUnauthenticated
		}
		return &identity, nil
	}
	identity := f.identity
	return &identity, nil
}
func (f *browserFixtureAuth) CheckCSRF(r *http.Request, identity *auth.Identity) error {
	if r.Header.Get("Origin") != f.origin || r.Header.Get("X-CSRF-Token") != identity.CSRFToken {
		return auth.ErrCSRF
	}
	return nil
}

// This fixture is compiled only into the opt-in Go test binary. Its synthetic
// authentication service exercises the actual web handlers and local roles.
func TestBrowserAdminFixture(t *testing.T) {
	if os.Getenv("HOSHIKI_ADMIN_BROWSER_QA") != "1" {
		t.Skip("opt-in local browser fixture")
	}
	script := os.Getenv("HOSHIKI_ADMIN_QA_SCRIPT")
	output := os.Getenv("HOSHIKI_ADMIN_QA_OUTPUT")
	if script == "" || output == "" {
		t.Fatal("browser fixture requires script and output paths")
	}
	readingPolish := os.Getenv("HOSHIKI_ADMIN_QA_READING_POLISH") == "1"
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Defaults()
	cfg.PublicURL = fmt.Sprintf("http://localhost:%d", listener.Addr().(*net.TCPAddr).Port)
	cfg.DatabasePath = filepath.Join(root, "site.db")
	cfg.MediaDir = filepath.Join(root, "media")
	cfg.Theme = "lumen"
	cfg.PluginsDir = os.Getenv("HOSHIKI_ADMIN_QA_PLUGINS")
	const provider = "https://browser-fixture.invalid"
	cfg.Admins = []config.Admin{{Issuer: provider, Subject: "browser-admin"}}
	member, err := db.ResolveMember(context.Background(), provider, "browser-admin", "Test administrator")
	if err != nil {
		t.Fatal(err)
	}
	manager := &browserFixtureAuth{origin: cfg.PublicURL, identity: auth.Identity{MemberID: member, Issuer: provider, Subject: "browser-admin", DisplayName: "Test administrator", CSRFToken: "fixture-csrf"}}
	reader, err := db.ResolveMember(context.Background(), provider, "browser-reader", "Test reader")
	if err != nil {
		t.Fatal(err)
	}
	manager.readers = map[string]auth.Identity{"synthetic-reader-session": {MemberID: reader, Issuer: provider, Subject: "browser-reader", DisplayName: "Test reader", CSRFToken: "fixture-csrf"}}
	title, body := "Comment test", "Synthetic text for browser interaction."
	if os.Getenv("HOSHIKI_ADMIN_QA_COMMENT_DEPTH") == "1" {
		title = "關於閱讀設定"
		body = "## 這會有什麼影響？\n\n這裡是文章的測試正文。\n\n## 如何使用翻譯？\n\n可以轉換成簡體中文。\n\n## 如何切回原文？\n\n文章會顯示原來的文字。"
	}
	if readingPolish {
		title = "閱讀細節驗收"
		body = "## 標題文字與 *強調*\n\n文章段落。\n\n### 保留 [作者連結](https://example.invalid/author-original) 的標題\n\n原有連結保持原意。\n\n## 程式碼\n\n```text\n  // leading spaces\n\tconst value = \"<tag> & 中文\";\n\nvalue += \"尾行\";\n```\n\n## 最後一節\n\n留言區在下方。"
	}
	commentEntry, err := db.CreateEntry(context.Background(), member, store.EntryInput{Kind: "post", Slug: "browser-comments", Title: title, Body: body, AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	commentEntry, err = db.PublishEntry(context.Background(), member, commentEntry.ID, commentEntry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	comment, err := db.AddComment(context.Background(), reader, store.CommentInput{EntryID: commentEntry.ID, AuthorName: "Test reader", Body: "Synthetic moderation example"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().Exec("UPDATE comments SET created_at=? WHERE id=?", time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano), comment.ID); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HOSHIKI_ADMIN_QA_COMMENT_DEPTH") == "1" || readingPolish {
		parent := ""
		depthCount := 6
		if readingPolish {
			depthCount = 8
		}
		for depth := range depthCount {
			id := fmt.Sprintf("depth-%d", depth)
			insertThreadComment(t, db, commentEntry.ID, id, parent, depth)
			if readingPolish {
				created := time.Date(2026, 11, 18, 18, 25+depth, 0, 0, time.UTC).Format(time.RFC3339Nano)
				author := fmt.Sprintf("第 %d 層讀者", depth)
				content := fmt.Sprintf("第 %d 層留言。\n第二行保持換行。", depth)
				if depth == 3 {
					author += " " + strings.Repeat("LongAuthor", 20)
				}
				if depth == 4 {
					content += "\n" + strings.Repeat("超長留言與中文排版 ", 12) + "\n" + strings.Repeat("UnbrokenASCII0123456789", 30)
				}
				if _, err = db.DB().Exec("UPDATE comments SET author_name=?,body=?,created_at=?,updated_at=? WHERE id=?", author, content, created, created, id); err != nil {
					t.Fatal(err)
				}
			}
			parent = id
		}
	}
	linksPage, err := db.CreateEntry(context.Background(), member, store.EntryInput{Kind: "page", Slug: "links", Title: "Links", Body: "Synthetic friend directory."}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(context.Background(), member, linksPage.ID, linksPage.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().Exec("INSERT INTO notification_preferences VALUES(?,?,1,0,'',0,'',?)", reader, "browser-reader@example.invalid", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(cfg.MediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for y := range 180 {
		for x := range 320 {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 100, A: 255})
		}
	}
	var imageBytes bytes.Buffer
	if err = jpeg.Encode(&imageBytes, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(root, "browser-upload.jpg")
	if err = os.WriteFile(imagePath, jpegWithOrientation(imageBytes.Bytes(), 6, binary.LittleEndian), 0600); err != nil {
		t.Fatal(err)
	}
	for index := range 27 {
		id := store.ID()
		media := store.Media{ID: id, StorageKey: id + ".jpg", Name: fmt.Sprintf("Fixture %02d.jpg", index), MIME: "image/jpeg", Size: int64(imageBytes.Len()), Checksum: checksum(imageBytes.Bytes()), CreatedAt: time.Now()}
		if err = os.WriteFile(filepath.Join(cfg.MediaDir, media.StorageKey), imageBytes.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if err = db.AddMedia(context.Background(), member, media); err != nil {
			t.Fatal(err)
		}
	}
	handler, err := New(cfg, db, manager)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	defer server.Close()
	go server.Serve(listener)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "node", script)
	command.Env = append(os.Environ(), "HOSHIKI_ADMIN_QA_BASE="+cfg.PublicURL, "HOSHIKI_ADMIN_QA_COOKIE=synthetic-admin-session", "HOSHIKI_ADMIN_QA_IMAGE="+imagePath, "HOSHIKI_ADMIN_QA_OUTPUT="+output)
	command.Env = append(command.Env, "HOSHIKI_ADMIN_QA_READER_COOKIE=synthetic-reader-session", "HOSHIKI_ADMIN_QA_SITE_TIME_ZONE="+cfg.Timezone)
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatalf("admin browser fixture: %v\n%s", err, data)
	}
}
