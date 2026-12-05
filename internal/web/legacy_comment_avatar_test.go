package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestLegacyCommentAvatarIsPublicAndPortable(t *testing.T) {
	s, db, _ := fixture(t)
	entry, err := db.CreateEntry(t.Context(), "author", store.EntryInput{
		Title: "Avatar coverage", Slug: "avatar-coverage", Body: "Article", Visibility: "public", AllowComments: true,
	}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(t.Context(), "author", entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	comment, err := db.AddComment(t.Context(), "reader", store.CommentInput{EntryID: entry.ID, Body: "Original comment"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().ExecContext(t.Context(), "UPDATE comments SET legacy_id='42' WHERE id=?", comment.ID); err != nil {
		t.Fatal(err)
	}
	pixels := image.NewRGBA(image.Rect(0, 0, 40, 40))
	pixels.SetRGBA(0, 0, color.RGBA{R: 128, G: 64, B: 22, A: 255})
	var buffer bytes.Buffer
	if err = png.Encode(&buffer, pixels); err != nil {
		t.Fatal(err)
	}
	count, err := db.RestoreLegacyCommentAvatars(t.Context(), map[string][]byte{"42": buffer.Bytes(), "99": buffer.Bytes()})
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	path := store.LegacyCommentAvatarURL(comment.ID)
	response := request(s, "GET", path, "")
	if response.Code != 200 || response.Header().Get("Content-Type") != "image/png" {
		t.Fatal("restored image unavailable", response.Code)
	}
	if _, err := png.Decode(response.Body); err != nil {
		t.Fatal(err)
	}
	read := func() []store.Comment {
		t.Helper()
		response := request(s, "GET", "/api/v1/entries/"+entry.ID+"/comments", "")
		var result struct{ Items []store.Comment }
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 {
			t.Fatal(response.Code, err)
		}
		return result.Items
	}
	if items := read(); len(items) != 1 || items[0].AvatarURL != path {
		t.Fatal("local avatar was not projected without a third-party consent cookie")
	}
	if article := request(s, "GET", "/posts/avatar-coverage", ""); article.Code != 200 || !bytes.Contains(article.Body.Bytes(), []byte(path)) {
		t.Fatal("server-rendered avatar is absent", article.Code)
	}
	snapshot, err := db.ExportSnapshot(t.Context(), true)
	if err != nil || len(snapshot.LegacyCommentAvatars) != 1 {
		t.Fatal("public export omitted the public avatar", err)
	}
	_, target, _ := fixture(t)
	if _, err = target.ImportSnapshot(t.Context(), snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = target.LegacyCommentAvatar(t.Context(), comment.ID); err != nil {
		t.Fatal("restored export omitted the image", err)
	}
	if _, err = db.ChangeComment(t.Context(), "operator", comment.ID, comment.Revision, "hidden", store.ID(), true); err != nil {
		t.Fatal(err)
	}
	if response = request(s, "GET", path, ""); response.Code != 404 || len(read()) != 0 {
		t.Fatal("hidden avatar remained public", response.Code)
	}
	snapshot, err = db.ExportSnapshot(t.Context(), true)
	if err != nil || len(snapshot.LegacyCommentAvatars) != 0 {
		t.Fatal("hidden avatar entered the public export", err)
	}
}
