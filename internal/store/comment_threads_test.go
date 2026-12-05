package store

import (
	"reflect"
	"testing"
	"time"
)

func TestCommentThreadOrderUsesRootDirectionAndGlobalReplyTime(t *testing.T) {
	base := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	row := func(id, parent string, hour int) Comment {
		return Comment{ID: id, ParentID: parent, CreatedAt: base.Add(time.Duration(hour) * time.Hour)}
	}
	input := []Comment{row("a-child", "a", 3), row("new-root", "", 10), row("b", "old-root", 2), row("old-root", "", 0), row("a", "old-root", 1)}
	for order, want := range map[string][]string{
		"oldest": {"old-root", "a", "b", "a-child", "new-root"},
		"newest": {"new-root", "old-root", "a", "b", "a-child"},
	} {
		got := []string{}
		for _, comment := range OrderCommentThreads(input, order) {
			got = append(got, comment.ID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %v, want %v (not depth-first replies)", order, got, want)
		}
	}
	if input[0].ID != "a-child" || input[0].ParentID != "a" {
		t.Fatal("ordering rewrote source records")
	}
}

func TestCommentThreadOrderPreservesEqualTimeParentsAndMalformedRows(t *testing.T) {
	created := time.Now()
	rows := []Comment{
		{ID: "a-child", ParentID: "z-parent", CreatedAt: created},
		{ID: "z-parent", ParentID: "root", CreatedAt: created},
		{ID: "root", CreatedAt: created},
	}
	ordered := OrderCommentThreads(rows, "newest")
	if ordered[0].ID != "root" || ordered[1].ID != "z-parent" || ordered[2].ID != "a-child" {
		t.Fatal("same-time child preceded its parent", ordered)
	}
	rows = append(rows, Comment{ID: "orphan", ParentID: "missing"}, Comment{ID: "cycle-a", ParentID: "cycle-b"}, Comment{ID: "cycle-b", ParentID: "cycle-a"}, rows[0])
	ordered = OrderCommentThreads(rows, "oldest")
	seen := map[string]bool{}
	for _, item := range ordered {
		if seen[item.ID] {
			t.Fatal("duplicate comment", item.ID)
		}
		seen[item.ID] = true
	}
	if len(seen) != 6 {
		t.Fatal("orphan/cycle discarded comments", seen)
	}
}

func TestCommentThreadOrderPreservesSubMillisecondChronology(t *testing.T) {
	base := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	rows := []Comment{
		{ID: "root", CreatedAt: base},
		{ID: "a", ParentID: "root", CreatedAt: base.Add(time.Second)},
		{ID: "b", ParentID: "root", CreatedAt: base.Add(2*time.Second + 200*time.Nanosecond)},
		{ID: "a-child", ParentID: "a", CreatedAt: base.Add(2*time.Second + 100*time.Nanosecond)},
	}
	ordered := OrderCommentThreads(rows, "newest")
	if ordered[2].ID != "a-child" || ordered[3].ID != "b" {
		t.Fatal("depth/ID must not override sub-millisecond time", ordered)
	}
}
