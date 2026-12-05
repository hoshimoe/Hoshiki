package web

import (
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestLegacyCommentHTMLHasSafeTextFallbackAndComposerHome(t *testing.T) {
	s, db, _ := fixture(t)
	e, err := db.CreateEntry(t.Context(), "owner", store.EntryInput{Slug: "legacy-comments", Title: "Legacy comments", Body: "Article", Visibility: "public", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	e, err = db.PublishEntry(t.Context(), "owner", e.ID, e.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.AddComment(t.Context(), "reader", store.CommentInput{EntryID: e.ID, AuthorName: "讀者", Body: "placeholder"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().Exec("UPDATE comments SET body=?,legacy_id='42' WHERE id=?", "First\r\nSecond\r\n\r\n\r\n<img src=x onerror=alert(1)>", c.ID); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/posts/legacy-comments", "")
	for _, marker := range []string{`class="comment-body"`, "First\nSecond\n\n&lt;img", `class="comment-avatar-initial">讀`, `data-comment-composer-home`, `data-comment-composer`, `data-parent="` + c.ID + `"`, `/assets/comments.css`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), marker) {
			t.Fatalf("missing safe comment presentation %q: %d", marker, w.Code)
		}
	}
	if strings.Contains(w.Body.String(), `<img src=x`) || strings.Contains(w.Body.String(), "gravatar.com/avatar/") {
		t.Fatal("legacy content or ineligible avatar escaped consent boundary")
	}
}
