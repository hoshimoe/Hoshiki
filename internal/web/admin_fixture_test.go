package web

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hoshimoe/hoshiki/internal/auth"
	"github.com/hoshimoe/hoshiki/internal/store"
)

// adminFixtureDir holds the admin pages the browser tests in tools/ load. They
// are rendered by the real handler so that those tests exercise the markup the
// server sends, not a hand-written copy of it.
const adminFixtureDir = "../../tools/fixtures"

// adminFixtureIdentities names the three shapes of admin access the browser
// tests cover: the owner sees every section; an author writes their own entries
// and manages media; a moderator handles comments and members.
var adminFixtureIdentities = []struct{ name, session string }{
	{"owner", "owner"},
	{"author", "author"},
	{"moderator", "moderator"},
}

func TestAdminPageFixtures(t *testing.T) {
	site := newAdminSite(t)
	policy, err := site.db.AccessPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	policy.Roles = append(policy.Roles, store.AccessRole{ID: "author", Name: "Author", Permissions: []string{
		store.PermissionAdminAccess, store.PermissionEntriesCreate, store.PermissionEntriesEditOwn,
		store.PermissionMediaManage, store.PermissionEmotesManage,
	}})
	owner := site.members["owner"]
	if _, err = site.db.SetAccessPolicy(t.Context(), owner, policy.Revision, policy.Roles, policy.DefaultRoleIDs, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	author, err := site.db.ResolveMember(t.Context(), adminSiteProvider, "author", "author")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = site.db.SetMemberRoles(t.Context(), owner, author, 0, []string{"author"}, store.ID(), true); err != nil {
		t.Fatal(err)
	}
	site.s.auth.(*browserFixtureAuth).readers["author"] = auth.Identity{MemberID: author, Issuer: adminSiteProvider, Subject: "author", DisplayName: "author", CSRFToken: "fixture-csrf"}

	update := os.Getenv("HOSHIKI_UPDATE_FIXTURES") == "1"
	for _, identity := range adminFixtureIdentities {
		w := site.get(identity.session, "/admin")
		if w.Code != 200 {
			t.Fatalf("%s: GET /admin = %d", identity.name, w.Code)
		}
		got := strings.ReplaceAll(w.Body.String(), "\r\n", "\n")
		path := filepath.Join(adminFixtureDir, "admin-"+identity.name+".html")
		if update {
			if err := os.MkdirAll(adminFixtureDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v\nRegenerate the admin fixtures with: HOSHIKI_UPDATE_FIXTURES=1 go test ./internal/web -run '^TestAdminPageFixtures$'", identity.name, err)
		}
		if string(want) != got {
			t.Fatalf("%s no longer matches the admin page the server renders (%s)\nRegenerate the admin fixtures with: HOSHIKI_UPDATE_FIXTURES=1 go test ./internal/web -run '^TestAdminPageFixtures$'\nthen review the diff and rerun npm test.\n%s", path, identity.name, firstDifference(string(want), got))
		}
	}
}

// firstDifference shows the first line where two renderings part ways.
func firstDifference(want, got string) string {
	wantLines, gotLines := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(wantLines) || i < len(gotLines); i++ {
		var w, g string
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n  fixture: " + w + "\n  server:  " + g
		}
	}
	return ""
}
