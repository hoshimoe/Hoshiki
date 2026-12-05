package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCommentDefaultNewestAndConservativeLegacyMigration(t *testing.T) {
	if DefaultReadingPolicy(7).CommentOrder != "newest" {
		t.Fatal("new sites must show latest comments first")
	}
	for _, kind := range []string{"untouched", "custom-field", "custom-time", "explicit-choice", "imported", "partial"} {
		t.Run(kind, func(t *testing.T) {
			s := testStore(t)
			legacy := DefaultReadingPolicy(7)
			legacy.GravatarEnabled = false
			legacy.CommentOrder = "oldest"
			if kind == "custom-field" {
				legacy.GravatarEnabled = true
			}
			if kind == "custom-time" {
				legacy.ShowCommentTime = true
			}
			data, _ := json.Marshal(legacy)
			if kind != "custom-time" {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(data, &fields); err != nil {
					t.Fatal(err)
				}
				delete(fields, "show_comment_time")
				data, _ = json.Marshal(fields)
			}
			if kind == "partial" {
				data = []byte(`{"comment_order":"oldest"}`)
			}
			if _, err := s.db.Exec("INSERT INTO settings VALUES('reading_policy',?)", string(data)); err != nil {
				t.Fatal(err)
			}
			if kind == "explicit-choice" {
				if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{CommentOrder: policyPointer("oldest")}, ID(), 7); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "imported" {
				if _, err := s.db.Exec("INSERT INTO imports VALUES('old-site','checksum',?)", now()); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Migrate(); err != nil {
				t.Fatal(err)
			}
			policy, err := s.ReadingPolicy(testContext, 7)
			want := "oldest"
			if kind == "untouched" {
				want = "newest"
			}
			wantAvatar := legacy.GravatarEnabled
			if kind == "partial" {
				wantAvatar = DefaultReadingPolicy(7).GravatarEnabled
			}
			if err != nil || policy.CommentOrder != want || policy.GravatarEnabled != wantAvatar || policy.ShowCommentTime != legacy.ShowCommentTime {
				t.Fatal("migration changed a custom policy or missed untouched default", policy, err)
			}
			if err := s.Migrate(); err != nil {
				t.Fatal("migration is not idempotent", err)
			}
		})
	}
}

func TestLegacyCommentPresentationNormalizesWithoutChangingStoredText(t *testing.T) {
	s := testStore(t)
	e := published(t, s)
	c, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "placeholder"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	raw := "\r\nFirst line\r\nSecond line\r\n\r\n\r\n<script>literal text</script>\r\n"
	if _, err = s.db.Exec("UPDATE comments SET body=?,legacy_id='42' WHERE id=?", raw, c.ID); err != nil {
		t.Fatal(err)
	}
	rows, _, err := s.ListComments(testContext, e.ID, "", false, 1, 100)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	var displayed strings.Builder
	for _, part := range rows[0].BodyParts {
		displayed.WriteString(part.Text)
	}
	if displayed.String() != "First line\nSecond line\n\n<script>literal text</script>" || rows[0].Body != raw {
		t.Fatal("presentation changed storage or lost plain text", displayed.String(), rows[0].Body)
	}
	stored, err := s.Comment(testContext, c.ID)
	if err != nil || stored.Body != raw {
		t.Fatal("formatting rewrote original comment", err)
	}
}
