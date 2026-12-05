package web

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func commentThreadFixture(t *testing.T) (*Server, *store.Store, store.Entry) {
	t.Helper()
	s, db, _ := fixture(t)
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Slug: "thread-order", Title: "Thread order", Body: "Body", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	return s, db, e
}

func insertThreadComment(t *testing.T, db *store.Store, entry, id, parent string, minute int) {
	t.Helper()
	created := time.Date(2026, 11, 18, 0, minute, 0, 0, time.UTC).Format(time.RFC3339Nano)
	var parentID any
	if parent != "" {
		parentID = parent
	}
	_, err := db.DB().Exec(`INSERT INTO comments(id,entry_id,parent_id,member_id,author_name,body,status,revision,created_at,updated_at,legacy_id) VALUES(?,?,?,?,?,?,'published',1,?,?,'')`, id, entry, parentID, "reader", id, id+" body", created, created)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPublicCommentThreadsMatchServerRenderingAndKeepParentContext(t *testing.T) {
	s, db, e := commentThreadFixture(t)
	insertThreadComment(t, db, e.ID, "root", "", 0)
	insertThreadComment(t, db, e.ID, "a", "root", 1)
	insertThreadComment(t, db, e.ID, "b", "root", 2)
	insertThreadComment(t, db, e.ID, "a-child", "a", 3)
	insertThreadComment(t, db, e.ID, "new-root", "", 10)
	depths := map[string]int{"root": 0, "a": 1, "b": 1, "a-child": 2, "new-root": 0}
	for order, want := range map[string][]string{
		"newest": {"new-root", "root", "a", "b", "a-child"},
		"oldest": {"root", "a", "b", "a-child", "new-root"},
	} {
		w := request(s, "GET", "/api/v1/entries/"+e.ID+"/comments?snapshot=1&order="+order, "")
		var result struct {
			Items []store.Comment `json:"items"`
			Total int             `json:"total"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		ids := []string{}
		for _, row := range result.Items {
			ids = append(ids, row.ID)
		}
		if result.Total != len(want) || !reflect.DeepEqual(ids, want) {
			t.Fatal("API thread order", order, ids)
		}
		page := request(s, "GET", "/posts/thread-order?order="+order, "")
		last := -1
		for _, id := range want {
			position := strings.Index(page.Body.String(), fmt.Sprintf(`data-id="%s" data-depth="%d"`, id, depths[id]))
			if page.Code != 200 || position <= last {
				t.Fatal("SSR and API disagree", order, id, page.Code)
			}
			last = position
		}
	}
	rows, total, err := s.commentPage(t.Context(), e.ID, "", 1, 1, "oldest")
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if err != nil || total != 2 || !reflect.DeepEqual(ids, []string{"root", "a", "b", "a-child"}) {
		t.Fatal("page omitted ancestor context", ids, total, err)
	}
	if _, err = db.DB().Exec("UPDATE comments SET status='hidden',body='private hidden text' WHERE id='root'"); err != nil {
		t.Fatal(err)
	}
	rows, _, err = s.commentPage(t.Context(), e.ID, "", 1, 0, "oldest")
	if err != nil || rows[0].ID != "root" || rows[0].Body != "" || rows[0].AuthorName != "" {
		t.Fatal("parent context exposed hidden data", rows, err)
	}
}

func TestPublicCommentSnapshotIsCompleteAndDefaultPagesRemainBounded(t *testing.T) {
	s, db, e := commentThreadFixture(t)
	for index := range 105 {
		insertThreadComment(t, db, e.ID, fmt.Sprintf("root-%03d", index), "", index)
	}
	for query, count := range map[string]int{"?snapshot=1": 105, "?page=1": 8, "?page=14": 1} {
		w := request(s, "GET", "/api/v1/entries/"+e.ID+"/comments"+query, "")
		var result struct {
			Items []store.Comment `json:"items"`
			Total int             `json:"total"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Total != 105 || len(result.Items) != count {
			t.Fatal(query, w.Code, len(result.Items), result.Total)
		}
	}
}

func TestPublicCommentTimeSettingKeepsPermalink(t *testing.T) {
	s, db, entry := commentThreadFixture(t)
	insertThreadComment(t, db, entry.ID, "time-qa", "", 10)
	for index, show := range []bool{false, true, false} {
		if index != 0 {
			if _, err := db.SetReadingPolicy(t.Context(), "owner", store.ReadingPolicyPatch{ShowCommentTime: &show}, store.ID(), 7); err != nil {
				t.Fatal(err)
			}
		}
		response := request(s, "GET", "/posts/thread-order", "")
		body := response.Body.String()
		_, comments, found := strings.Cut(body, `id="comment-list"`)
		first, _, _ := strings.Cut(comments, "</article>")
		if response.Code != 200 || !found || strings.Contains(first, "<time ") != show {
			t.Fatal("comment time visibility", show, response.Code)
		}
		if !strings.Contains(first, `class="comment-permalink" href="#comment-time-qa"`) {
			t.Fatal("comment permalink missing")
		}
		if show && !strings.Contains(first, "2026.11.18 08:10") {
			t.Fatal("timestamp does not use the site timezone", first)
		}
		response = request(s, "GET", "/api/v1/entries/"+entry.ID+"/comments?snapshot=1", "")
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"created_at":"2026-11-18T00:10:00Z"`) {
			t.Fatal("chronology data missing", response.Code)
		}
		if strings.Contains(response.Body.String(), `"display_time":"2026.11.18 08:10"`) != show {
			t.Fatal("comment API timestamp visibility differs from the public page", show)
		}
	}
}
