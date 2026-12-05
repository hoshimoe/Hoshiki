package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func emoteMedia() Media {
	return Media{ID: ID(), StorageKey: ID(), Name: "face.png", MIME: "image/png", Size: 10, Checksum: "content"}
}

func TestEmoteOwnershipPartsAndExport(t *testing.T) {
	s := testStore(t)
	key := ID()
	media := emoteMedia()
	emote, err := s.AddEmote(testContext, "reader", false, "笑臉", media, key)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.AddEmote(testContext, "reader", false, "笑臉", emoteMedia(), key)
	if err != nil || retry.ID != emote.ID {
		t.Fatal("duplicate upload", retry, err)
	}
	if _, err = s.AddEmote(testContext, "reader", false, "其他", emoteMedia(), key); !errors.Is(err, ErrConflict) {
		t.Fatal("payload conflict missed", err)
	}
	if public, err := s.MediaPublic(testContext, media.ID); err != nil || !public {
		t.Fatal("active emote is not public", public, err)
	}
	e := published(t, s)
	comment, err := s.AddComment(testContext, "reader", CommentInput{EntryID: e.ID, Body: "Hello :emote_" + emote.ID + ": world"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(comment.BodyParts) != 3 || comment.BodyParts[1].Emote == nil || comment.BodyParts[1].Emote.ID != emote.ID {
		t.Fatal("unsafe or missing body parts", comment.BodyParts)
	}
	publicExport, err := s.ExportSnapshot(testContext, true)
	if err != nil || len(publicExport.Emotes) != 1 || len(publicExport.Media) != 1 || publicExport.Emotes[0].OwnerID != "" {
		t.Fatal("public emote export", publicExport, err)
	}
	privateExport, err := s.ExportSnapshot(testContext, false)
	if err != nil {
		t.Fatal(err)
	}
	target := testStore(t)
	if _, err = target.ImportSnapshot(testContext, privateExport); err != nil {
		t.Fatal("emote roundtrip", err)
	}
	if restored, err := target.Emote(testContext, emote.ID); err != nil || restored.OwnerID != "reader" || restored.MediaID != media.ID {
		t.Fatal(restored, err)
	}
	if err = s.DeleteEmote(testContext, "other", emote.ID, ID(), false); !errors.Is(err, ErrForbidden) {
		t.Fatal("foreign emote deletion", err)
	}
	if err = s.DeleteEmote(testContext, "reader", emote.ID, ID(), false); err != nil {
		t.Fatal(err)
	}
	parts, err := s.RenderEmoteParts(testContext, comment.Body)
	if err != nil || len(parts) != 3 || parts[1].Emote != nil || !strings.Contains(parts[1].Text, "已移除") {
		t.Fatal("deleted emote did not become text", parts, err)
	}
	if public, err := s.MediaPublic(testContext, media.ID); err != nil || public {
		t.Fatal("deleted emote retained public media grant", public, err)
	}
}

func TestEmoteRateLimitCountsDeletedUploads(t *testing.T) {
	s := testStore(t)
	var first Emote
	for range 5 {
		e, err := s.AddEmote(testContext, "reader", false, "face", emoteMedia(), ID())
		if err != nil {
			t.Fatal(err)
		}
		if first.ID == "" {
			first = e
		}
	}
	if err := s.DeleteEmote(testContext, "reader", first.ID, ID(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddEmote(testContext, "reader", false, "face", emoteMedia(), ID()); !errors.Is(err, ErrRateLimited) {
		t.Fatal("deletion bypassed limit", err)
	}
	if _, err := s.db.Exec("UPDATE emotes SET created_at=?", stamp(time.Now().Add(-2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddEmote(testContext, "reader", false, "face", emoteMedia(), ID()); err != nil {
		t.Fatal("minute window not reset", err)
	}
}

func TestEmotePackNamesValidateAndReplayByScope(t *testing.T) {
	s := testStore(t)
	key := ID()
	name, err := s.SetEmotePackName(testContext, "admin", true, "  本站精選  ", key)
	if err != nil || name != "本站精選" {
		t.Fatal("pack name was not normalized", name, err)
	}
	if repeated, err := s.SetEmotePackName(testContext, "admin", true, "本站精選", key); err != nil || repeated != name {
		t.Fatal("pack rename retry changed its result", repeated, err)
	}
	if _, err := s.SetEmotePackName(testContext, "admin", false, "本站精選", key); !errors.Is(err, ErrConflict) {
		t.Fatal("idempotency key was reused across site/personal scope", err)
	}
	for _, invalid := range []string{"", "   ", "名稱\n控制字元", strings.Repeat("貓", 65)} {
		if _, err := s.SetEmotePackName(testContext, "reader", false, invalid, ID()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid name %q accepted: %v", invalid, err)
		}
	}
}

func TestEmotePackPublicAndPrivateSnapshotPortability(t *testing.T) {
	s := testStore(t)
	for _, pack := range []struct {
		owner, name string
		site        bool
	}{
		{"admin", "本站精選", true},
		{"admin", "站長私房", false},
		{"reader", "讀者貓咪包", false},
		{"empty-reader", "尚未上傳的包", false},
	} {
		if _, err := s.SetEmotePackName(testContext, pack.owner, pack.site, pack.name, ID()); err != nil {
			t.Fatal(err)
		}
	}
	type expectedEmote struct {
		owner, name string
		site        bool
	}
	expected := map[string]expectedEmote{}
	for _, upload := range []expectedEmote{
		{"admin", "本站精選", true}, {"admin", "站長私房", false}, {"reader", "讀者貓咪包", false},
	} {
		emote, err := s.AddEmote(testContext, upload.owner, upload.site, "可攜貼圖", emoteMedia(), ID())
		if err != nil {
			t.Fatal(err)
		}
		expected[emote.ID] = upload
	}
	deleted, err := s.AddEmote(testContext, "reader", false, "已刪除貼圖", emoteMedia(), ID())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteEmote(testContext, "reader", deleted.ID, ID(), false); err != nil {
		t.Fatal(err)
	}
	original, _, err := s.ListEmotes(testContext, "", false, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	packIDs := map[string]string{}
	for _, emote := range original {
		packIDs[emote.ID] = emote.PackID
	}
	for _, public := range []bool{true, false} {
		name := "private"
		if public {
			name = "public"
		}
		t.Run(name, func(t *testing.T) {
			snapshot, err := s.ExportSnapshot(testContext, public)
			if err != nil {
				t.Fatal(err)
			}
			wantCount := 4
			if public {
				wantCount = 3
				if len(snapshot.EmotePackNames) != 1 || snapshot.EmotePackNames["site"] != "本站精選" {
					t.Fatal("public metadata leaked private ownership keys", snapshot.EmotePackNames)
				}
			} else if snapshot.EmotePackNames["member:empty-reader"] != "尚未上傳的包" {
				t.Fatal("private export lost an empty pack's editable name", snapshot.EmotePackNames)
			}
			if len(snapshot.Emotes) != wantCount {
				t.Fatal("deleted emote export policy changed", len(snapshot.Emotes), public)
			}
			for _, emote := range snapshot.Emotes {
				if public && emote.OwnerID != "" {
					t.Fatal("public export leaked emote owner", emote.OwnerID)
				}
				if want, ok := expected[emote.ID]; ok {
					if emote.PackName != want.name || emote.PackID != packIDs[emote.ID] || emote.SiteOwned != want.site {
						t.Fatalf("export lost pack identity: %#v", emote)
					}
					if !public && emote.OwnerID != want.owner {
						t.Fatal("private export lost owner", emote)
					}
				}
			}
			target := testStore(t)
			if _, err := target.ImportSnapshot(testContext, snapshot); err != nil {
				t.Fatal("pack import failed", err)
			}
			items, total, err := target.ListEmotes(testContext, "", false, 1, 100)
			if err != nil || total != len(expected) {
				t.Fatal("import changed public active items", items, total, err)
			}
			seenPacks := map[string]bool{}
			for _, emote := range items {
				want, ok := expected[emote.ID]
				if !ok || emote.PackID != packIDs[emote.ID] || emote.PackName != want.name || emote.CanDelete {
					t.Fatalf("import lost independent named public pack: %#v", emote)
				}
				seenPacks[emote.PackID] = true
			}
			if len(seenPacks) != 3 {
				t.Fatal("redacted owners collapsed personal packs", seenPacks)
			}
			for id, want := range expected {
				emote, err := target.Emote(testContext, id)
				if err != nil {
					t.Fatal(err)
				}
				owner := want.owner
				if public {
					owner = ""
				}
				if emote.OwnerID != owner || emote.SiteOwned != want.site {
					t.Fatal("restored ownership does not match export scope", emote)
				}
			}
			if !public {
				for _, scope := range []expectedEmote{{"admin", "本站精選", true}, {"admin", "站長私房", false}, {"reader", "讀者貓咪包", false}} {
					packName, items, total, err := target.EmotePack(testContext, scope.owner, scope.site, 1, 24)
					if err != nil || packName != scope.name || total != 1 || len(items) != 1 || !items[0].CanDelete {
						t.Fatal("private import lost manageable scoped pack", scope, packName, items, total, err)
					}
				}
			}
			reexport, err := target.ExportSnapshot(testContext, true)
			if err != nil || len(reexport.Emotes) != 3 {
				t.Fatal("public re-export failed", err)
			}
			for _, emote := range reexport.Emotes {
				if emote.PackID != packIDs[emote.ID] || emote.PackName != expected[emote.ID].name || emote.OwnerID != "" {
					t.Fatal("pack identity changed on second export", emote)
				}
			}
		})
	}
}
