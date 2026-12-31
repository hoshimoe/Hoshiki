package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestAdminPublicPreviewSessionAndEntryPreview(t *testing.T) {
	site := newAdminSite(t)
	site.seedEntryMatrix(t)

	// /admin shell allows same-origin framing of preview iframe, but cannot itself be framed.
	adminRes := site.get("owner", "/admin")
	if adminRes.Code != http.StatusOK {
		t.Fatalf("GET /admin = %d", adminRes.Code)
	}
	if got := adminRes.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("/admin X-Frame-Options = %q, want DENY", got)
	}
	if csp := adminRes.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("/admin CSP = %q", csp)
	}
	adminHTML := adminRes.Body.String()
	for _, needle := range []string{
		`data-editor-focus-toggle`,
		`hk-icon--expand`,
		`data-status="scheduled"`,
		`data-published-date`,
		`data-published-time`,
		`id="preview-frame"`,
		`data-taxonomy-picker="tag"`,
		`name="future_publish_policy"`,
	} {
		if !strings.Contains(adminHTML, needle) {
			t.Errorf("/admin HTML missing %q", needle)
		}
	}

	// Create ephemeral unsaved preview session (without creating/publishing any DB entry).
	w := site.request("owner", http.MethodPost, "/api/v1/admin/preview/session", map[string]any{
		"kind":    "post",
		"title":   "未發佈真實公開預覽",
		"excerpt": "導語測試第一行\n導語第二行",
		"body":    "第一行\n第二行\n\n\n第三段",
		"format":  "markdown",
		"taxonomies": []map[string]any{
			{"kind": "category", "name": "筆記", "slug": "notes"},
			{"kind": "tag", "name": "Go", "slug": "go"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/admin/preview/session = %d %s", w.Code, w.Body.String())
	}
	var sess struct {
		ID       string `json:"id"`
		URL      string `json:"url"`
		EmbedURL string `json:"embed_url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sess); err != nil || sess.ID == "" || sess.URL == "" || sess.EmbedURL == "" {
		t.Fatalf("unexpected preview session response: %s", w.Body.String())
	}

	// Full public preview renders the real public theme template with ribbon + noindex + SAMEORIGIN.
	full := site.get("owner", sess.URL)
	if full.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", sess.URL, full.Code, full.Body.String())
	}
	if got := full.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("preview X-Frame-Options = %q, want SAMEORIGIN", got)
	}
	if csp := full.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Fatalf("preview CSP = %q", csp)
	}
	fullBody := full.Body.String()
	for _, needle := range []string{
		`name="robots" content="noindex,nofollow"`,
		`preview-ribbon`,
		`reading-title`,
		`未發佈真實公開預覽`,
		`reading-lede`,
		`第一行<br/>`,
		`prose-blank`,
		`/themes/`,
		`site-header`,
	} {
		if !strings.Contains(fullBody, needle) {
			t.Errorf("full preview HTML missing %q", needle)
		}
	}

	// Embed preview omits site-header and preview-ribbon while keeping real theme & article layout.
	embed := site.get("owner", sess.EmbedURL)
	if embed.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", sess.EmbedURL, embed.Code)
	}
	embedBody := embed.Body.String()
	if !strings.Contains(embedBody, "is-preview-embed") || !strings.Contains(embedBody, "reading-title") || !strings.Contains(embedBody, "/themes/") {
		t.Fatalf("embed preview missing expected theme/article markup")
	}
	if strings.Contains(embedBody, `class="site-header"`) || strings.Contains(embedBody, `class="preview-ribbon"`) {
		t.Fatalf("embed preview should omit site-header and preview-ribbon")
	}

	// Cross-user isolation: another member cannot view owner's preview token.
	other := site.get("writer", sess.URL)
	if other.Code != http.StatusNotFound {
		t.Fatalf("writer GET owner preview token = %d, want 404", other.Code)
	}

	// Draft entry preview by ID works for owner, and writer cannot view owner's draft.
	draft, err := site.db.CreateEntry(context.Background(), site.members["owner"], store.EntryInput{
		Kind:       "post",
		Slug:       "owner-secret-draft",
		Title:      "Owner Secret Draft",
		Body:       "Draft body line 1\nline 2",
		Visibility: "public",
	}, "create-preview-draft-01")
	if err != nil {
		t.Fatal(err)
	}
	entryPrev := site.get("owner", "/admin/preview/entry/"+draft.ID)
	if entryPrev.Code != http.StatusOK || !strings.Contains(entryPrev.Body.String(), "Owner Secret Draft") {
		t.Fatalf("owner preview entry = %d", entryPrev.Code)
	}
	deniedPrev := site.get("writer", "/admin/preview/entry/"+draft.ID)
	if deniedPrev.Code != http.StatusForbidden {
		t.Fatalf("writer preview owner draft = %d, want 403", deniedPrev.Code)
	}
}

func TestAdminTaxonomiesReturnsCategoriesAndTagsWithScoping(t *testing.T) {
	site := newAdminSite(t)
	ctx := context.Background()

	// Create one published post with public tag, and one draft post with draft-only tag.
	pub, err := site.db.CreateEntry(ctx, site.members["owner"], store.EntryInput{
		Kind:       "post",
		Slug:       "tagged-pub",
		Title:      "Tagged Pub",
		Body:       "body",
		Visibility: "public",
		Taxonomies: []store.Taxonomy{
			{Kind: "category", Name: "Tech", Slug: "tech"},
			{Kind: "tag", Name: "Golang", Slug: "golang"},
		},
	}, "tax-pub-create")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := site.db.PublishEntry(ctx, site.members["owner"], pub.ID, pub.Revision, "tax-pub-publish"); err != nil {
		t.Fatal(err)
	}
	if _, err := site.db.CreateEntry(ctx, site.members["owner"], store.EntryInput{
		Kind:       "post",
		Slug:       "tagged-draft",
		Title:      "Tagged Draft",
		Body:       "body",
		Visibility: "public",
		Taxonomies: []store.Taxonomy{
			{Kind: "tag", Name: "DraftOnlyTag", Slug: "draft-only-tag"},
		},
	}, "tax-draft-create"); err != nil {
		t.Fatal(err)
	}

	ownerRes := site.get("owner", "/api/v1/admin/taxonomies")
	if ownerRes.Code != http.StatusOK {
		t.Fatalf("owner GET /api/v1/admin/taxonomies = %d %s", ownerRes.Code, ownerRes.Body.String())
	}
	var ownerPayload struct {
		Categories []store.Taxonomy `json:"categories"`
		Tags       []store.Taxonomy `json:"tags"`
	}
	if err := json.Unmarshal(ownerRes.Body.Bytes(), &ownerPayload); err != nil {
		t.Fatal(err)
	}
	if len(ownerPayload.Categories) != 1 || ownerPayload.Categories[0].Name != "Tech" {
		t.Fatalf("unexpected categories: %+v", ownerPayload.Categories)
	}
	if len(ownerPayload.Tags) != 2 {
		t.Fatalf("owner should see both public and draft tags, got %+v", ownerPayload.Tags)
	}

	// Non-admin writer without entries.edit_all sees categories + published tags only (no private draft tag leak).
	writerRes := site.get("writer", "/api/v1/admin/taxonomies")
	if writerRes.Code != http.StatusOK {
		t.Fatalf("writer GET /api/v1/admin/taxonomies = %d %s", writerRes.Code, writerRes.Body.String())
	}
	var writerPayload struct {
		Categories []store.Taxonomy `json:"categories"`
		Tags       []store.Taxonomy `json:"tags"`
	}
	if err := json.Unmarshal(writerRes.Body.Bytes(), &writerPayload); err != nil {
		t.Fatal(err)
	}
	if len(writerPayload.Tags) != 1 || writerPayload.Tags[0].Name != "Golang" {
		t.Fatalf("writer should only see public tags, got %+v", writerPayload.Tags)
	}
}

func TestFuturePublishPolicyAndScheduledPublishingWorkflow(t *testing.T) {
	site := newAdminSite(t)
	ctx := context.Background()

	// Grant writer entries.publish (without entries.edit_all) to test admins_only policy.
	policy, err := site.db.AccessPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range policy.Roles {
		if policy.Roles[i].ID == "writer" {
			policy.Roles[i].Permissions = append(policy.Roles[i].Permissions, store.PermissionEntriesPublish)
		}
	}
	if _, err := site.db.SetAccessPolicy(ctx, site.members["owner"], policy.Revision, policy.Roles, policy.DefaultRoleIDs, "grant-writer-publish", true); err != nil {
		t.Fatal(err)
	}

	future := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)

	// 1. Default policy ("allow"): writer CAN immediately publish a future-dated post.
	w1 := site.request("writer", http.MethodPost, "/api/v1/admin/entries", map[string]any{
		"kind":         "post",
		"slug":         "writer-future-allowed",
		"title":        "Writer Future Allowed",
		"body":         "hello",
		"visibility":   "public",
		"published_at": future.Format(time.RFC3339),
	})
	if w1.Code != http.StatusOK {
		t.Fatalf("create future post = %d %s", w1.Code, w1.Body.String())
	}
	var e1 store.Entry
	_ = json.Unmarshal(w1.Body.Bytes(), &e1)
	pub1 := site.request("writer", http.MethodPost, "/api/v1/admin/entries/"+e1.ID+"/publish", map[string]any{"revision": e1.Revision})
	if pub1.Code != http.StatusOK {
		t.Fatalf("default allow policy should allow future publish, got %d %s", pub1.Code, pub1.Body.String())
	}

	// 2. Switch policy to "admins_only": writer is blocked on immediate future publish, owner still allowed.
	setPol := site.request("owner", http.MethodPut, "/api/v1/admin/reading-settings", map[string]any{
		"future_publish_policy": "admins_only",
	})
	if setPol.Code != http.StatusOK {
		t.Fatalf("PUT reading-settings = %d %s", setPol.Code, setPol.Body.String())
	}

	w2 := site.request("writer", http.MethodPost, "/api/v1/admin/entries", map[string]any{
		"kind":         "post",
		"slug":         "writer-future-blocked",
		"title":        "Writer Future Blocked",
		"body":         "hello",
		"visibility":   "public",
		"published_at": future.Format(time.RFC3339),
	})
	var e2 store.Entry
	_ = json.Unmarshal(w2.Body.Bytes(), &e2)
	pub2 := site.request("writer", http.MethodPost, "/api/v1/admin/entries/"+e2.ID+"/publish", map[string]any{"revision": e2.Revision})
	if pub2.Code != http.StatusUnprocessableEntity || adminErrorCode(t, pub2) != "hoshiki.future_publish_forbidden" {
		t.Fatalf("admins_only should block writer future publish, got %d %s", pub2.Code, pub2.Body.String())
	}

	// Writer CAN still schedule that future post for automatic publication!
	sched2 := site.request("writer", http.MethodPost, "/api/v1/admin/entries/"+e2.ID+"/schedule", map[string]any{"revision": e2.Revision})
	if sched2.Code != http.StatusOK {
		t.Fatalf("writer schedule future post = %d %s", sched2.Code, sched2.Body.String())
	}
	var e2Sched store.Entry
	_ = json.Unmarshal(sched2.Body.Bytes(), &e2Sched)
	if e2Sched.Status != "scheduled" {
		t.Fatalf("status = %q, want scheduled", e2Sched.Status)
	}
	// Withdraw cancels schedule back to draft.
	unsched2 := site.request("writer", http.MethodPost, "/api/v1/admin/entries/"+e2.ID+"/withdraw", map[string]any{"revision": e2Sched.Revision})
	if unsched2.Code != http.StatusOK {
		t.Fatalf("withdraw scheduled = %d %s", unsched2.Code, unsched2.Body.String())
	}
	var e2Draft store.Entry
	_ = json.Unmarshal(unsched2.Body.Bytes(), &e2Draft)
	if e2Draft.Status != "draft" {
		t.Fatalf("after withdraw status = %q, want draft", e2Draft.Status)
	}

	// Owner can still immediately publish future-dated post under admins_only.
	w3 := site.request("owner", http.MethodPost, "/api/v1/admin/entries", map[string]any{
		"kind":         "post",
		"slug":         "owner-future-ok",
		"title":        "Owner Future OK",
		"body":         "hello",
		"visibility":   "public",
		"published_at": future.Format(time.RFC3339),
	})
	var e3 store.Entry
	_ = json.Unmarshal(w3.Body.Bytes(), &e3)
	pub3 := site.request("owner", http.MethodPost, "/api/v1/admin/entries/"+e3.ID+"/publish", map[string]any{"revision": e3.Revision})
	if pub3.Code != http.StatusOK {
		t.Fatalf("admins_only should allow owner future publish, got %d %s", pub3.Code, pub3.Body.String())
	}

	// 3. Switch policy to "disallow": even owner cannot immediately publish future-dated post.
	setPolDis := site.request("owner", http.MethodPut, "/api/v1/admin/reading-settings", map[string]any{
		"future_publish_policy": "disallow",
	})
	if setPolDis.Code != http.StatusOK {
		t.Fatalf("PUT disallow = %d %s", setPolDis.Code, setPolDis.Body.String())
	}
	w4 := site.request("owner", http.MethodPost, "/api/v1/admin/entries", map[string]any{
		"kind":         "post",
		"slug":         "owner-future-disallowed",
		"title":        "Owner Future Disallowed",
		"body":         "hello",
		"visibility":   "public",
		"published_at": future.Format(time.RFC3339),
	})
	var e4 store.Entry
	_ = json.Unmarshal(w4.Body.Bytes(), &e4)
	pub4 := site.request("owner", http.MethodPost, "/api/v1/admin/entries/"+e4.ID+"/publish", map[string]any{"revision": e4.Revision})
	if pub4.Code != http.StatusUnprocessableEntity || adminErrorCode(t, pub4) != "hoshiki.future_publish_forbidden" {
		t.Fatalf("disallow should block owner future publish, got %d %s", pub4.Code, pub4.Body.String())
	}

	// 4. End-to-end scheduled publication via Server.PublishDueScheduledEntries.
	soon := time.Now().UTC().Add(150 * time.Millisecond)
	w5 := site.request("owner", http.MethodPost, "/api/v1/admin/entries", map[string]any{
		"kind":         "post",
		"slug":         "auto-publish-soon",
		"title":        "Auto Publish Soon",
		"body":         "Scheduled content",
		"visibility":   "public",
		"published_at": soon.Format(time.RFC3339Nano),
	})
	var e5 store.Entry
	_ = json.Unmarshal(w5.Body.Bytes(), &e5)
	sched5 := site.request("owner", http.MethodPost, "/api/v1/admin/entries/"+e5.ID+"/schedule", map[string]any{"revision": e5.Revision})
	if sched5.Code != http.StatusOK {
		t.Fatalf("schedule soon = %d %s", sched5.Code, sched5.Body.String())
	}
	time.Sleep(250 * time.Millisecond)
	count, err := site.s.PublishDueScheduledEntries(ctx)
	if err != nil || count != 1 {
		t.Fatalf("PublishDueScheduledEntries = (%d, %v), want (1, nil)", count, err)
	}
	live := site.get("", "/posts/auto-publish-soon")
	if live.Code != http.StatusOK || !strings.Contains(live.Body.String(), "Auto Publish Soon") {
		t.Fatalf("GET /posts/auto-publish-soon after scheduled publish = %d", live.Code)
	}
}
