package migration

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestTypechoStickerMigrationKeepsChronologyAndCanRepeat(t *testing.T) {
	db := openStore(t)
	ctx := t.Context()
	entry, err := db.CreateEntry(ctx, "owner", store.EntryInput{Title: "Fixture", Slug: "fixture", Body: "Post", AllowComments: true}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(ctx, "owner", entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	const body = "Before ::ys:安详:: and @(滑稽) and #(unknown) after."
	legacy, err := db.AddComment(ctx, "legacy", store.CommentInput{EntryID: entry.ID, Body: body}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	modern, err := db.AddComment(ctx, "modern", store.CommentInput{EntryID: entry.ID, Body: body}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().ExecContext(ctx, "UPDATE comments SET legacy_id='42' WHERE id=?", legacy.ID); err != nil {
		t.Fatal(err)
	}
	paoOnly, err := db.AddComment(ctx, "legacy-other", store.CommentInput{EntryID: entry.ID, Body: "Only @(滑稽)"}, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB().ExecContext(ctx, "UPDATE comments SET legacy_id='43' WHERE id=?", paoOnly.ID); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	var imageData bytes.Buffer
	if err = png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "face.png"), imageData.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(imageData.Bytes())
	file := typechoEmoteAsset{File: "face.png", Size: int64(imageData.Len()), SHA256: hex.EncodeToString(hash[:])}
	ys, paopao := file, file
	ys.Token, ys.Label = "::ys:安详::", "安详"
	paopao.Token, paopao.Label = "@(滑稽)", "滑稽"
	source := filepath.Join(root, "manifest.json")
	manifest, _ := json.Marshal(map[string]any{"version": 1, "packs": []typechoEmotePack{
		{ID: "ys", Name: "原神", Items: []typechoEmoteAsset{ys}},
		{ID: "tieba", Name: "貼吧", Items: []typechoEmoteAsset{paopao}},
	}})
	if err = os.WriteFile(source, manifest, 0600); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(root, "media")
	dry, err := MigrateTypechoEmotes(ctx, db, source, media, false)
	if err != nil || dry.Applied || dry.Packs != 2 || dry.Rewrites != (store.LegacyCommentEmoteReport{Comments: 2, Replaced: 3, Unmatched: 1}) {
		t.Fatal(dry, err)
	}
	if _, err = os.Stat(media); !os.IsNotExist(err) {
		t.Fatal("inspection created media")
	}
	applied, err := MigrateTypechoEmotes(ctx, db, source, media, true)
	if err != nil || !applied.Applied || applied.Rewrites != dry.Rewrites {
		t.Fatal(applied, err)
	}
	restored, err := db.Comment(ctx, legacy.ID)
	if err != nil || !restored.CreatedAt.Equal(legacy.CreatedAt) || !restored.UpdatedAt.Equal(legacy.UpdatedAt) ||
		restored.Revision != legacy.Revision+1 || restored.Status != legacy.Status || !strings.Contains(restored.Body, "#(unknown)") {
		t.Fatal("legacy comment metadata or unresolved token changed", restored, err)
	}
	parts, err := db.RenderEmoteParts(ctx, restored.Body)
	if err != nil || len(parts) != 5 || parts[1].Emote == nil || parts[1].Emote.Label != "安详" || parts[3].Emote == nil || parts[3].Emote.Label != "滑稽" {
		t.Fatal("body does not use Hoshiki sticker references", parts, err)
	}
	if unchanged, err := db.Comment(ctx, modern.ID); err != nil || unchanged.Body != body || unchanged.Revision != modern.Revision {
		t.Fatal("current comment was migrated", err)
	}
	repeated, err := MigrateTypechoEmotes(ctx, db, source, media, true)
	if err != nil || repeated.Rewrites.Comments != 0 || repeated.Rewrites.Replaced != 0 || repeated.Rewrites.Unmatched != 1 {
		t.Fatal(repeated, err)
	}
	if emotes, count, err := db.ListEmotes(ctx, "", false, 1, 100); err != nil || count != 2 {
		t.Fatal("duplicate sticker on retry", count, err)
	} else {
		for _, e := range emotes {
			if !e.SiteOwned {
				t.Fatalf("migrated Typecho sticker must be site-owned: %#v", e)
			}
		}
	}
	packs, err := db.ListEmotePacks(ctx, "owner", true)
	if err != nil {
		t.Fatal("list site emote packs failed", err)
	}
	wantPacks := map[string]int{"原神": 1, "貼吧": 1}
	gotPacks := map[string]int{}
	for _, p := range packs {
		if !p.IsDefault {
			gotPacks[p.Name] = p.Count
		}
	}
	if len(gotPacks) != len(wantPacks) || gotPacks["原神"] != 1 || gotPacks["貼吧"] != 1 {
		t.Fatalf("unexpected site emote packs: got %#v want %#v", gotPacks, wantPacks)
	}
}
