package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRevisionHistoryBeyondLegacyLimit(t *testing.T) {
	s := testStore(t)
	e, err := s.CreateEntry(t.Context(), "admin", input("Oldest"), ID())
	if err != nil {
		t.Fatal(err)
	}
	oldest := e.WorkingRevisionID
	e, err = s.PublishEntry(t.Context(), "admin", e.ID, e.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n < 205; n++ {
		in := input(fmt.Sprintf("Revision %03d", n))
		in.Body = strings.Repeat("historical body ", 50)
		e, err = s.SaveEntry(t.Context(), "admin", e.ID, e.Revision, in, ID())
		if err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for page := 1; page <= 11; page++ {
		items, total, err := s.ListRevisions(t.Context(), e.ID, page, 20)
		if err != nil || total != 205 || len(items) != min(20, 205-(page-1)*20) {
			t.Fatalf("page %d: items=%d total=%d err=%v", page, len(items), total, err)
		}
		for _, item := range items {
			if seen[item.ID] || item.EntryID != e.ID {
				t.Fatalf("duplicate or foreign revision: %#v", item)
			}
			seen[item.ID] = true
			encoded, _ := json.Marshal(item)
			if strings.Contains(string(encoded), `"body"`) || strings.Contains(string(encoded), `"input"`) {
				t.Fatal("history metadata includes full content", string(encoded))
			}
		}
		if page == 11 && items[len(items)-1].ID != oldest {
			t.Fatal("oldest revision is unreachable")
		}
	}
	if len(seen) != 205 {
		t.Fatal("missing history", len(seen))
	}
	detail, err := s.Revision(t.Context(), e.ID, oldest)
	if err != nil || detail.Title != "Oldest" || detail.Input.Body != input("Oldest").Body {
		t.Fatalf("old revision lookup: %#v %v", detail, err)
	}
	if _, err = s.Revision(t.Context(), "different-entry", oldest); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-entry revision lookup", err)
	}
	if _, _, err = s.ListRevisions(t.Context(), "missing", 1, 20); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing entry history", err)
	}
	if items, total, err := s.ListRevisions(t.Context(), e.ID, 12, 20); err != nil || total != 205 || len(items) != 0 || items == nil {
		t.Fatal("past last page", items, total, err)
	}
	if items, _, err := s.ListRevisions(t.Context(), e.ID, -1, 1000); err != nil || len(items) != 100 {
		t.Fatal("history bounds", len(items), err)
	}
	key := ID()
	restored, err := s.RestoreRevision(t.Context(), "admin", e.ID, oldest, e.Revision, key)
	if err != nil || restored.Title != "Oldest" || restored.PublishedRevisionID != e.PublishedRevisionID || restored.WorkingRevisionID == oldest {
		t.Fatal("restore must create a working revision", restored, err)
	}
	if replay, err := s.RestoreRevision(t.Context(), "admin", e.ID, oldest, e.Revision, key); err != nil || replay.WorkingRevisionID != restored.WorkingRevisionID {
		t.Fatal("restore retry", replay, err)
	}
	if _, err := s.RestoreRevision(t.Context(), "admin", e.ID, oldest, e.Revision, ID()); !errors.Is(err, ErrConflict) {
		t.Fatal("stale restore accepted", err)
	}
}

func TestRestoreRevisionRejectsAnotherEntryAlias(t *testing.T) {
	s := testStore(t)
	in := input("Original draft")
	in.Slug = "original-draft"
	e, err := s.CreateEntry(t.Context(), "admin", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	oldest := e.WorkingRevisionID
	in.Slug = "moved-draft"
	e, err = s.SaveEntry(t.Context(), "admin", e.ID, e.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	in.Slug = "original-draft"
	other, err := s.CreateEntry(t.Context(), "admin", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	other, err = s.PublishEntry(t.Context(), "admin", other.ID, other.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	in.Slug = "other-published"
	other, err = s.SaveEntry(t.Context(), "admin", other.ID, other.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishEntry(t.Context(), "admin", other.ID, other.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RestoreRevision(t.Context(), "admin", e.ID, oldest, e.Revision, ID()); !errors.Is(err, ErrConflict) {
		t.Fatal("restored route claimed another entry alias", err)
	}
	current, _ := s.Entry(t.Context(), e.ID, false)
	if current.WorkingRevisionID != e.WorkingRevisionID || current.Revision != e.Revision {
		t.Fatal("rejected restore changed working content")
	}
}
