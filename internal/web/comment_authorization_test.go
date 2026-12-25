package web

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type commentAuthorizationSite struct {
	t       *testing.T
	s       *Server
	db      *store.Store
	service *testIdentityService
	members map[string]string
	entry   store.Entry
}

// newCommentAuthorizationSite prepares one published entry and four accounts:
// the configured owner, a moderator, and two ordinary members.
func newCommentAuthorizationSite(t *testing.T) *commentAuthorizationSite {
	t.Helper()
	s, db, _ := fixture(t)
	site := &commentAuthorizationSite{t: t, s: s, db: db, service: &testIdentityService{}, members: map[string]string{}}
	s.auth = site.service
	for _, subject := range []string{"owner", "moderator", "author", "bystander"} {
		member, err := db.ResolveMember(t.Context(), "test", subject, subject)
		if err != nil {
			t.Fatal(err)
		}
		site.members[subject] = member
	}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "owner"}}
	for subject, role := range map[string]string{"moderator": "moderator", "author": "member", "bystander": "member"} {
		if _, err := db.SetMemberRoles(t.Context(), site.members["owner"], site.members[subject], 0, []string{role}, store.ID(), true); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := db.CreateEntry(t.Context(), site.members["owner"], store.EntryInput{Kind: "post", Slug: "moderated", Title: "Moderated", Body: "body", Format: "markdown", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if site.entry, err = db.PublishEntry(t.Context(), site.members["owner"], entry.ID, entry.Revision, store.ID()); err != nil {
		t.Fatal(err)
	}
	return site
}

func (site *commentAuthorizationSite) as(subject string) {
	if subject == "" {
		site.service.Identity = nil
		return
	}
	site.service.Identity = &auth.Identity{MemberID: site.members[subject], Issuer: "test", Subject: subject, DisplayName: subject, CSRFToken: "test-csrf"}
}

// call sends a request as the current account; csrf false omits the token so
// the request looks like a cross-site form or a script without the session's
// token.
func (site *commentAuthorizationSite) call(method, path, body string, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:26820"+path, strings.NewReader(body))
	if csrf {
		r.Header.Set("X-CSRF-Token", "test-csrf")
	}
	r.Header.Set("Idempotency-Key", store.ID())
	w := httptest.NewRecorder()
	site.s.ServeHTTP(w, r)
	return w
}

func (site *commentAuthorizationSite) comment(subject, body string) store.Comment {
	site.t.Helper()
	comment, err := site.db.AddComment(site.t.Context(), site.members[subject], store.CommentInput{EntryID: site.entry.ID, Body: body, AuthorName: subject}, store.ID())
	if err != nil {
		site.t.Fatal(err)
	}
	return comment
}

func (site *commentAuthorizationSite) publicComments() string {
	site.t.Helper()
	identity := site.service.Identity
	site.service.Identity = nil
	defer func() { site.service.Identity = identity }()
	w := site.call("GET", "/api/v1/entries/"+site.entry.ID+"/comments", "", false)
	if w.Code != 200 {
		site.t.Fatal("public comments unavailable", w.Code, w.Body.String())
	}
	return w.Body.String()
}

// Withdrawing a comment is limited to its author unless the account moderates
// comments, and always needs the session's CSRF token.
func TestCommentWithdrawalAuthorization(t *testing.T) {
	site := newCommentAuthorizationSite(t)
	mine := site.comment("author", "author-owned-comment")
	theirs := site.comment("bystander", "bystander-owned-comment")
	withdraw := func(comment store.Comment) string {
		return `{"revision":` + strconv.FormatInt(comment.Revision, 10) + `}`
	}

	site.as("")
	if w := site.call("DELETE", "/api/v1/comments/"+mine.ID, withdraw(mine), true); w.Code != 401 {
		t.Fatal("anonymous withdrawal", w.Code)
	}
	site.as("bystander")
	if w := site.call("DELETE", "/api/v1/comments/"+mine.ID, withdraw(mine), true); w.Code != 403 {
		t.Fatal("member withdrew another member's comment", w.Code, w.Body.String())
	}
	site.as("author")
	if w := site.call("DELETE", "/api/v1/comments/"+mine.ID, withdraw(mine), false); w.Code != 403 {
		t.Fatal("withdrawal without the CSRF token", w.Code)
	}
	if !strings.Contains(site.publicComments(), "author-owned-comment") {
		t.Fatal("refused withdrawals changed the comment")
	}
	w := site.call("DELETE", "/api/v1/comments/"+mine.ID, withdraw(mine), true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"deleted":true`) || strings.Contains(w.Body.String(), "author-owned-comment") || strings.Contains(w.Body.String(), site.members["author"]) {
		t.Fatal("author could not permanently withdraw, or response leaked body/member", w.Code, w.Body.String())
	}
	if _, err := site.db.Comment(t.Context(), mine.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("withdrawn comment still exists in DB", err)
	}
	if public := site.publicComments(); strings.Contains(public, "author-owned-comment") || !strings.Contains(public, "bystander-owned-comment") {
		t.Fatal("withdrawn comment still public, or the wrong comment withdrawn")
	}
	site.as("moderator")
	if w := site.call("DELETE", "/api/v1/comments/"+theirs.ID, withdraw(theirs), true); w.Code != 200 || !strings.Contains(w.Body.String(), `"deleted":true`) {
		t.Fatal("moderator could not permanently remove a comment", w.Code, w.Body.String())
	}
	if _, err := site.db.Comment(t.Context(), theirs.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("moderator-deleted comment still exists in DB", err)
	}
	if strings.Contains(site.publicComments(), "bystander-owned-comment") {
		t.Fatal("removed comment still public")
	}
	// Bulk moderation with state="deleted" permanently purges rows too.
	extra := site.comment("author", "bulk-purge-target")
	if w := site.call("POST", "/api/v1/admin/comments", `{"ids":["`+extra.ID+`"],"state":"deleted"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatal("bulk purge failed", w.Code, w.Body.String())
	}
	if _, err := site.db.Comment(t.Context(), extra.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("bulk-purged comment still exists in DB", err)
	}
}

// Bulk moderation is a management action: it needs the backend, the
// comments.moderate permission and the CSRF token.
func TestCommentModerationAuthorization(t *testing.T) {
	site := newCommentAuthorizationSite(t)
	target := site.comment("author", "moderation-target")
	body := `{"ids":["` + target.ID + `"],"state":"hidden"}`

	site.as("")
	if w := site.call("POST", "/api/v1/admin/comments", body, true); w.Code != 401 {
		t.Fatal("anonymous moderation", w.Code)
	}
	site.as("bystander")
	if w := site.call("POST", "/api/v1/admin/comments", body, true); w.Code != 403 {
		t.Fatal("member without backend access moderated", w.Code)
	}
	site.as("moderator")
	if w := site.call("POST", "/api/v1/admin/comments", body, false); w.Code != 403 {
		t.Fatal("moderation without the CSRF token", w.Code)
	}
	if !strings.Contains(site.publicComments(), "moderation-target") {
		t.Fatal("refused moderation changed the comment")
	}
	w := site.call("POST", "/api/v1/admin/comments", `{"ids":["`+target.ID+`"],"state":"not-a-state"}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(site.publicComments(), "moderation-target") {
		t.Fatal("unknown moderation state applied", w.Code, w.Body.String())
	}
	for _, invalid := range []string{`{"ids":[],"state":"hidden"}`, `{"ids":"` + target.ID + `","state":"hidden"}`, `{"ids":["` + target.ID + `"],"state":"hidden","extra":1}`} {
		if w := site.call("POST", "/api/v1/admin/comments", invalid, true); w.Code != 422 {
			t.Fatal("malformed moderation request accepted", invalid, w.Code, w.Body.String())
		}
	}
	w = site.call("POST", "/api/v1/admin/comments", body, true)
	var result struct {
		Results []store.ActionResult `json:"results"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 1 || !result.Results[0].OK {
		t.Fatal("moderator could not hide a comment", w.Code, w.Body.String())
	}
	if strings.Contains(site.publicComments(), "moderation-target") {
		t.Fatal("hidden comment still public")
	}
	listed := site.call("GET", "/api/v1/admin/comments?status=hidden", "", false)
	if listed.Code != 200 || !strings.Contains(listed.Body.String(), "moderation-target") {
		t.Fatal("moderator cannot review hidden comments", listed.Code)
	}
	site.as("bystander")
	if w := site.call("GET", "/api/v1/admin/comments?status=hidden", "", false); w.Code != 403 || strings.Contains(w.Body.String(), "moderation-target") {
		t.Fatal("hidden comment exposed to a member", w.Code)
	}
}

// The comment and security policies are site settings: a moderator may enforce
// them on comments but cannot change them.
func TestCommentPolicySettingsAuthorization(t *testing.T) {
	site := newCommentAuthorizationSite(t)
	for _, path := range []string{"/api/v1/admin/comment-policy", "/api/v1/admin/security-policy"} {
		site.as("")
		if w := site.call("GET", path, "", false); w.Code != 401 {
			t.Fatal("anonymous policy read", path, w.Code)
		}
		site.as("moderator")
		if w := site.call("GET", path, "", false); w.Code != 403 {
			t.Fatal("moderator read site settings", path, w.Code)
		}
		if w := site.call("PUT", path, `{"paused":true}`, true); w.Code != 403 {
			t.Fatal("moderator changed site settings", path, w.Code)
		}
		site.as("owner")
		if w := site.call("GET", path, "", false); w.Code != 200 {
			t.Fatal("owner cannot read settings", path, w.Code, w.Body.String())
		}
	}

	site.as("owner")
	if w := site.call("PUT", "/api/v1/admin/comment-policy", `{"paused":true,"moderated":false,"allow_links":false}`, false); w.Code != 403 {
		t.Fatal("comment policy changed without the CSRF token", w.Code)
	}
	if w := site.call("PUT", "/api/v1/admin/comment-policy", `{"paused":true,"moderated":true,"allow_links":false}`, true); w.Code != 200 {
		t.Fatal("owner cannot pause comments", w.Code, w.Body.String())
	}
	if w := site.call("GET", "/api/v1/admin/comment-policy", "", false); !strings.Contains(w.Body.String(), `"paused":true`) || !strings.Contains(w.Body.String(), `"moderated":true`) {
		t.Fatal("comment policy not stored", w.Body.String())
	}
	site.as("author")
	if w := site.call("POST", "/api/v1/entries/"+site.entry.ID+"/comments", `{"body":"while paused"}`, true); w.Code != 403 {
		t.Fatal("comment accepted while comments are paused", w.Code, w.Body.String())
	}

	site.as("owner")
	for _, invalid := range []string{`{}`, `{"comment_daily_limit":0}`, `{"comment_min_interval_seconds":3601}`, `{"unknown":true}`, `{"comment_window_limit":"10"}`} {
		if w := site.call("PUT", "/api/v1/admin/security-policy", invalid, true); w.Code != 422 {
			t.Fatal("invalid security policy accepted", invalid, w.Code, w.Body.String())
		}
	}
	if w := site.call("PUT", "/api/v1/admin/security-policy", `{"global_comments_enabled":false}`, false); w.Code != 403 {
		t.Fatal("security policy changed without the CSRF token", w.Code)
	}
	w := site.call("PUT", "/api/v1/admin/security-policy", `{"global_comments_enabled":false,"comments_paused":false}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"global_comments_enabled":false`) {
		t.Fatal("owner cannot close comments site-wide", w.Code, w.Body.String())
	}
	site.as("")
	if w := site.call("GET", "/api/v1/entries/"+site.entry.ID+"/comments", "", false); w.Code != 403 {
		t.Fatal("comments readable after closing them site-wide", w.Code)
	}
	site.as("author")
	if w := site.call("POST", "/api/v1/entries/"+site.entry.ID+"/comments", `{"body":"while closed"}`, true); w.Code != 403 {
		t.Fatal("comment accepted while comments are closed site-wide", w.Code)
	}
}
