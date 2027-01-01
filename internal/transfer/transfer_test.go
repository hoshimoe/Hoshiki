package transfer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

var testContext = context.Background()

type fixture struct {
	db          *store.Store
	cfg         config.Config
	entry       store.Entry
	member      string
	publicMedia store.Media
}

func prepare(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults()
	cfg.DatabasePath = filepath.Join(root, "site.db")
	cfg.MediaDir = filepath.Join(root, "media")
	if err := os.Mkdir(cfg.MediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(cfg.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = db.Migrate(); err != nil {
		t.Fatal(err)
	}
	member, err := db.ResolveMember(testContext, "https://id.example", "member-subject", "Reader")
	if err != nil {
		t.Fatal(err)
	}
	addMedia := func(name, content string) store.Media {
		id := store.ID()
		sum := sha256.Sum256([]byte(content))
		media := store.Media{ID: id, StorageKey: id, Name: name, MIME: "text/plain", Size: int64(len(content)), Checksum: hex.EncodeToString(sum[:]), CreatedAt: time.Now(), CreatedBy: member}
		if err := os.WriteFile(filepath.Join(cfg.MediaDir, id), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := db.AddMedia(testContext, member, media); err != nil {
			t.Fatal(err)
		}
		return media
	}
	publicMedia := addMedia("public.txt", "public-media-bytes")
	privateMedia := addMedia("private.txt", "private-media-bytes")
	input := store.EntryInput{Slug: "public-entry", Title: "Public title", Body: "Published body", Format: "markdown", Visibility: "public", AllowComments: true, AllowFeed: true, MediaIDs: []string{publicMedia.ID}}
	entry, err := db.CreateEntry(testContext, member, input, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err = db.PublishEntry(testContext, member, entry.ID, entry.Revision, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AddComment(testContext, member, store.CommentInput{EntryID: entry.ID, Body: "Published comment", AuthorName: "Reader"}, store.ID()); err != nil {
		t.Fatal(err)
	}
	input.Title, input.Body, input.MediaIDs = "Private draft title", "Never-published secret draft", []string{privateMedia.ID}
	entry, err = db.SaveEntry(testContext, member, entry.ID, entry.Revision, input, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	input.Slug, input.Title, input.Body, input.Visibility = "private-entry", "Private entry", "Private-only content", "private"
	if _, err = db.CreateEntry(testContext, member, input, store.ID()); err != nil {
		t.Fatal(err)
	}
	_, err = db.DB().Exec(`INSERT INTO auth_sessions VALUES('old-session','reader','https://identity.example','subject','Reader','csrf','old-access-token',1,1,2); INSERT INTO auth_flows VALUES('old-flow','binding','old-code-verifier',2)`)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{db: db, cfg: cfg, entry: entry, member: member, publicMedia: publicMedia}
}

func readJSON(t *testing.T, path string, result any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, result); err != nil {
		t.Fatal(err)
	}
}

func TestExportScopesAndNativeRoundTrip(t *testing.T) {
	f := prepare(t)
	if err := f.db.RestrictMember(testContext, "moderator-marker", f.member, "reason-marker", time.Time{}); err != nil {
		t.Fatal(err)
	}
	publicDir := filepath.Join(t.TempDir(), "public")
	m, err := Create(testContext, f.db, f.cfg, publicDir, "export", "public")
	if err != nil {
		t.Fatal(err)
	}
	if m.Entries != 1 || m.Comments != 1 || m.Media != 1 {
		t.Fatalf("public counts %#v", m)
	}
	var public store.Snapshot
	readJSON(t, filepath.Join(publicDir, "content.json"), &public)
	if public.Entries[0].Body != "Published body" || len(public.Revisions) != 1 || len(public.Members) != 0 || public.Comments[0].MemberID != "" {
		t.Fatalf("public projection leaked: %#v", public)
	}
	data, _ := os.ReadFile(filepath.Join(publicDir, "content.json"))
	for _, secret := range []string{"Never-published", "Private-only", "member-subject", "old-access-token", "old-code-verifier", f.member, "moderator-marker", "reason-marker"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("public export contains %q", secret)
		}
	}
	if _, err = os.Stat(filepath.Join(publicDir, "hoshiki.db")); !os.IsNotExist(err) {
		t.Fatal("content export retained database")
	}
	publicDB, err := store.Open(filepath.Join(t.TempDir(), "public-import.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer publicDB.Close()
	if err = publicDB.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err = publicDB.ImportSnapshot(testContext, public); err != nil {
		t.Fatal(err)
	}
	publicEntry, err := publicDB.Entry(testContext, f.entry.ID, true)
	if err != nil || publicEntry.Body != "Published body" {
		t.Fatalf("public export roundtrip %q %v", publicEntry.Body, err)
	}
	privateDir := filepath.Join(t.TempDir(), "private")
	m, err = Create(testContext, f.db, f.cfg, privateDir, "export", "private")
	if err != nil {
		t.Fatal(err)
	}
	var private store.Snapshot
	readJSON(t, filepath.Join(privateDir, "content.json"), &private)
	if m.Entries != 2 || m.Media != 2 || len(private.Revisions) != 3 || len(private.Members) != 1 || private.Comments[0].MemberID != f.member {
		t.Fatalf("private projection incomplete: %#v", private)
	}
	destination, err := store.Open(filepath.Join(t.TempDir(), "import.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err = destination.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err = destination.ImportSnapshot(testContext, private); err != nil {
		t.Fatal(err)
	}
	entry, err := destination.Entry(testContext, f.entry.ID, true)
	if err != nil || entry.Body != "Published body" {
		t.Fatalf("published roundtrip %q %v", entry.Body, err)
	}
	entry, err = destination.Entry(testContext, f.entry.ID, false)
	if err != nil || entry.Body != "Never-published secret draft" {
		t.Fatalf("working roundtrip %q %v", entry.Body, err)
	}
	member, err := destination.ResolveMember(testContext, "https://id.example", "member-subject", "Renamed reader")
	if err != nil || member != f.member {
		t.Fatalf("member identity changed %q %v", member, err)
	}
	access, err := destination.CanComment(testContext, member)
	if err != nil || access.CanComment || !access.Restricted || !access.Until.IsZero() || access.Reason != "reason-marker" {
		t.Fatalf("private import lost the permanent restriction: %+v, %v", access, err)
	}
}

func TestBackupRestoreClearsAuthentication(t *testing.T) {
	f := prepare(t)
	f.cfg.HomePageSize = 13
	if _, err := f.db.SetNotificationPreferences(testContext, "reader", "reader@example.test", true, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup")
	if _, err := Create(testContext, f.db, f.cfg, backup, "backup", "private"); err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	readJSON(t, filepath.Join(backup, "site.json"), &settings)
	if settings["home_page_size"] != float64(13) {
		t.Fatal("backup omitted configured home page size")
	}
	backupBytes, err := os.ReadFile(filepath.Join(backup, "hoshiki.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"old-access-token", "old-code-verifier"} {
		if bytes.Contains(backupBytes, []byte(token)) {
			t.Fatalf("backup retains deleted authentication secret %q", token)
		}
	}
	restored := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(testContext, backup, restored); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(restored, "hoshiki.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prefs, err := db.NotificationPreferences(testContext, "reader")
	if err != nil || prefs.Email != "reader@example.test" || prefs.PendingVerification || prefs.Replies {
		t.Fatalf("restored notification preferences %#v %v", prefs, err)
	}
	var queued int
	if err = db.DB().QueryRow("SELECT count(*) FROM notification_outbox WHERE status IN ('pending','sending')").Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("restored historical email queue %d %v", queued, err)
	}
	for _, table := range []string{"auth_sessions", "auth_flows"} {
		var count int
		if err = db.DB().QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("restored %s count=%d err=%v", table, count, err)
		}
		if err = f.db.DB().QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("live %s changed count=%d err=%v", table, count, err)
		}
	}
	entry, err := db.Entry(testContext, f.entry.ID, true)
	if err != nil || entry.Body != "Published body" {
		t.Fatalf("restore body %q %v", entry.Body, err)
	}
	body, err := os.ReadFile(filepath.Join(restored, "media", f.publicMedia.StorageKey))
	if err != nil || string(body) != "public-media-bytes" {
		t.Fatalf("restore media %q %v", body, err)
	}
}

func TestRestoreRejectsTamperingAndUnsafePaths(t *testing.T) {
	for _, scenario := range []string{"tamper", "../escape", "media/../escape", "/absolute", "media/a/b", "media/a\\b", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			f := prepare(t)
			backup := filepath.Join(t.TempDir(), "backup")
			manifest, err := Create(testContext, f.db, f.cfg, backup, "backup", "private")
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "tamper" {
				if err = os.WriteFile(filepath.Join(backup, "media", f.publicMedia.StorageKey), []byte("tampered"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				file := manifest.Files[0]
				if scenario != "duplicate" {
					file.Path = scenario
				}
				manifest.Files = append(manifest.Files, file)
				if err = writeJSON(filepath.Join(backup, "manifest.json"), manifest); err != nil {
					t.Fatal(err)
				}
			}
			destination := filepath.Join(t.TempDir(), "restore")
			if _, err = Restore(testContext, backup, destination); err == nil {
				t.Fatal("accepted corrupted or unsafe backup")
			}
			if _, err = os.Stat(destination); !os.IsNotExist(err) {
				t.Fatal("failed restore published a destination")
			}
		})
	}
}

func TestExistingDestinationAndInvalidScopes(t *testing.T) {
	f := prepare(t)
	destination := t.TempDir()
	sentinel := filepath.Join(destination, "existing")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(testContext, f.db, f.cfg, destination, "export", "private"); err == nil {
		t.Fatal("overwrote destination")
	}
	if body, _ := os.ReadFile(sentinel); string(body) != "keep" {
		t.Fatal("existing file changed")
	}
	for _, options := range [][2]string{{"backup", "public"}, {"unknown", "private"}, {"export", "unknown"}} {
		if _, err := Create(testContext, f.db, f.cfg, filepath.Join(t.TempDir(), "new"), options[0], options[1]); err == nil {
			t.Fatal("accepted invalid options")
		}
	}
	backup := filepath.Join(t.TempDir(), "backup")
	if _, err := Create(testContext, f.db, f.cfg, backup, "backup", "private"); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(testContext, backup, destination); err == nil {
		t.Fatal("restore overwrote destination")
	}
}

func TestPublishingDoesNotReplaceEmptyDestination(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, "stage")
	destination := filepath.Join(root, "existing")
	for _, path := range []string{stage, destination} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := publishDirectory(stage, destination); err == nil {
		t.Fatal("replaced an existing empty destination")
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("failed publication lost staging directory: %v", err)
	}
}

func TestRestoreRejectsSymlinkMediaDirectory(t *testing.T) {
	f := prepare(t)
	backup := filepath.Join(t.TempDir(), "backup")
	if _, err := Create(testContext, f.db, f.cfg, backup, "backup", "private"); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(backup, "media")
	outside := filepath.Join(t.TempDir(), "outside-media")
	if err := os.Rename(media, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, media); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Restore(testContext, backup, filepath.Join(t.TempDir(), "restore")); err == nil {
		t.Fatal("accepted symlink media directory")
	}
}

func TestArchiveCanBeReadAndCancellationStops(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test.txt"), []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := Archive(testContext, root, &output); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	header, err := tr.Next()
	if err != nil || header.Name != "test.txt" {
		t.Fatalf("archive header %v %v", header, err)
	}
	content, _ := io.ReadAll(tr)
	if string(content) != "contents" {
		t.Fatalf("archive content %q", content)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if err = Archive(ctx, root, io.Discard); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("cancellation %v", err)
	}
}

func TestEmoteMediaBackupAndPublicExport(t *testing.T) {
	f := prepare(t)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	id := store.ID()
	sum := sha256.Sum256(encoded.Bytes())
	media := store.Media{ID: id, StorageKey: id + ".png", Name: "face.png", MIME: "image/png", Size: int64(encoded.Len()), Checksum: hex.EncodeToString(sum[:])}
	if err := os.WriteFile(filepath.Join(f.cfg.MediaDir, media.StorageKey), encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	emote, err := f.db.AddEmote(testContext, f.member, false, "Smile", media, store.ID())
	if err != nil {
		t.Fatal(err)
	}
	publicDir := filepath.Join(t.TempDir(), "public")
	if _, err = Create(testContext, f.db, f.cfg, publicDir, "export", "public"); err != nil {
		t.Fatal(err)
	}
	var snapshot store.Snapshot
	readJSON(t, filepath.Join(publicDir, "content.json"), &snapshot)
	if len(snapshot.Emotes) != 1 || snapshot.Emotes[0].OwnerID != "" {
		t.Fatal("public emote export lost or exposed owner")
	}
	if _, err = os.Stat(filepath.Join(publicDir, "media", media.StorageKey)); err != nil {
		t.Fatal("public export omitted active emote media", err)
	}
	backup := filepath.Join(t.TempDir(), "backup")
	if _, err = Create(testContext, f.db, f.cfg, backup, "backup", "private"); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restore")
	if _, err = Restore(testContext, backup, restored); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(restored, "hoshiki.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	row, err := db.Emote(testContext, emote.ID)
	if err != nil || row.OwnerID != f.member || row.Status != "active" {
		t.Fatal("backup lost emote ownership/state", row, err)
	}
	if err = f.db.DeleteEmote(testContext, f.member, emote.ID, store.ID(), false); err != nil {
		t.Fatal(err)
	}
	after := filepath.Join(t.TempDir(), "public-after-delete")
	if _, err = Create(testContext, f.db, f.cfg, after, "export", "public"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(after, "media", media.StorageKey)); !os.IsNotExist(err) {
		t.Fatal("deleted emote media leaked in public export")
	}
}

func TestUnmatchedRestrictionNeedsNativeBackup(t *testing.T) {
	f := prepare(t)
	ctx := t.Context()
	target, err := f.db.ResolveMember(ctx, "https://id.example", "removed-member", "Former reader")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.DeleteMember(ctx, f.member, target, "", store.ID(), true, false); err != nil {
		t.Fatal(err)
	}
	// A delayed moderator action can refer to a member already removed.
	if err = f.db.RestrictMember(ctx, f.member, target, "pending review", time.Time{}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	archive := filepath.Join(root, "backup")
	if _, err = Create(ctx, f.db, f.cfg, archive, "backup", "private"); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(root, "restored")
	if _, err = Restore(ctx, archive, restored); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Open(filepath.Join(restored, "hoshiki.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if got, err := recovered.CanComment(ctx, target); err != nil || !got.Restricted || got.Reason != "pending review" {
		t.Fatalf("native restore lost restriction: %+v %v", got, err)
	}
	public := filepath.Join(root, "public")
	if _, err = Create(ctx, f.db, f.cfg, public, "export", "public"); err != nil {
		t.Fatal(err)
	}
	portable := filepath.Join(root, "private")
	if _, err = Create(ctx, f.db, f.cfg, portable, "export", "private"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("exported a restriction without a member: %v", err)
	}
	if _, err := os.Stat(portable); !os.IsNotExist(err) {
		t.Fatalf("published invalid private export: %v", err)
	}
	if err = f.db.UnrestrictMember(ctx, f.member, target); err != nil {
		t.Fatal(err)
	}
	if _, err = Create(ctx, f.db, f.cfg, portable, "export", "private"); err != nil {
		t.Fatalf("retry after resolving the restriction: %v", err)
	}
}
