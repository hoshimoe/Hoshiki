package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func postTestEmote(t *testing.T, s *Server, width int, key string) *httptest.ResponseRecorder {
	t.Helper()
	return postTestEmoteInPack(t, s, width, "笑臉", "", key)
}

func postTestEmoteInPack(t *testing.T, s *Server, width int, label, scope, key string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "face.png")
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, width, 2))); err != nil {
		t.Fatal(err)
	}
	if err = form.WriteField("label", label); err != nil {
		t.Fatal(err)
	}
	if scope != "" {
		if err = form.WriteField("scope", scope); err != nil {
			t.Fatal(err)
		}
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost:26820/api/v1/emotes/upload", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func testEmoteCatalog(t *testing.T, s *Server) []emoteCatalogGroup {
	t.Helper()
	w := request(s, "GET", "/api/v1/emotes", "")
	if w.Code != 200 {
		t.Fatalf("catalog: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Groups []emoteCatalogGroup `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Groups
}

func putTestEmotePack(t *testing.T, s *Server, scope, name string) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PUT", "http://localhost:26820/api/v1/emotes/pack?scope="+scope, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func testEmotePack(t *testing.T, s *Server, scope string) (string, []emoteCatalogItem) {
	t.Helper()
	w := request(s, "GET", "/api/v1/emotes/pack?scope="+scope, "")
	if w.Code != 200 {
		t.Fatalf("pack %s: %d %s", scope, w.Code, w.Body.String())
	}
	var result struct {
		Name  string             `json:"name"`
		Items []emoteCatalogItem `json:"items"`
		Total int                `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != len(result.Items) {
		t.Fatalf("unexpected pack count: %#v", result)
	}
	return result.Name, result.Items
}

func uploadedTestEmote(t *testing.T, response *httptest.ResponseRecorder) emoteCatalogItem {
	t.Helper()
	if response.Code != 201 {
		t.Fatalf("upload: %d %s", response.Code, response.Body.String())
	}
	var result struct {
		Item emoteCatalogItem `json:"item"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Item
}

func TestEmoteCatalogDefaultSourcesAndNonemptyGroups(t *testing.T) {
	s, db, _ := fixture(t)
	if err := db.SetTheme(t.Context(), "operator", "forum", store.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetEmotePackName(t.Context(), "reader", false, "尚未上傳的貼圖包", store.ID()); err != nil {
		t.Fatal(err)
	}
	groups := testEmoteCatalog(t, s)
	if len(groups) != 3 {
		t.Fatalf("empty theme/user/site groups must not be advertised: %#v", groups)
	}
	expected := map[string]struct {
		label, source string
		minimum       int
	}{
		"unicode": {"系統預設", "system", 40},
		"kaomoji": {"顏文字", "kaomoji", 20},
		"hoshiki": {"Hoshiki 預設", "hoshiki", 12},
	}
	for _, group := range groups {
		want, ok := expected[group.ID]
		if !ok || group.Label != want.label || group.Source != want.source || len(group.Items) < want.minimum {
			t.Fatalf("missing or unexpanded default source: %#v", group)
		}
		for _, item := range group.Items {
			if item.Label == "" || item.Text == "" || item.URL != "" {
				t.Fatalf("default item is not usable text: %#v", item)
			}
		}
		delete(expected, group.ID)
	}
	if len(expected) != 0 {
		t.Fatal("missing default groups", expected)
	}
	if err := db.SetTheme(t.Context(), "operator", "celestia", store.ID()); err != nil {
		t.Fatal(err)
	}
	groups = testEmoteCatalog(t, s)
	if len(groups) != 4 {
		t.Fatalf("theme with real items should add one group: %#v", groups)
	}
	found := false
	for _, group := range groups {
		if len(group.Items) == 0 {
			t.Fatal("empty group", group.ID)
		}
		if group.ID == "theme" {
			found = group.Source == "theme" && group.Label == "Celestia 星穹" && len(group.Items) == 3
		}
	}
	if !found {
		t.Fatal("real theme emotes missing", groups)
	}
}

func TestEmotePackScopePermissions(t *testing.T) {
	s, _, _ := fixture(t)
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "admin"}}
	identity := &testIdentityService{}
	s.auth = identity
	reader := &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader", IsAdmin: true}
	admin := &auth.Identity{MemberID: "admin", Issuer: "test", Subject: "admin"}
	for _, tc := range []struct {
		name, scope string
		identity    *auth.Identity
		status      int
	}{
		{"anonymous personal", "personal", nil, 401},
		{"anonymous site", "site", nil, 401},
		{"reader personal", "personal", reader, 200},
		{"reader cannot spoof admin", "site", reader, 403},
		{"admin personal", "personal", admin, 200},
		{"admin site", "site", admin, 200},
		{"invalid scope", "someone-else", admin, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identity.Identity = tc.identity
			if w := request(s, "GET", "/api/v1/emotes/pack?scope="+tc.scope, ""); w.Code != tc.status {
				t.Fatalf("read: %d %s", w.Code, w.Body.String())
			}
			wantWrite := tc.status
			if tc.identity == reader && tc.scope == "personal" {
				wantWrite = 403
			}
			if w := putTestEmotePack(t, s, tc.scope, "測試貼圖包"); w.Code != wantWrite {
				t.Fatalf("rename: %d %s", w.Code, w.Body.String())
			}
		})
	}
	identity.Identity = reader
	if w := postTestEmoteInPack(t, s, 2, "禁止的站長貼圖", "site", store.ID()); w.Code != 403 {
		t.Fatal("reader uploaded a site sticker", w.Code, w.Body.String())
	}
	if w := postTestEmoteInPack(t, s, 2, "無效範圍", "someone-else", store.ID()); w.Code != 403 {
		t.Fatal("invalid upload scope accepted", w.Code)
	}
	r := httptest.NewRequest("PUT", "http://localhost:26820/api/v1/emotes/pack?scope=personal", strings.NewReader(`{"name":"缺少 CSRF"}`))
	r.Header.Set("Idempotency-Key", store.ID())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("rename accepted without CSRF", w.Code)
	}
}

func TestEmotePacksSeparateAdminPersonalAndRenderReaderStickers(t *testing.T) {
	s, db, _ := fixture(t)
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "admin"}, {Issuer: "test", Subject: "reader"}}
	identity := &testIdentityService{Identity: &auth.Identity{MemberID: "admin", Issuer: "test", Subject: "admin"}}
	s.auth = identity
	for scope, name := range map[string]string{"site": "本站精選", "personal": "站長私房貼圖"} {
		if w := putTestEmotePack(t, s, scope, name); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	site := uploadedTestEmote(t, postTestEmoteInPack(t, s, 2, "站內笑臉", "", store.ID()))
	personal := uploadedTestEmote(t, postTestEmoteInPack(t, s, 2, "私房笑臉", "personal", store.ID()))
	for _, tc := range []struct{ scope, name, id string }{
		{"site", "本站精選", site.ID}, {"personal", "站長私房貼圖", personal.ID},
	} {
		name, items := testEmotePack(t, s, tc.scope)
		if name != tc.name || len(items) != 1 || items[0].ID != tc.id || !items[0].CanDelete {
			t.Fatalf("admin %s pack mixed with another scope: %q %#v", tc.scope, name, items)
		}
	}
	identity.Identity = &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}
	if w := putTestEmotePack(t, s, "personal", "讀者貓咪包"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	reader := uploadedTestEmote(t, postTestEmoteInPack(t, s, 2, "讀者微笑", "personal", store.ID()))
	name, items := testEmotePack(t, s, "personal")
	if name != "讀者貓咪包" || len(items) != 1 || items[0].ID != reader.ID {
		t.Fatal("reader pack did not remain isolated", name, items)
	}
	identity.Identity = nil
	groups := testEmoteCatalog(t, s)
	want := map[string]struct{ label, source string }{
		site.ID: {"本站精選", "owner"}, personal.ID: {"站長私房貼圖", "users"}, reader.ID: {"讀者貓咪包", "users"},
	}
	packIDs := map[string]bool{}
	readerPackID := ""
	for _, group := range groups {
		for _, item := range group.Items {
			if expected, ok := want[item.ID]; ok {
				if group.Label != expected.label || group.Source != expected.source || item.CanDelete || item.URL == "" {
					t.Fatalf("incorrect public pack: %#v %#v", group, item)
				}
				if packIDs[group.ID] {
					t.Fatal("independent packs collapsed together", group.ID)
				}
				packIDs[group.ID] = true
				if item.ID == reader.ID {
					readerPackID = group.ID
				}
				delete(want, item.ID)
			}
		}
	}
	if len(want) != 0 {
		t.Fatal("named packs are not publicly usable", want)
	}
	entry, err := db.CreateEntry(t.Context(), "admin", store.EntryInput{
		Kind: "post", Slug: "reader-sticker", Title: "Reader sticker", Body: "Hello :emote_" + reader.ID + ":", Format: "markdown", Visibility: "public",
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.PublishEntry(t.Context(), "admin", entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	page := request(s, "GET", "/posts/reader-sticker", "")
	if page.Code != 200 || !strings.Contains(page.Body.String(), `src="/emotes/`+reader.ID+`"`) || !strings.Contains(page.Body.String(), `alt="讀者微笑"`) {
		t.Fatal("reader-uploaded sticker did not render in public content", page.Code, page.Body.String())
	}
	if err = db.DeleteEmote(t.Context(), "reader", reader.ID, store.ID(), false); err != nil {
		t.Fatal(err)
	}
	for _, group := range testEmoteCatalog(t, s) {
		if len(group.Items) == 0 || group.ID == readerPackID {
			t.Fatal("deleted final sticker left a fake empty pack", group)
		}
	}
}

func TestEmoteUploadIsSeparateFromAdminMedia(t *testing.T) {
	s, db, cfg := fixture(t)
	p := store.DefaultAccessPolicy()
	p.Roles = append(p.Roles, store.AccessRole{ID: "sticker-manager", Name: "Sticker manager", Permissions: []string{"admin.access", "emotes.manage"}})
	if _, err := db.SetAccessPolicy(t.Context(), "reader", p.Revision, p.Roles, p.DefaultRoleIDs, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetMemberRoles(t.Context(), "reader", "reader", 0, []string{"sticker-manager"}, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	identity := &testIdentityService{Identity: &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}}
	s.auth = identity
	key := store.ID()
	response := postTestEmote(t, s, 2, key)
	if response.Code != 201 {
		t.Fatal(response.Code, response.Body.String())
	}
	var result struct {
		Item emoteCatalogItem `json:"item"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Item.ID == "" || result.Item.URL != "/emotes/"+result.Item.ID {
		t.Fatal(result)
	}
	if retry := postTestEmote(t, s, 2, key); retry.Code != 201 {
		t.Fatal("emote retry", retry.Code, retry.Body.String())
	}
	files, err := os.ReadDir(cfg.MediaDir)
	if err != nil || len(files) != 1 {
		t.Fatal("repeated upload left orphan files", len(files), err)
	}
	if w := request(s, "GET", result.Item.URL, ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal("public emote image", w.Code)
	}
	if w := request(s, "POST", "/api/v1/admin/media", ""); w.Code != 403 {
		t.Fatal("emote granted admin media access", w.Code)
	}
	if w := postTestEmote(t, s, 513, store.ID()); w.Code != 422 {
		t.Fatal("oversized dimensions accepted", w.Code)
	}
	identity.Identity = &auth.Identity{MemberID: "other", Issuer: "test", Subject: "other"}
	r := httptest.NewRequest("DELETE", "http://localhost:26820/api/v1/emotes/"+result.Item.ID, nil)
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("other user deleted emote", w.Code)
	}
	identity.Identity = &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}
	r = httptest.NewRequest("DELETE", "http://localhost:26820/api/v1/emotes/"+result.Item.ID, nil)
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request(s, "GET", result.Item.URL, ""); w.Code != 404 {
		t.Fatal("deleted emote still public", w.Code)
	}
}
