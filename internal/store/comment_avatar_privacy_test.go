package store

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"
)

func TestPendingAncestorAvatarRespectsCommentVisibility(t *testing.T) {
	for _, source := range []string{"gravatar", "legacy", "legacy-and-gravatar"} {
		t.Run(source, func(t *testing.T) {
			s := testStore(t)
			var gravatar string
			if source != "legacy" {
				if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{GravatarEnabled: policyPointer(true)}, ID(), 7); err != nil {
					t.Fatal(err)
				}
				verifiedNotifications(t, s, "parent-author")
				pref, err := s.SetAvatarPreferences(testContext, "parent-author", true, ID())
				if err != nil || !pref.Effective || pref.AvatarURL == "" {
					t.Fatalf("enable verified avatar: %#v %v", pref, err)
				}
				gravatar = pref.AvatarURL
			}
			e := published(t, s)
			parent, err := s.AddComment(testContext, "parent-author", CommentInput{EntryID: e.ID, Body: "Parent body", AuthorName: "Parent name"}, ID())
			if err != nil {
				t.Fatal(err)
			}
			child, err := s.AddComment(testContext, "child-author", CommentInput{EntryID: e.ID, ParentID: parent.ID, Body: "Published reply", AuthorName: "Child name"}, ID())
			if err != nil {
				t.Fatal(err)
			}
			publishedAvatar := gravatar
			if source != "gravatar" {
				if _, err := s.db.ExecContext(testContext, "UPDATE comments SET legacy_id='42' WHERE id=?", parent.ID); err != nil {
					t.Fatal(err)
				}
				var picture bytes.Buffer
				if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
					t.Fatal(err)
				}
				if count, err := s.RestoreLegacyCommentAvatars(testContext, map[string][]byte{"42": picture.Bytes()}); err != nil || count != 1 {
					t.Fatalf("restore legacy avatar: count=%d err=%v", count, err)
				}
				publishedAvatar = LegacyCommentAvatarURL(parent.ID)
			}
			before, err := s.PublicCommentSnapshot(testContext, e.ID, "", "oldest")
			if err != nil || len(before) != 2 || before[0].ID != parent.ID || before[0].AvatarURL != publishedAvatar {
				t.Fatalf("published avatar must remain visible: %#v %v", before, err)
			}
			if _, err := s.ChangeComment(testContext, "moderator", parent.ID, parent.Revision, "pending", ID(), true); err != nil {
				t.Fatal(err)
			}
			for _, reader := range []struct {
				name, memberID string
				admin          bool
				canRead        bool
			}{
				{name: "anonymous"},
				{name: "other-reader", memberID: "child-author"},
				{name: "author", memberID: "parent-author", canRead: true},
				{name: "admin", memberID: "moderator", admin: true, canRead: true},
			} {
				for _, method := range []string{"list", "snapshot", "public-export"} {
					if (reader.admin && method != "list") || (method == "public-export" && reader.memberID != "") {
						continue
					}
					t.Run(reader.name+"/"+method, func(t *testing.T) {
						var comments []Comment
						var err error
						switch method {
						case "list":
							comments, _, err = s.ListComments(testContext, e.ID, reader.memberID, reader.admin, 1, 100)
						case "snapshot":
							comments, err = s.PublicCommentSnapshot(testContext, e.ID, reader.memberID, "oldest")
						case "public-export":
							var snapshot Snapshot
							snapshot, err = s.ExportSnapshot(testContext, true)
							comments = snapshot.Comments
							if len(snapshot.LegacyCommentAvatars) != 0 {
								t.Error("non-public ancestor avatar bytes entered public export")
							}
						}
						if err != nil || len(comments) != 2 {
							t.Fatalf("read ancestor and reply: %#v %v", comments, err)
						}
						byID := map[string]Comment{}
						for _, c := range comments {
							byID[c.ID] = c
							if !reader.admin && c.MemberID != "" {
								t.Error("public projection exposed member ID")
							}
						}
						p, reply := byID[parent.ID], byID[child.ID]
						if p.Status != "pending" || reply.ParentID != p.ID || reply.Status != "published" || reply.Body != child.Body {
							t.Fatalf("comment tree or published reply changed: %#v", comments)
						}
						if reader.canRead {
							if p.Body != parent.Body || p.AuthorName != parent.AuthorName || p.AvatarURL != gravatar || len(p.BodyParts) == 0 {
								t.Errorf("authorized pending identity was changed: %#v", p)
							}
						} else if p.Body != "" || p.AuthorName != "" || p.AvatarURL != "" || len(p.BodyParts) != 0 {
							t.Errorf("non-public ancestor identity leaked: %#v", p)
						}
						if p.CanWithdraw != (reader.memberID == "parent-author") {
							t.Error("author withdrawal permission changed")
						}
						if reader.admin && p.MemberID != "parent-author" {
							t.Error("admin projection lost member ID")
						}
					})
				}
			}
			if source != "gravatar" {
				if _, err := s.LegacyCommentAvatar(testContext, parent.ID); !errors.Is(err, ErrNotFound) {
					t.Fatalf("non-public legacy avatar is still fetchable: %v", err)
				}
			}
			stored, err := s.Comment(testContext, parent.ID)
			if err != nil || stored.Body != parent.Body || stored.AuthorName != parent.AuthorName || stored.MemberID != "parent-author" {
				t.Fatalf("projection modified stored identity: %#v %v", stored, err)
			}
		})
	}
}
