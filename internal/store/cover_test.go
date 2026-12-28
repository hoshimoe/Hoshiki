package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestCoverUsesPublishedRevisionAndSurvivesExport(t *testing.T) {
	s := testStore(t)
	first := Media{ID: ID(), StorageKey: "first", Name: "first.jpg", MIME: "image/jpeg", Size: 10, Checksum: "first", CreatedAt: time.Now()}
	second := Media{ID: ID(), StorageKey: "second", Name: "second.png", MIME: "image/png", Size: 10, Checksum: "second", CreatedAt: time.Now()}
	for _, m := range []Media{first, second} {
		if err := s.AddMedia(testContext, "author", m); err != nil {
			t.Fatal(err)
		}
	}
	in := input("Cover only")
	in.CoverMediaID = first.ID
	entry, err := s.CreateEntry(testContext, "author", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.MediaIDs) != 1 || entry.MediaIDs[0] != first.ID {
		t.Fatal("cover was not recorded as a media reference")
	}
	if visible, _ := s.MediaPublic(testContext, first.ID); visible {
		t.Fatal("draft cover is public")
	}
	entry, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	in.CoverMediaID = second.ID
	entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID())
	if err != nil {
		t.Fatal(err)
	}
	public, err := s.Entry(testContext, entry.ID, true)
	if err != nil || public.CoverMediaID != first.ID {
		t.Fatal("working cover changed published cover", err)
	}
	if visible, _ := s.MediaPublic(testContext, second.ID); visible {
		t.Fatal("unpublished replacement cover is public")
	}
	entry, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	if visible, _ := s.MediaPublic(testContext, first.ID); visible {
		t.Fatal("historical cover remained public")
	}
	if visible, _ := s.MediaPublic(testContext, second.ID); !visible {
		t.Fatal("published cover unavailable")
	}
	for _, publicOnly := range []bool{false, true} {
		snapshot, err := s.ExportSnapshot(testContext, publicOnly)
		if err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Entries) != 1 || snapshot.Entries[0].CoverMediaID != second.ID {
			t.Fatal("export omitted cover")
		}
		restored := testStore(t)
		if _, err := restored.ImportSnapshot(testContext, snapshot); err != nil {
			t.Fatal(err)
		}
		row, err := restored.Entry(testContext, entry.ID, true)
		if err != nil || row.CoverMediaID != second.ID {
			t.Fatal("restored cover differs", err)
		}
		if visible, _ := restored.MediaPublic(testContext, second.ID); !visible {
			t.Fatal("restored cover reference missing")
		}
	}
}

func TestCoverRejectsUnknownMediaAndSupportsOlderRevisions(t *testing.T) {
	s := testStore(t)
	in := input("Cover validation")
	for _, id := range []string{"../outside", ID()} {
		in.CoverMediaID = id
		if _, err := s.CreateEntry(testContext, "author", in, ID()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid cover accepted: %v", err)
		}
	}
	vector := Media{ID: ID(), StorageKey: "vector", Name: "vector.svg", MIME: "image/svg+xml", Size: 10, Checksum: "vector", CreatedAt: time.Now()}
	if err := s.AddMedia(testContext, "author", vector); err != nil {
		t.Fatal(err)
	}
	in.CoverMediaID = vector.ID
	if _, err := s.CreateEntry(testContext, "author", in, ID()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("attachment accepted as cover: %v", err)
	}
	in.CoverMediaID = ""
	entry, err := s.CreateEntry(testContext, "author", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err = s.db.QueryRow("SELECT input FROM entry_revisions WHERE id=?", entry.WorkingRevisionID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var legacy map[string]json.RawMessage
	if err = json.Unmarshal([]byte(raw), &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy, "cover_media_id")
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE entry_revisions SET input=? WHERE entry_id=?", string(encoded), entry.ID); err != nil {
		t.Fatal(err)
	}
	old, err := s.Entry(testContext, entry.ID, false)
	if err != nil || old.CoverMediaID != "" || old.Title != in.Title {
		t.Fatal("older revision cannot be read", err)
	}
}

func TestRestoreRevisionWithoutItsDeletedFiles(t *testing.T) {
	s := testStore(t)
	files := map[string]Media{}
	for _, name := range []string{"cover", "gone", "kept"} {
		files[name] = Media{ID: ID(), StorageKey: name, Name: name + ".png", MIME: "image/png", Size: 10, Checksum: name}
		if err := s.AddMedia(testContext, "author", files[name]); err != nil {
			t.Fatal(err)
		}
	}
	in := input("Old")
	in.CoverMediaID = files["cover"].ID
	in.MediaIDs = []string{files["kept"].ID}
	in.Body = "![gone](/media/" + files["gone"].ID + ")"
	in.Translations = []EntryTranslation{{Lang: "ja", Title: "Old", Body: in.Body}}
	entry, err := s.CreateEntry(testContext, "author", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	old := entry.WorkingRevisionID
	if entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, input("New"), ID()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cover", "gone"} {
		if _, err = s.DeleteMedia(testContext, "author", files[name].ID, ID()); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := s.ExportSnapshot(testContext, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = testStore(t).ImportSnapshot(testContext, snapshot); err != nil {
		t.Errorf("a backup that holds the old version cannot be imported: %v", err)
	}
	entry, err = s.RestoreRevision(testContext, "author", entry.ID, old, entry.Revision, ID())
	if err != nil {
		t.Fatalf("an old version cannot be restored after its files were deleted: %v", err)
	}
	if entry.Title != "Old" || entry.CoverMediaID != "" || len(entry.MediaIDs) != 1 || entry.MediaIDs[0] != files["kept"].ID {
		t.Fatalf("restored = %q cover %q media %v", entry.Title, entry.CoverMediaID, entry.MediaIDs)
	}
	// Its text still shows the deleted file, which must not block editing it.
	in.CoverMediaID = ""
	for _, coalesce := range []bool{false, true} {
		in.Title = fmt.Sprintf("Edited, coalesce %v", coalesce)
		if coalesce {
			entry, err = s.AutosaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID())
		} else {
			entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID())
		}
		if err != nil || entry.Title != in.Title || len(entry.MediaIDs) != 1 {
			t.Fatalf("saving the restored text (coalesce %v): %v %v", coalesce, entry.MediaIDs, err)
		}
	}
	var missing *MediaMissingError
	for name, change := range map[string]func(*EntryInput){
		"body":        func(in *EntryInput) { in.Translations = nil },
		"translation": func(in *EntryInput) { in.Body = "text" },
	} {
		draft := in
		change(&draft)
		if entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, draft, ID()); err != nil {
			t.Fatal(err)
		}
		if _, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID()); !errors.As(err, &missing) || len(missing.IDs) != 1 || missing.IDs[0] != files["gone"].ID {
			t.Fatalf("published a deleted file in the %s: %v", name, err)
		}
	}
	// Another site's file is not ours to miss, and ours may come back.
	in.Body, in.Translations = "![other](https://other.example/media/"+files["gone"].ID+"/f.png)", nil
	if entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID()); err != nil {
		t.Fatal(err)
	}
	if entry, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID()); err != nil {
		t.Fatalf("publishing another site's image: %v", err)
	}
	in.Body = "![back](/media/" + files["gone"].ID + "/f.png)"
	if entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID()); err != nil {
		t.Fatal(err)
	}
	if err = s.AddMedia(testContext, "author", files["gone"]); err != nil {
		t.Fatal(err)
	}
	if entry, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID()); err != nil || !slices.Contains(entry.MediaIDs, files["gone"].ID) {
		t.Fatalf("publishing a file that came back: %v %v", entry.MediaIDs, err)
	}
	if public, err := s.MediaPublic(testContext, files["gone"].ID); err != nil || !public {
		t.Fatalf("readers cannot get the file that came back: %v", err)
	}
	in.Body, in.Translations = "![kept](/media/"+files["kept"].ID+")", nil
	if entry, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID()); err != nil {
		t.Fatal(err)
	}
	if entry, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID()); err != nil || entry.Status != "published" {
		t.Fatalf("publishing after replacing the file: %v", err)
	}
}

func TestImportRefusesToLoseCurrentCovers(t *testing.T) {
	s := testStore(t)
	add := func(name string) string {
		m := Media{ID: ID(), StorageKey: name, Name: name + ".png", MIME: "image/png", Size: 10, Checksum: name}
		if err := s.AddMedia(testContext, "author", m); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	publishedCover, workingCover := add("published-cover"), add("working-cover")
	in := input("In use")
	in.CoverMediaID = publishedCover
	entry, err := s.CreateEntry(testContext, "author", in, ID())
	if err != nil {
		t.Fatal(err)
	}
	if entry, err = s.PublishEntry(testContext, "author", entry.ID, entry.Revision, ID()); err != nil {
		t.Fatal(err)
	}
	in.CoverMediaID = workingCover
	if _, err = s.SaveEntry(testContext, "author", entry.ID, entry.Revision, in, ID()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.ExportSnapshot(testContext, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, lost := range map[string]string{"published cover": publishedCover, "working cover": workingCover} {
		damaged := snapshot
		damaged.Media = slices.DeleteFunc(slices.Clone(snapshot.Media), func(m Media) bool { return m.ID == lost })
		damaged.Checksum = ""
		damaged.Checksum = ContentFingerprint(damaged)
		var missing *MediaMissingError
		if _, err := testStore(t).ImportSnapshot(testContext, damaged); !errors.As(err, &missing) || missing.IDs[0] != lost {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := testStore(t).ImportSnapshot(testContext, snapshot); err != nil {
		t.Errorf("the complete snapshot: %v", err)
	}
}
