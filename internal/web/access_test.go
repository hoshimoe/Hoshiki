package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestRoleAuthorizationAcrossFrontendAndBackend(t *testing.T) {
	s, db, cfg := fixture(t)
	owner, _ := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	writer, _ := db.ResolveMember(t.Context(), "test", "writer", "Writer")
	moderator, _ := db.ResolveMember(t.Context(), "test", "moderator", "Moderator")
	replier, _ := db.ResolveMember(t.Context(), "test", "replier", "Replier")
	guard, _ := db.ResolveMember(t.Context(), "test", "guard", "Guard")
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "owner"}}
	policy := store.DefaultAccessPolicy()
	policy.Roles = append(policy.Roles, store.AccessRole{ID: "writer", Name: "Writer", Permissions: []string{"entries.create", "entries.edit_own", "entries.publish"}}, store.AccessRole{ID: "replier", Name: "Replier", Permissions: []string{"comments.reply"}})
	policy.Roles = append(policy.Roles, store.AccessRole{ID: "guard", Name: "Guard", Permissions: []string{"admin.access", "members.restrict"}})
	if _, err := db.SetAccessPolicy(t.Context(), owner, policy.Revision, policy.Roles, policy.DefaultRoleIDs, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	for member, role := range map[string]string{writer: "writer", moderator: "moderator", replier: "replier", guard: "guard"} {
		if _, err := db.SetMemberRoles(t.Context(), owner, member, 0, []string{role}, store.ID(), true); err != nil {
			t.Fatal(err)
		}
	}
	service := &testIdentityService{}
	s.auth = service
	login := func(member, subject string) {
		service.Identity = &auth.Identity{MemberID: member, Issuer: "test", Subject: subject, CSRFToken: "test-csrf", IsAdmin: true}
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost:26820"+path, strings.NewReader(body))
		r.Header.Set("X-CSRF-Token", "test-csrf")
		r.Header.Set("Idempotency-Key", store.ID())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	login(writer, "writer")
	if w := call("GET", "/admin", ""); w.Code != 403 {
		t.Fatal("writer entered backend", w.Code)
	}
	if w := call("GET", "/write", ""); w.Code != 200 {
		t.Fatal("writer frontend unavailable", w.Code)
	}
	w := call("POST", "/api/v1/entries", `{"kind":"post","slug":"writer-post","title":"Writer post","body":"body","format":"markdown","visibility":"public","allow_comments":true}`)
	if w.Code != 200 {
		t.Fatal("writer create", w.Code, w.Body.String())
	}
	var e store.Entry
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	w = call("POST", "/api/v1/entries/"+e.ID+"/publish", `{"revision":1}`)
	if w.Code != 200 {
		t.Fatal("writer publish", w.Code, w.Body.String())
	}
	other, err := db.CreateEntry(t.Context(), owner, store.EntryInput{Slug: "owner-draft", Title: "Secret draft", Body: "private", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if w := call("GET", "/api/v1/entries/"+other.ID, ""); w.Code != 403 {
		t.Fatal("other draft exposed", w.Code, w.Body.String())
	}
	if w := call("GET", "/api/v1/entries", ""); strings.Contains(w.Body.String(), other.ID) {
		t.Fatal("other draft listed")
	}
	mediaID := store.ID()
	data := []byte("private-media-fixture")
	if err := os.WriteFile(filepath.Join(cfg.MediaDir, mediaID), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.AddMedia(t.Context(), owner, store.Media{ID: mediaID, StorageKey: mediaID, Name: "private.txt", MIME: "text/plain", Size: int64(len(data)), Checksum: checksum(data), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	privateEntry, err := db.CreateEntry(t.Context(), writer, store.EntryInput{Slug: "private-media", Title: "Private media", Body: "[file](/media/" + mediaID + "/private.txt)", MediaIDs: []string{mediaID}, Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/v1/entries/"+privateEntry.ID+"/publish", `{"revision":1}`); w.Code != 403 {
		t.Fatal("writer exposed private media", w.Code, w.Body.String())
	}
	// A historical public revision can outlive a newer working draft. Restore
	// must authorize the revision that actually becomes public.
	privateEntry, err = db.PublishEntry(t.Context(), owner, privateEntry.ID, privateEntry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	privateEntry, err = db.SaveEntry(t.Context(), writer, privateEntry.ID, privateEntry.Revision, store.EntryInput{Slug: "private-media", Title: "Clean working draft", Body: "no media here", Visibility: "public"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	privateEntry, err = db.SetEntryState(t.Context(), writer, privateEntry.ID, privateEntry.Revision, "trash", store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/v1/entries/"+privateEntry.ID+"/restore", `{"revision":`+strconv.FormatInt(privateEntry.Revision, 10)+`}`); w.Code != 403 {
		t.Fatal("restore exposed historical private media", w.Code, w.Body.String())
	}
	login(moderator, "moderator")
	if w := call("GET", "/admin", ""); w.Code != 200 || strings.Contains(w.Body.String(), `class="site-header"`) || strings.Contains(w.Body.String(), `class="site-footer"`) {
		t.Fatal("backend shell", w.Code)
	}
	for _, path := range []string{"/api/v1/admin/entries", "/api/v1/admin/security-policy", "/api/v1/admin/roles"} {
		if w := call("GET", path, ""); w.Code != 403 {
			t.Fatal("moderator elevated", path, w.Code)
		}
	}
	if w := call("GET", "/api/v1/admin/comments", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/v1/emotes/upload", ""); w.Code != 403 {
		t.Fatal("moderator uploaded stickers", w.Code)
	}
	if w := call("PUT", "/api/v1/admin/members/"+owner+"/restriction", `{"reason":"no","hours":24}`); w.Code != 403 {
		t.Fatal("moderator banned owner", w.Code)
	}
	parent, err := db.AddComment(t.Context(), owner, store.CommentInput{EntryID: e.ID, Body: "Parent"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	login(replier, "replier")
	if w := call("POST", "/api/v1/entries/"+e.ID+"/comments", `{"body":"Root"}`); w.Code != 403 {
		t.Fatal("reply-only root comment", w.Code)
	}
	if w := call("POST", "/api/v1/entries/"+e.ID+"/comments", `{"body":"Reply","parent_id":"`+parent.ID+`"}`); w.Code != 201 {
		t.Fatal("reply-only reply", w.Code, w.Body.String())
	}
	login(guard, "guard")
	if w := call("PUT", "/api/v1/admin/members/"+replier+"/restriction", `{"reason":"test","hide_comments":true}`); w.Code != 403 {
		t.Fatal("ban permission hid comments", w.Code, w.Body.String())
	}
	if w := call("PUT", "/api/v1/admin/members/"+replier+"/restriction", `{"reason":"test"}`); w.Code != 200 {
		t.Fatal("guard could not ban", w.Code, w.Body.String())
	}
	if err := db.RestrictMember(t.Context(), "legacy", owner, "old restriction", time.Time{}); err != nil {
		t.Fatal(err)
	}
	login(owner, "owner")
	for _, request := range []struct{ method, path string }{{"PUT", "/api/v1/entries/roles"}, {"DELETE", "/api/v1/comments/restriction"}} {
		if w := call(request.method, request.path, `{}`); w.Code != 403 {
			t.Fatal("owner recovery matched ordinary route", request.path, w.Code)
		}
	}
	if w := call("DELETE", "/api/v1/admin/members/"+owner+"/restriction", ""); w.Code != 200 {
		t.Fatal("owner recovery blocked", w.Code, w.Body.String())
	}
	for _, body := range []string{`{"revision":1}`, `{"revision":1,"role_ids":null}`} {
		if w := call("PUT", "/api/v1/admin/members/"+writer+"/roles", body); w.Code != 422 {
			t.Fatal("missing role list cleared membership", w.Code, w.Body.String())
		}
	}
	access, err := db.MemberAccess(t.Context(), writer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetMemberRoles(t.Context(), owner, writer, access.Revision, []string{"none"}, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	login(writer, "writer")
	if w := call("POST", "/api/v1/entries", `{}`); w.Code != 403 {
		t.Fatal("revoked permission retained", w.Code)
	}
}

func TestAdminMemberDeletionAndMetadata(t *testing.T) {
	s, db, _ := fixture(t)
	owner, _ := db.ResolveMember(t.Context(), "https://id.example", "sub-owner", "Hoshi")
	oldDup, _ := db.ResolveMember(t.Context(), "https://id.example", "sub-old", "Hoshi")
	s.cfg.Admins = []config.Admin{{Issuer: "https://id.example", Subject: "sub-owner"}}
	if err := db.SyncVerifiedEmail(t.Context(), owner, "hoshi@example.test"); err != nil {
		t.Fatal(err)
	}
	if err := db.SyncVerifiedEmail(t.Context(), oldDup, "old@example.test"); err != nil {
		t.Fatal(err)
	}
	entry, err := db.CreateEntry(t.Context(), oldDup, store.EntryInput{Kind: "post", Slug: "dup-post", Title: "Old Hoshi Post", Body: "body", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(t.Context(), oldDup, entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	service := &testIdentityService{Identity: &auth.Identity{MemberID: owner, Issuer: "https://id.example", Subject: "sub-owner", CSRFToken: "test-csrf", IsAdmin: true}}
	s.auth = service
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost:26820"+path, strings.NewReader(body))
		r.Header.Set("X-CSRF-Token", "test-csrf")
		r.Header.Set("Idempotency-Key", store.ID())
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	// Rich listing includes email, subject and search by email.
	w := call("GET", "/api/v1/admin/members?q=old@example.test", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"old@example.test"`) || !strings.Contains(w.Body.String(), `"subject":"sub-old"`) || !strings.Contains(w.Body.String(), `"post_count":1`) {
		t.Fatalf("unexpected member metadata listing: %d %s", w.Code, w.Body.String())
	}
	// Cannot delete self / deployment owner.
	if w := call("DELETE", "/api/v1/admin/members/"+owner, ""); w.Code != 409 {
		t.Fatalf("owner self delete should fail: %d %s", w.Code, w.Body.String())
	}
	// Delete old duplicate and transfer its entry to active owner.
	if w := call("DELETE", "/api/v1/admin/members/"+oldDup, `{"transfer_to":"`+owner+`"}`); w.Code != 200 {
		t.Fatalf("delete member failed: %d %s", w.Code, w.Body.String())
	}
	if _, err := db.GetMember(t.Context(), oldDup); err != store.ErrNotFound {
		t.Fatalf("deleted member still exists: %v", err)
	}
	updated, err := db.Entry(t.Context(), entry.ID, false)
	if err != nil || updated.AuthorID != owner || updated.AuthorName != "Hoshi" {
		t.Fatalf("entry not transferred: %+v err=%v", updated, err)
	}
}
