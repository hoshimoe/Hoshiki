package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestCommentPageSizeDefaultsValidatesAndSurvivesPublicExport(t *testing.T) {
	s := testStore(t)
	check := func(p ReadingPolicy, want int) {
		t.Helper()
		encoded, err := json.Marshal(p)
		var fields map[string]any
		if err != nil || json.Unmarshal(encoded, &fields) != nil || fields["comment_page_size"] != float64(want) {
			t.Errorf("comment page size: got %s, want %d (err=%v)", encoded, want, err)
		}
	}
	p, err := s.ReadingPolicy(testContext, 7)
	if err != nil {
		t.Fatal(err)
	}
	check(p, 8)
	for _, size := range []int{1, 100, 3} {
		var patch ReadingPolicyPatch
		encoded, _ := json.Marshal(map[string]int{"comment_page_size": size})
		if err := json.Unmarshal(encoded, &patch); err != nil {
			t.Fatal(err)
		}
		key := ID()
		p, err = s.SetReadingPolicy(testContext, "owner", patch, key, 7)
		if err != nil {
			t.Fatalf("save size %d: %v", size, err)
		}
		check(p, size)
		p, err = s.SetReadingPolicy(testContext, "owner", patch, key, 7)
		if err != nil {
			t.Fatal("retry", err)
		}
		check(p, size)
	}
	for _, size := range []int{-1, 0, 101} {
		var patch ReadingPolicyPatch
		encoded, _ := json.Marshal(map[string]int{"comment_page_size": size})
		if err := json.Unmarshal(encoded, &patch); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetReadingPolicy(testContext, "owner", patch, ID(), 7); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid size %d accepted: %v", size, err)
		}
	}
	if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{ShowCommentTime: policyPointer(true)}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	p, err = s.ReadingPolicy(testContext, 7)
	if err != nil || !p.ShowCommentTime {
		t.Fatal("partial setting changed another field", p, err)
	}
	check(p, 3)
	snapshot, err := s.ExportSnapshot(testContext, true)
	if err != nil {
		t.Fatal(err)
	}
	target := testStore(t)
	if _, err := target.ImportSnapshot(testContext, snapshot); err != nil {
		t.Fatal(err)
	}
	p, err = target.ReadingPolicy(testContext, 7)
	if err != nil {
		t.Fatal(err)
	}
	check(p, 3)
}

func TestCommentPageSizeReadsRealLegacyPolicyAndPreservesOrderMigration(t *testing.T) {
	// This is the actual pre-pagination JSON shape, not a new default reencoded
	// by the test. The missing field must not look like a custom administrator choice.
	const legacy = `{"home_page_size":7,"open_external_new_tab":false,"allow_external_target_override":true,"comment_order":"oldest","show_comment_time":false,"allowed_comment_orders":["oldest","newest"],"links_sort":"created","links_direction":"asc","allowed_links_sorts":["name","created","category","random"],"allow_links_direction_override":true,"allow_links_category_filter":true,"links_page_size":24,"gravatar_enabled":false,"default_cover_media_id":"","archive_sort":"date","archive_direction":"desc"}`
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "untouched", true: "administrator-choice"}[explicit], func(t *testing.T) {
			s := testStore(t)
			if _, err := s.db.Exec("INSERT INTO settings VALUES('reading_policy',?)", legacy); err != nil {
				t.Fatal(err)
			}
			if explicit {
				if _, err := s.SetReadingPolicy(testContext, "owner", ReadingPolicyPatch{CommentOrder: policyPointer("oldest")}, ID(), 7); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Migrate(); err != nil {
				t.Fatal(err)
			}
			p, err := s.ReadingPolicy(testContext, 7)
			encoded, _ := json.Marshal(p)
			var fields map[string]any
			_ = json.Unmarshal(encoded, &fields)
			wantOrder := "newest"
			if explicit {
				wantOrder = "oldest"
			}
			if err != nil || fields["comment_page_size"] != float64(8) || p.CommentOrder != wantOrder {
				t.Fatalf("legacy policy changed unexpectedly: %s err=%v wantOrder=%s", encoded, err, wantOrder)
			}
		})
	}
}
