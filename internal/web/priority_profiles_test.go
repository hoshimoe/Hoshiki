package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestPriorityPinningFiltersAndPublicMemberProfiles(t *testing.T) {
	site := newAdminSite(t)
	ctx := t.Context()

	ownerMember, err := site.db.GetMember(ctx, site.members["owner"])
	if err != nil {
		t.Fatal(err)
	}
	writerMember, err := site.db.GetMember(ctx, site.members["writer"])
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	createAndPublish := func(actorID, authorName, slug, title, body, visibility string, pinned, priority int, when time.Time, publish bool) store.Entry {
		t.Helper()
		e, err := site.db.CreateEntry(ctx, actorID, store.EntryInput{
			Kind:          "post",
			Slug:          slug,
			Title:         title,
			Body:          body,
			Format:        "markdown",
			AuthorName:    authorName,
			Visibility:    visibility,
			PublishedAt:   when,
			AllowComments: true,
			AllowFeed:     true,
			Pinned:        pinned,
			Priority:      priority,
		}, store.ID())
		if err != nil {
			t.Fatal(err)
		}
		if publish {
			e, err = site.db.PublishEntry(ctx, actorID, e.ID, e.Revision, store.ID())
			if err != nil {
				t.Fatal(err)
			}
		}
		return e
	}

	pinnedPost := createAndPublish(ownerMember.ID, "Owner", "pinned-announcement", "置頂公告", "pinned body keyword", "public", 10, 0, base, true)
	highPrioPost := createAndPublish(writerMember.ID, "Writer", "high-priority", "高優先級指南", "priority body keyword", "public", 0, 80, base.Add(time.Hour), true)
	normalNewer := createAndPublish(ownerMember.ID, "Owner", "normal-newer", "一般較新文章", "normal body keyword", "public", 0, 0, base.Add(3*time.Hour), true)
	_ = createAndPublish(ownerMember.ID, "Owner", "secret-draft-post", "草稿秘密標題", "secret draft body", "public", 0, 500, base.Add(4*time.Hour), false)
	privatePost := createAndPublish(ownerMember.ID, "Owner", "secret-private-post", "私人秘密標題", "secret private body", "public", 0, 500, base.Add(4*time.Hour), true)

	// Writer leaves a public comment on pinnedPost and a comment on privatePost before it is withdrawn to private.
	pubComment, err := site.db.AddComment(ctx, writerMember.ID, store.CommentInput{EntryID: pinnedPost.ID, Body: "這篇置頂很清楚！", AuthorName: "Writer"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := site.db.DB().Exec(`UPDATE comments SET created_at=? WHERE id=?`, time.Now().Add(-10*time.Minute).UTC().Format(time.RFC3339Nano), pubComment.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := site.db.AddComment(ctx, writerMember.ID, store.CommentInput{EntryID: privatePost.ID, Body: "不該曝光的私人文章留言", AuthorName: "Writer"}, store.ID()); err != nil {
		t.Fatal(err)
	}
	privatePost, err = site.db.SaveEntry(ctx, ownerMember.ID, privatePost.ID, privatePost.Revision, store.EntryInput{
		Kind:          "post",
		Slug:          "secret-private-post",
		Title:         "私人秘密標題",
		Body:          "secret private body",
		Format:        "markdown",
		AuthorName:    "Owner",
		Visibility:    "private",
		PublishedAt:   base.Add(4 * time.Hour),
		AllowComments: true,
		AllowFeed:     true,
		Priority:      500,
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := site.db.PublishEntry(ctx, ownerMember.ID, privatePost.ID, privatePost.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	if err := site.s.RebuildPublicSearch(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Homepage ordering: pinnedPost lead -> highPrioPost -> normalNewer; shows 置頂 badge & clickable author links.
	home := request(site.s, "GET", "/", "")
	if home.Code != http.StatusOK {
		t.Fatalf("home status %d", home.Code)
	}
	homeBody := home.Body.String()
	idxPinned := strings.Index(homeBody, "置頂公告")
	idxHigh := strings.Index(homeBody, "高優先級指南")
	idxNormal := strings.Index(homeBody, "一般較新文章")
	if idxPinned < 0 || idxHigh < 0 || idxNormal < 0 || !(idxPinned < idxHigh && idxHigh < idxNormal) {
		t.Fatalf("unexpected homepage order: pinned=%d high=%d normal=%d", idxPinned, idxHigh, idxNormal)
	}
	if !strings.Contains(homeBody, `lead-flag--pinned">置頂</span>`) {
		t.Fatal("homepage lead card missing pinned badge")
	}
	if !strings.Contains(homeBody, `/people/`+ownerMember.PublicKey) || !strings.Contains(homeBody, `/people/`+writerMember.PublicKey) {
		t.Fatal("homepage missing clickable author profile links")
	}

	// 2. Homepage filtering by author, pinned, and sort.
	byWriter := request(site.s, "GET", "/?author="+writerMember.PublicKey, "")
	if byWriter.Code != http.StatusOK || !strings.Contains(byWriter.Body.String(), "高優先級指南") || strings.Contains(byWriter.Body.String(), "一般較新文章") {
		t.Fatalf("author filter failed: %d", byWriter.Code)
	}
	onlyPinned := request(site.s, "GET", "/?pinned=1", "")
	if onlyPinned.Code != http.StatusOK || !strings.Contains(onlyPinned.Body.String(), "置頂公告") || strings.Contains(onlyPinned.Body.String(), "高優先級指南") {
		t.Fatalf("pinned filter failed: %d", onlyPinned.Code)
	}
	byNewest := request(site.s, "GET", "/?sort=newest", "")
	if byNewest.Code != http.StatusOK {
		t.Fatalf("newest sort status: %d", byNewest.Code)
	}
	if strings.Index(byNewest.Body.String(), "一般較新文章") > strings.Index(byNewest.Body.String(), "置頂公告") {
		t.Fatal("sort=newest did not place newest post first")
	}

	// 3. Archive filtering & priority sort.
	archiveRes := request(site.s, "GET", "/archives/?sort=priority&direction=desc", "")
	if archiveRes.Code != http.StatusOK {
		t.Fatalf("archive status: %d", archiveRes.Code)
	}
	archBody := archiveRes.Body.String()
	if !(strings.Index(archBody, "置頂公告") < strings.Index(archBody, "高優先級指南") && strings.Index(archBody, "高優先級指南") < strings.Index(archBody, "一般較新文章")) {
		t.Fatal("archive priority order wrong")
	}
	if !strings.Contains(archBody, `data-pinned="10"`) || !strings.Contains(archBody, `data-priority="80"`) || !strings.Contains(archBody, `/people/`+writerMember.PublicKey) {
		t.Fatal("archive missing priority/pinning/author metadata")
	}

	// 4. Search index includes public author_key, author_name, pinned, priority without leaking author_id or drafts.
	payload := searchPayload(t, site.s)
	if len(payload.Items) != 3 {
		t.Fatalf("search items = %d, want 3", len(payload.Items))
	}
	if payload.Items[0].Title != "置頂公告" || payload.Items[0].Pinned != 10 || payload.Items[0].AuthorKey != ownerMember.PublicKey {
		t.Fatalf("first search item: %#v", payload.Items[0])
	}
	if payload.Items[1].Title != "高優先級指南" || payload.Items[1].Priority != 80 || payload.Items[1].AuthorKey != writerMember.PublicKey {
		t.Fatalf("second search item: %#v", payload.Items[1])
	}
	rawSearch := request(site.s, "GET", "/search/index.json", "").Body.String()
	for _, forbidden := range []string{ownerMember.ID, writerMember.ID, "草稿秘密標題", "私人秘密標題"} {
		if strings.Contains(rawSearch, forbidden) {
			t.Fatalf("search index leaked %q", forbidden)
		}
	}

	// 5. Post page & comments link to author and commenter profiles while keeping .comment-permalink.
	postRes := request(site.s, "GET", "/posts/pinned-announcement", "")
	if postRes.Code != http.StatusOK {
		t.Fatalf("post status: %d", postRes.Code)
	}
	postBody := postRes.Body.String()
	if !strings.Contains(postBody, `href="/people/`+ownerMember.PublicKey+`"`) {
		t.Fatal("post header missing author profile link")
	}
	if !strings.Contains(postBody, `href="/people/`+writerMember.PublicKey+`"`) {
		t.Fatal("comment missing commenter profile link")
	}
	if !strings.Contains(postBody, `class="comment-permalink" href="#comment-`+pubComment.ID+`"`) {
		t.Fatal("comment missing .comment-permalink anchor")
	}

	// 6. Member profile page /people/{public_key} defaults to showing posts ONLY and hiding comments (anti-tracing default).
	writerProfileDefault := request(site.s, "GET", "/people/"+writerMember.PublicKey, "")
	if writerProfileDefault.Code != http.StatusOK {
		t.Fatalf("writer profile default status %d", writerProfileDefault.Code)
	}
	wpDefaultBody := writerProfileDefault.Body.String()
	for _, expected := range []string{writerMember.DisplayName, "高優先級指南", "發佈文章 1 篇"} {
		if !strings.Contains(wpDefaultBody, expected) {
			t.Fatalf("writer profile default missing %q", expected)
		}
	}
	for _, hidden := range []string{"這篇置頂很清楚！", "公開留言", "不該曝光的私人文章留言", writerMember.ID, writerMember.Issuer, "草稿秘密標題", "私人秘密標題"} {
		if hidden != "" && strings.Contains(wpDefaultBody, hidden) {
			t.Fatalf("writer profile default leaked or showed %q", hidden)
		}
	}
	// Direct ?tab=comments MUST NOT bypass the global/personal comment privacy default.
	writerTabBypass := request(site.s, "GET", "/people/"+writerMember.PublicKey+"?tab=comments", "")
	if writerTabBypass.Code != http.StatusOK || strings.Contains(writerTabBypass.Body.String(), "這篇置頂很清楚！") {
		t.Fatalf("?tab=comments bypassed default privacy: %d", writerTabBypass.Code)
	}

	sendJSON := func(session, method, path string, body any, withCSRF bool) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, site.s.cfg.PublicURL+path, bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", site.s.cfg.PublicURL)
		r.Header.Set("Idempotency-Key", store.ID())
		if withCSRF {
			r.Header.Set("X-CSRF-Token", "fixture-csrf")
		}
		switch session {
		case "":
		case "owner":
			r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: "synthetic-admin-session"})
		default:
			r.AddCookie(&http.Cookie{Name: "hoshiki-session", Value: session})
		}
		w := httptest.NewRecorder()
		site.s.ServeHTTP(w, r)
		return w
	}

	// 6b. Admin enables global show_profile_comments via API: writer STILL hides comments until opting in.
	if res := sendJSON("owner", http.MethodPut, "/api/v1/admin/reading-settings", map[string]any{"show_profile_comments": true}, true); res.Code != http.StatusOK {
		t.Fatalf("enable global show_profile_comments: %d %s", res.Code, res.Body.String())
	}
	writerGlobalOnPersonalOff := request(site.s, "GET", "/people/"+writerMember.PublicKey, "")
	if writerGlobalOnPersonalOff.Code != http.StatusOK || strings.Contains(writerGlobalOnPersonalOff.Body.String(), "這篇置頂很清楚！") {
		t.Fatalf("comments appeared before personal opt-in: %d", writerGlobalOnPersonalOff.Code)
	}

	// 6c. /api/v1/profile-preferences auth + CSRF + personal opt-in enables comments on /people/{writer}.
	if anon := request(site.s, "GET", "/api/v1/profile-preferences", ""); anon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous /api/v1/profile-preferences = %d, want 401", anon.Code)
	}
	if noCSRF := sendJSON("writer", http.MethodPut, "/api/v1/profile-preferences", map[string]any{"show_posts": true, "show_comments": true}, false); noCSRF.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF /api/v1/profile-preferences = %d, want 403", noCSRF.Code)
	}
	if putRes := sendJSON("writer", http.MethodPut, "/api/v1/profile-preferences", map[string]any{"show_posts": true, "show_comments": true}, true); putRes.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/profile-preferences: %d %s", putRes.Code, putRes.Body.String())
	}
	writerProfileRes := request(site.s, "GET", "/people/"+writerMember.PublicKey, "")
	if writerProfileRes.Code != http.StatusOK {
		t.Fatalf("writer profile opted-in status %d", writerProfileRes.Code)
	}
	wpBody := writerProfileRes.Body.String()
	for _, expected := range []string{writerMember.DisplayName, "高優先級指南", "這篇置頂很清楚！", "/posts/pinned-announcement#comment-" + pubComment.ID, "發佈文章 1 篇", "公開留言 1 則"} {
		if !strings.Contains(wpBody, expected) {
			t.Fatalf("writer profile opted-in missing %q", expected)
		}
	}
	for _, secret := range []string{writerMember.ID, writerMember.Issuer, "不該曝光的私人文章留言", "草稿秘密標題", "私人秘密標題"} {
		if secret != "" && strings.Contains(wpBody, secret) {
			t.Fatalf("writer profile leaked %q", secret)
		}
	}

	// 6d. Writer hides both posts and comments on their profile page.
	if hideRes := sendJSON("writer", http.MethodPut, "/api/v1/profile-preferences", map[string]any{"show_posts": false, "show_comments": false}, true); hideRes.Code != http.StatusOK {
		t.Fatalf("hide profile posts/comments: %d %s", hideRes.Code, hideRes.Body.String())
	}
	writerHiddenRes := request(site.s, "GET", "/people/"+writerMember.PublicKey, "")
	if writerHiddenRes.Code != http.StatusOK {
		t.Fatalf("writer hidden profile status %d", writerHiddenRes.Code)
	}
	whBody := writerHiddenRes.Body.String()
	if !strings.Contains(whBody, "這位成員已關閉在公開主頁顯示文章與留言動態") {
		t.Fatal("hidden profile missing privacy notice")
	}
	for _, hidden := range []string{"高優先級指南", "這篇置頂很清楚！", "發佈文章 1 篇", "公開留言 1 則"} {
		if strings.Contains(whBody, hidden) {
			t.Fatalf("hidden profile still exposed %q", hidden)
		}
	}

	// Also verify distinct OIDC subject never leaks on a member profile.
	mikaID, err := site.db.ResolveMember(ctx, "https://secret-issuer.example", "secret-oidc-sub-999", "Mika")
	if err != nil {
		t.Fatal(err)
	}
	mika, err := site.db.GetMember(ctx, mikaID)
	if err != nil {
		t.Fatal(err)
	}
	mikaRes := request(site.s, "GET", "/people/"+mika.PublicKey, "")
	if mikaRes.Code != http.StatusOK || !strings.Contains(mikaRes.Body.String(), "Mika") {
		t.Fatalf("mika profile: %d", mikaRes.Code)
	}
	for _, secret := range []string{mika.ID, "secret-issuer.example", "secret-oidc-sub-999"} {
		if strings.Contains(mikaRes.Body.String(), secret) {
			t.Fatalf("mika profile leaked %q", secret)
		}
	}

	ownerProfileRes := request(site.s, "GET", "/people/"+ownerMember.PublicKey+"/", "")
	if ownerProfileRes.Code != http.StatusOK {
		t.Fatalf("owner profile trailing slash status %d", ownerProfileRes.Code)
	}
	opBody := ownerProfileRes.Body.String()
	if !strings.Contains(opBody, "網站管理員") || !strings.Contains(opBody, "置頂公告") || !strings.Contains(opBody, "一般較新文章") {
		t.Fatal("owner profile missing role or posts")
	}
	if strings.Contains(opBody, "草稿秘密標題") || strings.Contains(opBody, "私人秘密標題") {
		t.Fatal("owner profile leaked draft or private entry")
	}
	if notFound := request(site.s, "GET", "/people/nonexistentpublickey123456", ""); notFound.Code != http.StatusNotFound {
		t.Fatalf("unknown profile status = %d, want 404", notFound.Code)
	}

	// 7. /api/v1/me exposes public_key.
	meRes := site.get("writer", "/api/v1/me")
	var meBody map[string]any
	if err := json.Unmarshal(meRes.Body.Bytes(), &meBody); err != nil {
		t.Fatal(err)
	}
	if meBody["public_key"] != writerMember.PublicKey {
		t.Fatalf("/api/v1/me public_key = %v, want %q", meBody["public_key"], writerMember.PublicKey)
	}

	// 8. Admin entries filtering by author, pinned, sort, and authors=1 list + permission enforcement.
	adminFiltered := site.get("owner", "/api/v1/admin/entries?kind=post&authors=1&author="+writerMember.ID+"&pinned=unpinned&sort=priority_desc")
	if adminFiltered.Code != http.StatusOK {
		t.Fatalf("admin filtered status %d: %s", adminFiltered.Code, adminFiltered.Body.String())
	}
	var adminPayload struct {
		Items   []store.Entry       `json:"items"`
		Authors []store.AdminAuthor `json:"authors"`
	}
	if err := json.Unmarshal(adminFiltered.Body.Bytes(), &adminPayload); err != nil {
		t.Fatal(err)
	}
	if len(adminPayload.Items) != 1 || adminPayload.Items[0].ID != highPrioPost.ID || adminPayload.Items[0].Priority != 80 {
		t.Fatalf("admin filtered items: %#v", adminPayload.Items)
	}
	if len(adminPayload.Authors) < 2 {
		t.Fatalf("admin authors missing: %#v", adminPayload.Authors)
	}
	if forbidden := site.get("writer", "/api/v1/admin/entries?kind=post&author="+ownerMember.ID); forbidden.Code != http.StatusForbidden {
		t.Fatalf("writer filtering owner entries = %d, want 403", forbidden.Code)
	}
	if badDup := site.get("owner", "/api/v1/admin/entries?kind=post&sort=newest&sort=oldest"); badDup.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate sort = %d, want 422", badDup.Code)
	}
	_ = normalNewer
}
