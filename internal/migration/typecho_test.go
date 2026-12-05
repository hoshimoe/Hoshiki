package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/store"
)

func TestFriendsBecomeStructuredRecordsWithoutDuplicatePageList(t *testing.T) {
	source, media := fixture(t)
	data, _, err := Load(source)
	if err != nil {
		t.Fatal(err)
	}
	data.Links = []Link{{ID: 1, Name: "One &amp; Two", URL: "https://example.test/one", Sort: "Friends", Image: "https://example.test/avatar.png", Description: "Configured card", State: 1, Order: 3}, {ID: 2, Name: "Hidden", URL: "https://example.test/hidden", State: 0}}
	data.Contents = append(data.Contents, Content{CID: 7, Title: "Links", Slug: "links", Text: "<!--markdown-->Introduction", Type: "page", Status: "publish", Created: 1600000000, Modified: 1600000001, Template: "link_modern.php"})
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(source, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	report, err := Apply(context.Background(), s, source, media)
	if err != nil || report.Friends != 2 || report.Import.Friends != 2 {
		t.Fatal(report, err)
	}
	if _, err = Verify(context.Background(), s, source, media); err != nil {
		t.Fatal(err)
	}
	entry, err := s.Entry(context.Background(), store.LegacyID(data.Source, "entry", "7"), false)
	if err != nil || strings.Contains(entry.Body, "friend-links") || strings.Contains(string(entry.LegacyMetadata), "friend_links") {
		t.Fatal("new page contains duplicate friend data", entry, err)
	}
	public, err := s.PublicFriends(context.Background(), store.FriendListOptions{})
	if err != nil || public.Total != 1 || public.Items[0].Name != "One & Two" {
		t.Fatal(public, err)
	}
}

func fixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	body := []byte("sample-image-bytes")
	sum := sha256.Sum256(body)
	if err := os.MkdirAll(filepath.Join(root, "source", "usr", "uploads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source", "usr", "uploads", "image.png"), body, 0600); err != nil {
		t.Fatal(err)
	}
	input := Source{Format: "hoshiki.typecho/v1", Source: "https://blog.example.test", TypechoVersion: "1.3.0", CapturedAt: 1700000000,
		Contents: []Content{{CID: 1, Title: "Published", Slug: "published", Text: "<!--markdown-->Hi ![image](/usr/uploads/image.png)", Type: "post", Status: "publish", Created: 1600000000, Modified: 1600000100, AllowComment: 1, AllowFeed: 1}, {CID: 2, Title: "Private draft", Slug: "private-draft", Text: "<!--markdown-->hidden", Type: "post_draft", Status: "publish", Created: 1600000000, Modified: 1600000001}},
		Comments: []Comment{{COID: 3, CID: 1, Author: "Visitor", Text: "hello", Status: "approved", Type: "comment", Created: 1600000200}, {COID: 4, CID: 1, Parent: 3, Author: "Other", Text: "pending", Status: "waiting", Type: "comment", Created: 1600000300}},
		Files:    []File{{Path: "usr/uploads/image.png", Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}}, Metas: []Meta{{MID: 5, Name: "unused", Slug: "unused", Type: "tag"}}}
	data, _ := json.Marshal(input)
	path := filepath.Join(root, "typecho.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path, filepath.Join(root, "media")
}
func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err = s.Migrate(); err != nil {
		t.Fatal(err)
	}
	return s
}
func TestImportReconcileAndRepeat(t *testing.T) {
	source, media := fixture(t)
	s := openStore(t)
	ctx := context.Background()
	report, err := Apply(ctx, s, source, media)
	if err != nil {
		t.Fatal(err)
	}
	if report.Published != 1 || report.Drafts != 1 || report.Entries != 2 || report.Comments != 2 || report.Files != 1 {
		t.Fatalf("bad counts: %+v", report)
	}
	if _, err = Verify(ctx, s, source, media); err != nil {
		t.Fatal(err)
	}
	second, err := Apply(ctx, s, source, media)
	if err != nil {
		t.Fatal(err)
	}
	if second.Import.Skipped != 5 {
		t.Fatalf("not idempotent: %+v", second)
	}
	public, total, err := s.ListEntries(ctx, store.ListOptions{Public: true, Page: 1, Limit: 20})
	if err != nil || total != 1 || len(public) != 1 {
		t.Fatalf("public leak: %v %v", total, err)
	}
	comments, total, err := s.ListComments(ctx, public[0].ID, "", false, 1, 20)
	if err != nil || total != 1 || len(comments) != 1 {
		t.Fatalf("comment leak: %v %v", total, err)
	}
}
func TestRejectCorruptMediaAndUnsafePaths(t *testing.T) {
	source, media := fixture(t)
	s := openStore(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(source), "source/usr/uploads/image.png"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), s, source, media); err == nil {
		t.Fatal("corrupt media accepted")
	}
	if _, err := safePath(t.TempDir(), "../outside"); err == nil {
		t.Fatal("traversal accepted")
	}
}

func TestLegacyTextFlagsAndTaxonomyIdentity(t *testing.T) {
	source, _ := fixture(t)
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	var input map[string]any
	if err = json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	entry := input["contents"].([]any)[0].(map[string]any)
	entry["title"] = "One &amp; &lt;Two&gt;"
	entry["allowComment"] = "1"
	entry["allowFeed"] = "0"
	input["metas"] = []any{
		map[string]any{"mid": 1, "type": "tag", "slug": "same", "name": "One &amp; Two"},
		map[string]any{"mid": 2, "type": "tag", "slug": "same", "name": "Legacy"},
	}
	data, _ = json.Marshal(input)
	if err = os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := Plan(source)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Snapshot.Entries[0].Title != "One & <Two>" || !plan.Snapshot.Entries[0].AllowComments || plan.Snapshot.Entries[0].AllowFeed {
		t.Fatal("legacy plain text or string flags changed meaning")
	}
	if plan.Snapshot.Taxonomies[0].Slug != "same" || plan.Snapshot.Taxonomies[1].Slug != "same-legacy-2" || plan.Snapshot.Taxonomies[0].Name != "One & Two" {
		t.Fatal("taxonomy identity or display text changed")
	}
}
