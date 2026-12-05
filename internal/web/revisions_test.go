package web

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestRevisionHistoryAPIPagingDetailAndLegacy(t *testing.T) {
	s, db := adminUploadFixture(t)
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Slug: "history", Title: "Oldest", Body: "old body"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	oldest := e.WorkingRevisionID
	for n := 1; n < 23; n++ {
		e, err = db.SaveEntry(t.Context(), "owner", e.ID, e.Revision, store.EntryInput{Slug: "history", Title: fmt.Sprintf("Title %02d", n), Body: "private historical body"}, store.ID())
		if err != nil {
			t.Fatal(err)
		}
	}
	base := "/api/v1/admin/entries/" + e.ID
	response := adminJSONRequest(t, s, "GET", base+"?revision_history=paged", nil)
	var detail struct {
		Entry     store.Entry             `json:"entry"`
		Revisions []store.RevisionSummary `json:"revisions"`
		History   revisionHistory         `json:"revision_history"`
	}
	if err = json.Unmarshal(response.Body.Bytes(), &detail); err != nil || response.Code != 200 || len(detail.Revisions) != 20 || detail.History.Total != 23 || !detail.History.Complete {
		t.Fatal("initial history", response.Code, response.Body.String(), err)
	}
	if strings.Count(response.Body.String(), "private historical body") != 1 || strings.Contains(response.Body.String(), `"input"`) {
		t.Fatal("history list loaded historical bodies", response.Body.String())
	}
	for _, prefix := range []string{"/api/v1/admin/entries/", "/api/v1/entries/"} {
		path := prefix + e.ID + "/revisions"
		response = adminJSONRequest(t, s, "GET", path+"?page=2&limit=20", nil)
		var history revisionHistory
		if err = json.Unmarshal(response.Body.Bytes(), &history); err != nil || response.Code != 200 || len(history.Items) != 3 || history.Total != 23 || history.Page != 2 || history.PageSize != 20 || history.Items[2].ID != oldest {
			t.Fatal("history page", response.Code, response.Body.String(), err)
		}
		response = adminJSONRequest(t, s, "GET", path+"/"+oldest, nil)
		var revision store.Revision
		if err = json.Unmarshal(response.Body.Bytes(), &revision); err != nil || response.Code != 200 || revision.Input.Body != "old body" || revision.EntryID != e.ID {
			t.Fatal("revision detail", response.Code, revision, err)
		}
	}
	response = adminJSONRequest(t, s, "GET", base, nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"input"`) {
		t.Fatal("legacy response changed", response.Code, response.Body.String())
	}
	// A provider implementing only the original contract remains readable.
	s.db = struct{ store.Repository }{db}
	response = adminJSONRequest(t, s, "GET", base+"/revisions?page=2&limit=20", nil)
	var history revisionHistory
	if err = json.Unmarshal(response.Body.Bytes(), &history); err != nil || response.Code != 200 || len(history.Items) != 3 || history.Complete {
		t.Fatal("legacy provider history", response.Code, response.Body.String(), err)
	}
	response = adminJSONRequest(t, s, "GET", base+"/revisions/"+oldest, nil)
	if response.Code != 200 {
		t.Fatal("legacy detail lookup", response.Code, response.Body.String())
	}
	response = adminJSONRequest(t, s, "GET", base+"/revisions?page=9223372036854775807&limit=20", nil)
	if err = json.Unmarshal(response.Body.Bytes(), &history); err != nil || response.Code != 200 || history.Page != 1000000 || len(history.Items) != 0 {
		t.Fatal("legacy page overflow", response.Code, response.Body.String(), err)
	}
}

func TestRevisionHistoryRequiresEntryPermission(t *testing.T) {
	s, db, _ := fixture(t)
	owner, _ := db.ResolveMember(t.Context(), "test", "owner", "Owner")
	other, _ := db.ResolveMember(t.Context(), "test", "writer", "Writer")
	policy := store.DefaultAccessPolicy()
	policy.Roles = append(policy.Roles, store.AccessRole{ID: "writer", Name: "Writer", Permissions: []string{"entries.create", "entries.edit_own", "entries.publish"}})
	if _, err := db.SetAccessPolicy(t.Context(), owner, policy.Revision, policy.Roles, policy.DefaultRoleIDs, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{owner, other} {
		if _, err := db.SetMemberRoles(t.Context(), owner, member, 0, []string{"writer"}, store.ID(), true); err != nil {
			t.Fatal(err)
		}
	}
	e, err := db.CreateEntry(t.Context(), owner, store.EntryInput{Slug: "private-history", Title: "Secret", Body: "Secret body"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	otherEntry, err := db.CreateEntry(t.Context(), other, store.EntryInput{Slug: "other-history", Title: "Other"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	service := &testIdentityService{}
	s.auth = service
	for _, suffix := range []string{"/revisions", "/revisions/" + e.WorkingRevisionID} {
		path := "/api/v1/entries/" + e.ID + suffix
		if response := request(s, "GET", path, ""); response.Code != 401 {
			t.Fatal("anonymous history access", response.Code)
		}
		service.Identity = &auth.Identity{MemberID: other, Issuer: "test", Subject: "writer", CSRFToken: "csrf"}
		if response := request(s, "GET", path, ""); response.Code != 403 || strings.Contains(response.Body.String(), "Secret") {
			t.Fatal("another author's history", response.Code, response.Body.String())
		}
		service.Identity = &auth.Identity{MemberID: owner, Issuer: "test", Subject: "owner", CSRFToken: "csrf"}
		if response := request(s, "GET", path, ""); response.Code != 200 || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("own history access", response.Code, response.Body.String())
		}
		service.Identity = nil
	}
	service.Identity = &auth.Identity{MemberID: owner, Issuer: "test", Subject: "owner", CSRFToken: "csrf"}
	if response := request(s, "GET", "/api/v1/entries/"+e.ID+"/revisions/"+otherEntry.WorkingRevisionID, ""); response.Code != 404 {
		t.Fatal("revision ID must be scoped to its entry", response.Code)
	}
	// Writers without media.manage can restore trash even when its public
	// revision is older than the legacy 200-item history window.
	e, err = db.PublishEntry(t.Context(), owner, e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 201; n++ {
		e, err = db.SaveEntry(t.Context(), owner, e.ID, e.Revision, store.EntryInput{Slug: e.Slug, Title: "New draft", Body: "working content"}, store.ID())
		if err != nil {
			t.Fatal(err)
		}
	}
	e, err = db.SetEntryState(t.Context(), owner, e.ID, e.Revision, "trash", store.ID())
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", s.cfg.PublicURL+"/api/v1/entries/"+e.ID+"/restore", strings.NewReader(fmt.Sprintf(`{"revision":%d}`, e.Revision)))
	r.Header.Set("X-CSRF-Token", "test-csrf")
	r.Header.Set("Idempotency-Key", store.ID())
	response := httptest.NewRecorder()
	s.ServeHTTP(response, r)
	if response.Code != 200 {
		t.Fatal("old public revision prevented trash restore", response.Code, response.Body.String())
	}
	public, err := db.Entry(t.Context(), e.ID, true)
	if err != nil || public.Title != "Secret" || public.Body != "Secret body" {
		t.Fatal("trash restore published the working draft", public, err)
	}
}
