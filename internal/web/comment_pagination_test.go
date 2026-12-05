package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type commentPageResponse struct {
	Items        []store.Comment `json:"items"`
	Total        int             `json:"total"`
	TotalThreads int             `json:"total_threads"`
	Page         int             `json:"page"`
	PageSize     int             `json:"page_size"`
}

func readCommentPage(t *testing.T, s *Server, entry, query string) commentPageResponse {
	t.Helper()
	w := request(s, "GET", "/api/v1/entries/"+entry+"/comments"+query, "")
	var result commentPageResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("read comment page: status=%d body=%s", w.Code, w.Body.String())
	}
	return result
}

func TestCommentPagesCountWholeThreadsAndClampWithoutDuplicates(t *testing.T) {
	s, db, e := commentThreadFixture(t)
	for i := range 23 {
		insertThreadComment(t, db, e.ID, fmt.Sprintf("root-%02d", i), "", i)
	}
	for i := range 25 {
		parent := "root-00"
		if i > 0 {
			parent = fmt.Sprintf("reply-%02d", i-1)
		}
		insertThreadComment(t, db, e.ID, fmt.Sprintf("reply-%02d", i), parent, 30+i)
	}
	first := readCommentPage(t, s, e.ID, "?page=1&order=oldest")
	second := readCommentPage(t, s, e.ID, "?page=2&order=oldest")
	third := readCommentPage(t, s, e.ID, "?page=3&order=oldest")
	if first.Total != 23 || first.Page != 1 || first.PageSize != 8 || len(first.Items) != 33 || second.Total != 23 || second.Page != 2 || len(second.Items) != 8 || third.Total != 23 || third.Page != 3 || len(third.Items) != 7 {
		t.Fatalf("pagination must count roots and retain a 26-row thread: first=%+v second=%+v third=%+v", first, second, third)
	}
	seen := map[string]bool{}
	for _, c := range append(append(first.Items, second.Items...), third.Items...) {
		if seen[c.ID] {
			t.Fatalf("comment %q appeared on both pages", c.ID)
		}
		seen[c.ID] = true
	}
	if len(seen) != 48 {
		t.Fatal("pagination lost replies", len(seen))
	}
	for _, page := range []string{"4", "999999999999999999999999999999999999999"} {
		clamped := readCommentPage(t, s, e.ID, "?page="+page+"&order=oldest")
		if clamped.Page != 3 || !reflect.DeepEqual(clamped.Items, third.Items) {
			t.Fatalf("page %s was not clamped to the final page: %+v", page, clamped)
		}
	}
	all := readCommentPage(t, s, e.ID, "?snapshot=1&order=oldest")
	if all.Total != 48 || len(all.Items) != 48 || all.TotalThreads != 23 {
		t.Fatal("explicit full snapshot changed", all)
	}
	stored, total, err := db.ListCommentsOrdered(t.Context(), e.ID, "", false, 1, 20, "oldest")
	if err != nil || total != 48 || len(stored) != 20 {
		t.Fatal("storage row pagination changed", len(stored), total, err)
	}
	for _, query := range []string{"?comment_page=3&order=oldest", "?page=3&order=oldest"} {
		w := request(s, "GET", "/posts/thread-order"+query, "")
		if w.Code != 200 || strings.Contains(w.Body.String(), `data-id="root-00"`) || !strings.Contains(w.Body.String(), `data-id="root-20"`) {
			t.Fatal("SSR did not select the same complete threads as the API", query, w.Code)
		}
		for _, field := range []string{`data-comment-page="3"`, `data-comment-page-size="8"`, `data-comment-total="23"`, `data-comment-pages="3"`} {
			if !strings.Contains(w.Body.String(), field) {
				t.Fatal("SSR pagination metadata differs from the API", field)
			}
		}
	}
}

func TestCommentAnchorSelectsOnlyAnAuthorizedThreadPage(t *testing.T) {
	s, db, e := commentThreadFixture(t)
	for i := range 21 {
		insertThreadComment(t, db, e.ID, fmt.Sprintf("root-%02d", i), "", i)
	}
	insertThreadComment(t, db, e.ID, "late-reply", "root-20", 30)
	if _, err := db.DB().Exec("UPDATE comments SET legacy_id='42' WHERE id='late-reply'"); err != nil {
		t.Fatal(err)
	}
	insertThreadComment(t, db, e.ID, "private-pending", "", 40)
	if _, err := db.DB().Exec("UPDATE comments SET status='pending',member_id='pending-author' WHERE id IN ('root-20','private-pending')"); err != nil {
		t.Fatal(err)
	}
	for _, anchor := range []string{"late-reply", "42", "comment-late-reply", "comment-42", "root-20"} {
		result := readCommentPage(t, s, e.ID, "?order=oldest&anchor="+anchor)
		if result.Page != 3 || result.Total != 21 || len(result.Items) != 6 || result.Items[4].ID != "root-20" || result.Items[4].Body != "" || result.Items[4].AuthorName != "" || result.Items[5].ID != "late-reply" {
			t.Fatalf("anchor %q did not resolve a redacted ancestor with its public reply: %+v", anchor, result)
		}
	}
	denied := readCommentPage(t, s, e.ID, "?order=oldest&anchor=private-pending")
	if denied.Page != 1 || denied.Total != 21 || len(denied.Items) != 8 {
		t.Fatal("invisible pending anchor affected public pagination", denied)
	}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: "other-reader", Issuer: "test", Subject: "other-reader"}}
	other := readCommentPage(t, s, e.ID, "?order=oldest&anchor=private-pending")
	if other.Page != denied.Page || other.Total != denied.Total || !reflect.DeepEqual(other.Items, denied.Items) {
		t.Fatal("another reader discovered an invisible pending thread", other)
	}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: "pending-author", Issuer: "test", Subject: "pending-author"}}
	owned := readCommentPage(t, s, e.ID, "?order=oldest&anchor=private-pending")
	if owned.Page != 3 || owned.Total != 22 || len(owned.Items) != 7 || owned.Items[4].Body == "" || owned.Items[6].ID != "private-pending" || owned.Items[6].Body == "" {
		t.Fatal("author's pending threads were lost or redacted", owned)
	}
}

func TestLiteralLegacyCommentFragmentEscaping(t *testing.T) {
	s, db, e := commentThreadFixture(t)
	size := 1
	if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{CommentPageSize: &size}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	insertThreadComment(t, db, e.ID, "first-root", "", 0)
	insertThreadComment(t, db, e.ID, "literal-root%20alias", "", 1)
	insertThreadComment(t, db, e.ID, "literal-reply", "literal-root%20alias", 2)
	if _, err := db.DB().Exec("UPDATE comments SET legacy_id=? WHERE id=?", "comment-old%20import", "literal-root%20alias"); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/posts/thread-order?comment_page=1&order=oldest&anchor=comment-old%2520import", "")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `data-comment-page="2"`) || strings.Contains(body, `data-id="first-root"`) {
		t.Fatalf("legacy query anchor did not select its thread: HTTP %d", w.Code)
	}
	for _, id := range []string{"comment-comment-old%20import", "comment-literal-root%20alias"} {
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("literal DOM ID %q missing", id)
		}
	}
	for _, link := range []struct{ class, fragment string }{
		{"comment-permalink", "#comment-comment-old%2520import"},
		{"comment-parent", "#comment-literal-root%2520alias"},
	} {
		_, tail, found := strings.Cut(body, `class="`+link.class+`" href="`)
		got, _, _ := strings.Cut(tail, `"`)
		if !found || got != link.fragment {
			t.Errorf("%s href = %q, want %q", link.class, got, link.fragment)
		}
	}
}

func TestCommentPaginationKeepsFriendPageAndOtherQueryParameters(t *testing.T) {
	s, db, _ := fixture(t)
	size := 1
	if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{CommentPageSize: &size}, store.ID(), 7); err != nil {
		t.Fatal(err)
	}
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Kind: "page", Slug: "links", Title: "Links", Body: "Body", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		insertThreadComment(t, db, e.ID, fmt.Sprintf("link-root-%d", i), "", i)
	}
	for _, path := range []string{"/links", "/index.php/links"} {
		first := request(s, "GET", path+"?page=2&order=oldest", "")
		if first.Code != 200 || !strings.Contains(first.Body.String(), `data-id="link-root-0"`) || strings.Contains(first.Body.String(), `data-id="link-root-1"`) {
			t.Fatal("friend page number changed comment pagination", path, first.Code)
		}
		if !strings.Contains(first.Body.String(), `data-comment-independent-page="true"`) {
			t.Fatal("SSR did not identify independent friend/comment pagination", path)
		}
		w := request(s, "GET", path+"?page=2&comment_page=2&sort=name&order=oldest&keep=marker&anchor=link-root-1", "")
		body := html.UnescapeString(w.Body.String())
		if w.Code != 200 || !strings.Contains(body, `data-id="link-root-1"`) || strings.Contains(body, `data-id="link-root-0"`) || strings.Contains(body, `data-id="link-root-2"`) {
			t.Fatal("independent comment page did not select one thread", path, w.Code)
		}
		for _, href := range []string{
			`href="/links?comment_page=1&keep=marker&order=oldest&page=2&sort=name#comments"`,
			`href="/links?comment_page=3&keep=marker&order=oldest&page=2&sort=name#comments"`,
		} {
			if !strings.Contains(body, href) {
				t.Fatal("comment navigation dropped an unrelated query or retained anchor selection", path, href)
			}
		}
	}
}

func TestCommentPaginationEmptyAndInvalidPages(t *testing.T) {
	s, _, e := commentThreadFixture(t)
	for _, value := range []string{"0", "-1", "bad", "2.5", "999999999999999999999999999999999999999"} {
		result := readCommentPage(t, s, e.ID, "?page="+value)
		if result.Page != 1 || result.PageSize != 8 || result.Total != 0 || len(result.Items) != 0 {
			t.Fatalf("empty page %q was not bounded: %+v", value, result)
		}
	}
}

func TestAdminCommentPageSizePersistsAndRejectsUnauthorizedWrites(t *testing.T) {
	s, _, _ := fixture(t)
	put := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "http://localhost:26820/api/v1/admin/reading-settings", strings.NewReader(body))
		r.Header.Set("Idempotency-Key", store.ID())
		r.Header.Set("X-CSRF-Token", "test-csrf")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := put(`{"comment_page_size":2}`); w.Code != 401 {
		t.Fatal("anonymous settings update accepted", w.Code)
	}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: "reader", Issuer: "test", Subject: "reader"}}
	if w := put(`{"comment_page_size":2}`); w.Code != 403 {
		t.Fatal("reader settings update accepted", w.Code)
	}
	s.auth = &testIdentityService{Identity: &auth.Identity{MemberID: "owner", Issuer: "test", Subject: "owner"}}
	s.cfg.Admins = []config.Admin{{Issuer: "test", Subject: "owner"}}
	if w := put(`{"comment_page_size":2}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"comment_page_size":2`) {
		t.Fatal("administrator page size was not saved", w.Code, w.Body.String())
	}
	for _, body := range []string{`{"comment_page_size":0}`, `{"comment_page_size":101}`, `{"comment_page_size":2.5}`} {
		if w := put(body); w.Code != 422 {
			t.Fatal("invalid page size accepted", body, w.Code)
		}
	}
	w := request(s, "GET", "/api/v1/reading-settings", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"comment_page_size":2`) {
		t.Fatal("saved page size unavailable on reload", w.Code, w.Body.String())
	}
}
