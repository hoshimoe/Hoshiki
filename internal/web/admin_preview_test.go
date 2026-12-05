package web

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

// go test ./internal/web -run '^TestAdminPreviewServer$' -count=1 -timeout=0 -args -hoshiki.admin-preview=26899
var adminPreviewPort = flag.String("hoshiki.admin-preview", "", "serve a seeded admin preview on this loopback port")

const previewIssuer = "https://preview.invalid"

// previewAuth signs every request in as a seeded member chosen by the role
// cookie: admin (default), author, moderator or reader. "expired" simulates an
// ended session. Browsers share cookies across ports, so the cookie name
// carries the port and two preview servers do not switch each other's member.
type previewAuth struct {
	origin     string
	cookie     string
	identities map[string]auth.Identity
}

func (p *previewAuth) Enabled() bool { return true }
func (p *previewAuth) Login(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: p.cookie, Value: "admin", Path: "/"})
	http.Redirect(w, r, auth.SafeReturn(r.URL.Query().Get("return")), http.StatusSeeOther)
}
func (p *previewAuth) Callback(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
func (p *previewAuth) Logout(w http.ResponseWriter, _ *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: p.cookie, Value: "expired", Path: "/"})
	w.WriteHeader(http.StatusNoContent)
}
func (p *previewAuth) Current(r *http.Request, _ bool) (*auth.Identity, error) {
	role := "admin"
	if cookie, err := r.Cookie(p.cookie); err == nil && cookie.Value != "" {
		role = cookie.Value
	}
	identity, ok := p.identities[role]
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	return &identity, nil
}
func (p *previewAuth) CheckCSRF(r *http.Request, identity *auth.Identity) error {
	if r.Header.Get("Origin") != p.origin || r.Header.Get("X-CSRF-Token") != identity.CSRFToken {
		return auth.ErrCSRF
	}
	return nil
}

// TestAdminPreviewServer serves a seeded site for interactive admin UI work.
// It is compiled only into the test binary and runs only with the flag above.
// Switch the signed-in member with /__preview/role?as=author.
func TestAdminPreviewServer(t *testing.T) {
	if *adminPreviewPort == "" {
		t.Skip("opt-in admin preview server")
	}
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "site.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+*adminPreviewPort)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Defaults()
	cfg.PublicURL = "http://localhost:" + *adminPreviewPort
	cfg.DatabasePath = filepath.Join(root, "site.db")
	cfg.MediaDir = filepath.Join(root, "media")
	cfg.Theme = "celestia"
	cfg.Title = "Hoshiki"
	cfg.Admins = []config.Admin{{Issuer: previewIssuer, Subject: "preview-admin"}}
	if err = os.MkdirAll(cfg.MediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	seed := previewSeed{t: t, ctx: ctx, db: db, mediaDir: cfg.MediaDir}
	members := seed.members()
	manager := &previewAuth{origin: cfg.PublicURL, cookie: "hoshiki-preview-role-" + *adminPreviewPort, identities: map[string]auth.Identity{}}
	for role, member := range members {
		manager.identities[role] = auth.Identity{MemberID: member.id, Issuer: previewIssuer, Subject: "preview-" + role, DisplayName: member.name, CSRFToken: "preview-csrf-" + role}
	}
	seed.content(members)
	handler, err := New(cfg, db, manager)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /__preview/role", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: manager.cookie, Value: r.URL.Query().Get("as"), Path: "/"})
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
	})
	mux.Handle("/", handler)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	t.Logf("admin preview ready at %s/admin", cfg.PublicURL)
	fmt.Printf("admin preview ready at %s/admin\n", cfg.PublicURL)
	if err = server.Serve(listener); err != nil && err != http.ErrServerClosed {
		t.Fatal(err)
	}
}

type previewMember struct{ id, name string }

type previewSeed struct {
	t        *testing.T
	ctx      context.Context
	db       *store.Store
	mediaDir string
	n        int
}

func (s *previewSeed) key() string { s.n++; return fmt.Sprintf("preview-seed-%d", s.n) }

func (s *previewSeed) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *previewSeed) members() map[string]previewMember {
	result := map[string]previewMember{}
	for _, item := range []struct{ role, name string }{{"admin", "Hoshi"}, {"author", "小石"}, {"moderator", "守望者"}, {"reader", "路過的讀者"}} {
		id, err := s.db.ResolveMember(s.ctx, previewIssuer, "preview-"+item.role, item.name)
		s.must(err)
		result[item.role] = previewMember{id: id, name: item.name}
	}
	policy, err := s.db.AccessPolicy(s.ctx)
	s.must(err)
	roles := append(policy.Roles, store.AccessRole{ID: "author", Name: "作者", Permissions: []string{store.PermissionAdminAccess, store.PermissionEntriesCreate, store.PermissionEntriesEditOwn, store.PermissionMediaManage, store.PermissionEmotesManage, store.PermissionCommentsCreate, store.PermissionCommentsReply}})
	_, err = s.db.SetAccessPolicy(s.ctx, result["admin"].id, policy.Revision, roles, policy.DefaultRoleIDs, s.key(), true)
	s.must(err)
	for role, assigned := range map[string][]string{"author": {"author"}, "moderator": {"moderator"}, "reader": {"member"}} {
		access, err := s.db.MemberAccess(s.ctx, result[role].id)
		s.must(err)
		_, err = s.db.SetMemberRoles(s.ctx, result["admin"].id, result[role].id, access.Revision, assigned, s.key(), true)
		s.must(err)
	}
	return result
}

func (s *previewSeed) image(name string, hue uint8, width, height int, format string) store.Media {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, color.RGBA{R: uint8(int(hue) + x/3), G: uint8(80 + y/3), B: uint8(200 - x/4), A: 255})
		}
	}
	var data bytes.Buffer
	mime := "image/jpeg"
	if format == "png" {
		mime = "image/png"
		s.must(png.Encode(&data, img))
	} else {
		s.must(jpeg.Encode(&data, img, &jpeg.Options{Quality: 88}))
	}
	id := store.ID()
	media := store.Media{ID: id, StorageKey: id + "." + format, Name: name, MIME: mime, Size: int64(data.Len()), Checksum: checksum(data.Bytes()), CreatedAt: time.Now()}
	s.must(os.WriteFile(filepath.Join(s.mediaDir, media.StorageKey), data.Bytes(), 0600))
	return media
}

func (s *previewSeed) content(members map[string]previewMember) {
	admin, author, reader := members["admin"].id, members["author"].id, members["reader"].id
	categories := map[string]store.Taxonomy{}
	for _, item := range [][2]string{{"技術筆記", "tech"}, {"生活", "life"}, {"隨筆", "notes"}, {"伺服器", "server"}} {
		category, err := s.db.CreateCategory(s.ctx, admin, item[0], item[1], s.key())
		s.must(err)
		categories[item[1]] = category
	}
	media := []store.Media{}
	for index := range 30 {
		item := s.image(fmt.Sprintf("photo-%02d.jpg", index+1), uint8(index*8), 480, 320, "jpg")
		s.must(s.db.AddMedia(s.ctx, admin, item))
		media = append(media, item)
	}
	titles := []struct {
		title, slug, category, status, author string
		days                                  int
	}{
		{"作業系統基礎 - 環境變數 & 環境變數的由來", "os-environment", "tech", "published", "admin", 2},
		{"隨筆 - 一個 Nginx 反代埋下的坑", "nginx-proxy-pitfall", "server", "published", "admin", 5},
		{"伺服器管理", "server-management", "server", "draft", "admin", 6},
		{"從 Typecho 遷移到 Hoshiki 的筆記", "typecho-to-hoshiki", "tech", "published", "admin", 9},
		{"秋天的散步路線", "autumn-walk", "life", "published", "author", 12},
		{"SQLite WAL 模式與備份", "sqlite-wal-backup", "tech", "published", "admin", 15},
		{"關於站點不允許留言附帶鏈接說明", "comment-links-notice", "notes", "published", "admin", 18},
		{"讀書筆記：設計的心理學", "design-psychology", "notes", "draft", "author", 20},
		{"用 Go 寫一個單檔部落格", "single-binary-blog", "tech", "published", "admin", 24},
		{"週末咖啡店觀察", "weekend-cafe", "life", "published", "author", 28},
		{"OIDC 登入流程整理", "oidc-flow", "tech", "published", "admin", 31},
		{"雙棧網路與 IPv6 的一些坑", "dual-stack-ipv6", "server", "published", "admin", 35},
		{"舊文章：2019 年回顧", "review-2019", "notes", "trash", "admin", 40},
		{"字體與排版的小事", "typography-notes", "notes", "published", "author", 44},
		{"Debian 13 重裝紀錄", "debian-13-reinstall", "server", "published", "admin", 48},
		{"未完成的旅行計畫", "travel-plan", "life", "draft", "admin", 50},
		{"CSS 層疊與 :where() 的取捨", "css-where", "tech", "published", "admin", 55},
		{"夜跑一個月", "night-running", "life", "published", "admin", 60},
		{"備份策略：3-2-1", "backup-321", "server", "published", "admin", 65},
		{"測試用草稿", "test-draft", "notes", "trash", "author", 70},
		{"Markdown 與 HTML 的界線", "markdown-html", "tech", "published", "admin", 75},
		{"十一月的雨", "november-rain", "life", "published", "admin", 80},
		{"Cloudflare 快取規則筆記", "cloudflare-cache", "server", "draft", "admin", 84},
		{"把部落格搬到新機器", "blog-migration", "server", "published", "admin", 90},
	}
	body := "## 前言\n\n這是一段預覽用的正文，包含 **粗體**、`行內程式碼` 與 [連結](https://example.invalid)。\n\n- 第一點\n- 第二點\n\n```go\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n```\n\n> 引用一段文字。\n"
	published := []store.Entry{}
	for index, item := range titles {
		actor := admin
		if item.author == "author" {
			actor = author
		}
		input := store.EntryInput{Kind: "post", Slug: item.slug, Title: item.title, Body: body, Format: "markdown", Visibility: "public", PublishedAt: time.Now().AddDate(0, 0, -item.days), AllowComments: true, AllowFeed: true, Taxonomies: []store.Taxonomy{categories[item.category], {Kind: "tag", Name: "預覽", Slug: "preview"}}}
		if index%5 == 0 {
			input.CoverMediaID = media[index].ID
		}
		entry, err := s.db.CreateEntry(s.ctx, actor, input, s.key())
		s.must(err)
		if item.status == "published" || item.status == "trash" {
			entry, err = s.db.PublishEntry(s.ctx, actor, entry.ID, entry.Revision, s.key())
			s.must(err)
		}
		if item.status == "trash" {
			entry, err = s.db.SetEntryState(s.ctx, actor, entry.ID, entry.Revision, "trash", s.key())
			s.must(err)
		}
		if item.status == "published" {
			published = append(published, entry)
		}
	}
	for _, item := range []struct{ title, slug, template, status string }{{"關於", "about", "builtin-about", "published"}, {"友情鏈接", "links", "builtin-friends", "published"}, {"歸檔", "archives", "builtin-archive", "published"}, {"技術板塊", "tech-board", "builtin-section", "draft"}, {"閱讀清單", "reading-list", "", "draft"}} {
		input := store.EntryInput{Kind: "page", Slug: item.slug, Title: item.title, Body: "頁面內容。", Format: "markdown", Visibility: "public", AllowComments: item.template == "builtin-friends", AllowFeed: false, PageTemplate: item.template}
		if item.template == "builtin-section" {
			input.Taxonomies = []store.Taxonomy{categories["tech"]}
		}
		entry, err := s.db.CreateEntry(s.ctx, admin, input, s.key())
		s.must(err)
		if item.status == "published" {
			_, err = s.db.PublishEntry(s.ctx, admin, entry.ID, entry.Revision, s.key())
			s.must(err)
		}
	}
	statuses := []string{"published", "published", "pending", "published", "hidden", "spam", "published", "pending"}
	names := []string{"路過的讀者", "阿明", "Kiri", "夜貓子", "spam-bot", "小雨", "Taro", "星野"}
	bodies := []string{"寫得很清楚，謝謝分享！", "請問這個設定在 Windows 上也一樣嗎？", "我也踩過同樣的坑 😂", "期待下一篇。", "BUY CHEAP WATCHES http://spam.invalid", "環境變數那段解釋得很好。\n第二行補充一下。", "照著做成功了。", "有沒有考慮過用 systemd 的 EnvironmentFile？"}
	for index := range 42 {
		entry := published[index%len(published)]
		created := time.Now().Add(-time.Duration(index*5) * time.Hour).UTC().Format(time.RFC3339Nano)
		member := ""
		if index%3 == 0 {
			member = reader
		}
		_, err := s.db.DB().Exec(`INSERT INTO comments(id,entry_id,parent_id,member_id,author_name,body,status,revision,created_at,updated_at,legacy_id) VALUES(?,?,NULL,?,?,?,?,1,?,?,'')`, store.ID(), entry.ID, member, names[index%len(names)], bodies[index%len(bodies)], statuses[index%len(statuses)], created, created)
		s.must(err)
	}
	for index, item := range []struct{ name, url, category string }{{"Hoshivel", "https://hoshivel.invalid", "朋友"}, {"碎界", "https://shattered.invalid", "朋友"}, {"星野的小站", "https://hoshino.invalid", "部落格"}, {"Taro Notes", "https://taro.invalid", "部落格"}, {"Kiri Lab", "https://kiri.invalid", "技術"}, {"夜貓子", "https://owl.invalid", "部落格"}, {"小雨日記", "https://rain.invalid", "生活"}, {"舊站備份", "https://old.invalid", "其他"}} {
		_, err := s.db.CreateFriend(s.ctx, admin, store.FriendInput{Name: item.name, URL: item.url, Category: item.category, Description: item.name + " 的介紹文字。", Visible: index != 7, SortOrder: index}, s.key())
		s.must(err)
	}
	_, err := s.db.SetEmotePackName(s.ctx, admin, true, "星記貼圖", s.key())
	s.must(err)
	for index, label := range []string{"開心", "疑惑", "晚安", "加油"} {
		sticker := s.image(fmt.Sprintf("sticker-%d.png", index+1), uint8(index*50), 96, 96, "png")
		_, err = s.db.AddEmote(s.ctx, admin, true, label, sticker, s.key())
		s.must(err)
	}
}
