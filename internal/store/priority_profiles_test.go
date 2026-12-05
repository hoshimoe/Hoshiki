package store

import (
	"testing"
	"time"
)

func TestEntryPriorityAndPinningOrdering(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()

	aliceID, err := s.ResolveMember(ctx, "https://idp.example", "alice-sub", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	bobID, err := s.ResolveMember(ctx, "https://idp.example", "bob-sub", "Bob")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.GetMember(ctx, aliceID)
	if err != nil || alice.PublicKey == "" || alice.CreatedAt.IsZero() {
		t.Fatalf("alice member: %#v err=%v", alice, err)
	}
	bob, err := s.GetMember(ctx, bobID)
	if err != nil || bob.PublicKey == "" {
		t.Fatalf("bob member: %#v err=%v", bob, err)
	}

	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	seed := []struct {
		slug     string
		title    string
		authorID string
		author   string
		pinned   int
		priority int
		when     time.Time
	}{
		{"pinned-high", "Pinned High", aliceID, "Alice", 5, -100, base},
		{"pinned-low-hi-prio", "Pinned Low High Prio", bobID, "Bob", 1, 50, base.Add(time.Hour)},
		{"pinned-low-lo-prio", "Pinned Low Low Prio", aliceID, "Alice", 1, -50, base.Add(2 * time.Hour)},
		{"unpinned-hi-prio", "Unpinned High Prio", aliceID, "Alice", 0, 999, base.Add(3 * time.Hour)},
		{"unpinned-zero-newer", "Unpinned Zero Newer", bobID, "Bob", 0, 0, base.Add(5 * time.Hour)},
		{"unpinned-zero-older", "Unpinned Zero Older", bobID, "Bob", 0, 0, base.Add(4 * time.Hour)},
		{"unpinned-neg-prio", "Unpinned Negative Prio", aliceID, "Alice", 0, -10, base.Add(6 * time.Hour)},
	}
	for _, item := range seed {
		in := EntryInput{
			Kind:          "post",
			Slug:          item.slug,
			Title:         item.title,
			Body:          "body " + item.slug,
			Format:        "markdown",
			AuthorName:    item.author,
			Visibility:    "public",
			PublishedAt:   item.when,
			AllowComments: true,
			AllowFeed:     true,
			Pinned:        item.pinned,
			Priority:      item.priority,
		}
		e, err := s.CreateEntry(ctx, item.authorID, in, ID())
		if err != nil {
			t.Fatalf("create %s: %v", item.slug, err)
		}
		if _, err := s.PublishEntry(ctx, item.authorID, e.ID, e.Revision, ID()); err != nil {
			t.Fatalf("publish %s: %v", item.slug, err)
		}
	}

	entries, total, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post"})
	if err != nil || total != len(seed) {
		t.Fatalf("default list: total=%d err=%v", total, err)
	}
	wantOrder := []string{
		"pinned-high",
		"pinned-low-hi-prio",
		"pinned-low-lo-prio",
		"unpinned-hi-prio",
		"unpinned-zero-newer",
		"unpinned-zero-older",
		"unpinned-neg-prio",
	}
	for i, want := range wantOrder {
		if entries[i].Slug != want {
			t.Fatalf("index %d = %q, want %q", i, entries[i].Slug, want)
		}
		if entries[i].AuthorID != "" {
			t.Fatalf("public entry leaked author_id: %q", entries[i].AuthorID)
		}
		if entries[i].AuthorKey == "" {
			t.Fatalf("public entry missing author_key for %s", entries[i].Slug)
		}
	}

	// Filter by author public key.
	aliceEntries, aliceTotal, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post", AuthorKey: alice.PublicKey})
	if err != nil || aliceTotal != 4 || len(aliceEntries) != 4 {
		t.Fatalf("alice entries: total=%d len=%d err=%v", aliceTotal, len(aliceEntries), err)
	}
	for _, entry := range aliceEntries {
		if entry.AuthorKey != alice.PublicKey {
			t.Fatalf("wrong author %q", entry.AuthorKey)
		}
	}

	// Filter by pinned / unpinned.
	pinnedOnly, pinnedTotal, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post", PinnedFilter: "pinned"})
	if err != nil || pinnedTotal != 3 || len(pinnedOnly) != 3 {
		t.Fatalf("pinned filter: total=%d len=%d err=%v", pinnedTotal, len(pinnedOnly), err)
	}
	unpinnedOnly, unpinnedTotal, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post", PinnedFilter: "unpinned"})
	if err != nil || unpinnedTotal != 4 || len(unpinnedOnly) != 4 {
		t.Fatalf("unpinned filter: total=%d len=%d err=%v", unpinnedTotal, len(unpinnedOnly), err)
	}

	// Explicit sort modes.
	newest, _, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post", Sort: "newest"})
	if err != nil || newest[0].Slug != "unpinned-neg-prio" {
		t.Fatalf("newest sort: got %q err=%v", newest[0].Slug, err)
	}
	oldest, _, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post", Sort: "oldest"})
	if err != nil || oldest[0].Slug != "pinned-high" {
		t.Fatalf("oldest sort: got %q err=%v", oldest[0].Slug, err)
	}
	byPriority, _, err := s.ListEntries(ctx, ListOptions{Public: true, Kind: "post", Sort: "priority_desc"})
	if err != nil || byPriority[0].Slug != "unpinned-hi-prio" {
		t.Fatalf("priority_desc sort: got %q err=%v", byPriority[0].Slug, err)
	}

	// Archive supports priority sort + author + pinned filters.
	archivePriority, err := s.PublicArchive(ctx, ListOptions{AuthorKey: alice.PublicKey, PinnedFilter: "pinned"}, "priority", "desc")
	if err != nil || len(archivePriority) != 2 || archivePriority[0].Slug != "pinned-high" || archivePriority[1].Slug != "pinned-low-lo-prio" {
		t.Fatalf("archive priority: %#v err=%v", archivePriority, err)
	}
	if archivePriority[0].Pinned != 5 || archivePriority[0].Priority != -100 || archivePriority[0].AuthorKey != alice.PublicKey {
		t.Fatalf("archive metadata missing: %#v", archivePriority[0])
	}

	// Bounds & reserved slug validation.
	for _, invalid := range []EntryInput{
		{Kind: "post", Slug: "people", Title: "Reserved", Body: "x"},
		{Kind: "post", Slug: "neg-pin", Title: "Neg", Body: "x", Pinned: -1},
		{Kind: "post", Slug: "huge-pin", Title: "Huge", Body: "x", Pinned: 100001},
		{Kind: "post", Slug: "huge-prio", Title: "Huge", Body: "x", Priority: 100001},
		{Kind: "post", Slug: "low-prio", Title: "Low", Body: "x", Priority: -100001},
	} {
		if _, err := s.CreateEntry(ctx, aliceID, invalid, ID()); err != ErrInvalid {
			t.Fatalf("expected ErrInvalid for %#v, got %v", invalid, err)
		}
	}
}

func TestPublicMemberProfileAndCommentsPrivacyIsolation(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()

	aliceID, err := s.ResolveMember(ctx, "https://idp.example", "alice-sub", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	bobID, err := s.ResolveMember(ctx, "https://idp.example", "bob-sub", "Bob")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.GetMember(ctx, aliceID)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.GetMember(ctx, bobID)
	if err != nil {
		t.Fatal(err)
	}

	// Create 1 published public post, 1 draft, 1 post initially public (commented then withdrawn to private) for Alice.
	pubPost, err := s.CreateEntry(ctx, aliceID, EntryInput{Kind: "post", Slug: "alice-public", Title: "Alice Public", Body: "hello", AuthorName: "Alice", Visibility: "public", AllowComments: true}, ID())
	if err != nil {
		t.Fatal(err)
	}
	pubPost, err = s.PublishEntry(ctx, aliceID, pubPost.ID, pubPost.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEntry(ctx, aliceID, EntryInput{Kind: "post", Slug: "alice-draft", Title: "Alice Secret Draft", Body: "secret", AuthorName: "Alice", Visibility: "public", AllowComments: true}, ID()); err != nil {
		t.Fatal(err)
	}
	privPost, err := s.CreateEntry(ctx, aliceID, EntryInput{Kind: "post", Slug: "alice-private", Title: "Alice Private Post", Body: "private", AuthorName: "Alice", Visibility: "public", AllowComments: true}, ID())
	if err != nil {
		t.Fatal(err)
	}
	privPost, err = s.PublishEntry(ctx, aliceID, privPost.ID, privPost.Revision, ID())
	if err != nil {
		t.Fatal(err)
	}

	// Bob comments: 1 published on public post, 1 deleted on public post (backdating cooldown), and 1 on privPost before it becomes private.
	cPub, err := s.AddComment(ctx, bobID, CommentInput{EntryID: pubPost.ID, Body: "Great post!", AuthorName: "Bob"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE comments SET created_at=? WHERE id=?`, stamp(time.Now().Add(-10*time.Minute)), cPub.ID); err != nil {
		t.Fatal(err)
	}
	cDel, err := s.AddComment(ctx, bobID, CommentInput{EntryID: pubPost.ID, Body: "Deleted comment", AuthorName: "Bob"}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeComment(ctx, bobID, cDel.ID, cDel.Revision, "deleted", ID(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE comments SET created_at=? WHERE id=?`, stamp(time.Now().Add(-5*time.Minute)), cDel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment(ctx, bobID, CommentInput{EntryID: privPost.ID, Body: "Comment on private entry", AuthorName: "Bob"}, ID()); err != nil {
		t.Fatal(err)
	}
	// Now make privPost private and re-publish so its comments must disappear from public profiles.
	privPost, err = s.SaveEntry(ctx, aliceID, privPost.ID, privPost.Revision, EntryInput{Kind: "post", Slug: "alice-private", Title: "Alice Private Post", Body: "private", AuthorName: "Alice", Visibility: "private", AllowComments: true}, ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishEntry(ctx, aliceID, privPost.ID, privPost.Revision, ID()); err != nil {
		t.Fatal(err)
	}

	// Public comments list on pubPost: published comment carries Bob's AuthorKey; deleted comment clears AuthorKey!
	listed, _, err := s.ListComments(ctx, pubPost.ID, "", false, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Comment{}
	for _, c := range listed {
		byID[c.ID] = c
	}
	if byID[cPub.ID].AuthorKey != bob.PublicKey || byID[cPub.ID].MemberID != "" {
		t.Fatalf("published comment identity: key=%q member=%q", byID[cPub.ID].AuthorKey, byID[cPub.ID].MemberID)
	}
	if deleted, ok := byID[cDel.ID]; ok && (deleted.AuthorKey != "" || deleted.AuthorName != "" || deleted.Body != "") {
		t.Fatalf("deleted comment leaked identity: %#v", deleted)
	}

	// Alice profile: 1 public post (not draft/private), 0 comments.
	aliceProfile, err := s.PublicMemberProfile(ctx, alice.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if aliceProfile.DisplayName != "Alice" || aliceProfile.PostCount != 1 || aliceProfile.CommentCount != 0 {
		t.Fatalf("alice profile: %#v", aliceProfile)
	}

	// Bob profile: 0 public posts, 1 public comment (deleted & private-entry comments excluded).
	bobProfile, err := s.PublicMemberProfile(ctx, bob.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if bobProfile.DisplayName != "Bob" || bobProfile.PostCount != 0 || bobProfile.CommentCount != 1 {
		t.Fatalf("bob profile: %#v", bobProfile)
	}
	bobComments, bobTotal, err := s.ListPublicMemberComments(ctx, bobProfile.MemberID, 1, 20)
	if err != nil || bobTotal != 1 || len(bobComments) != 1 || bobComments[0].ID != cPub.ID || bobComments[0].EntryTitle != "Alice Public" {
		t.Fatalf("bob public comments: %#v total=%d err=%v", bobComments, bobTotal, err)
	}

	// PublicAuthors lists only Alice (1 public post); AdminAuthors includes Alice (3 posts).
	pubAuthors, err := s.PublicAuthors(ctx)
	if err != nil || len(pubAuthors) != 1 || pubAuthors[0].PublicKey != alice.PublicKey || pubAuthors[0].PostCount != 1 {
		t.Fatalf("public authors: %#v err=%v", pubAuthors, err)
	}
	adminAuthors, err := s.AdminAuthors(ctx, "post")
	if err != nil || len(adminAuthors) != 1 || adminAuthors[0].ID != aliceID || adminAuthors[0].Count != 3 {
		t.Fatalf("admin authors: %#v err=%v", adminAuthors, err)
	}

	// Profile visibility preferences: comments OFF globally and personally by default; posts ON by default.
	policy, err := s.ReadingPolicy(ctx, 7)
	if err != nil || policy.ShowProfileComments {
		t.Fatalf("default ShowProfileComments = %v, want false (err=%v)", policy.ShowProfileComments, err)
	}
	bobPrefs, err := s.ProfilePreferences(ctx, bobID)
	if err != nil || !bobPrefs.ShowPosts || bobPrefs.ShowComments || bobPrefs.CommentsAvailable || !bobPrefs.EffectiveShowPosts || bobPrefs.EffectiveShowComments {
		t.Fatalf("default bob profile prefs: %#v err=%v", bobPrefs, err)
	}
	// Bob hides posts and opts into comments while site still has global profile comments OFF.
	bobPrefs, err = s.SetProfilePreferences(ctx, bobID, ProfilePreferencesInput{ShowPosts: false, ShowComments: true}, ID())
	if err != nil || bobPrefs.ShowPosts || !bobPrefs.ShowComments || bobPrefs.CommentsAvailable || bobPrefs.EffectiveShowPosts || bobPrefs.EffectiveShowComments {
		t.Fatalf("updated bob prefs with global OFF: %#v err=%v", bobPrefs, err)
	}
	// Admin turns global profile comments ON: Bob becomes effective, Alice (default) remains OFF.
	enable := true
	if _, err := s.SetReadingPolicy(ctx, aliceID, ReadingPolicyPatch{ShowProfileComments: &enable}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	bobPrefs, err = s.ProfilePreferences(ctx, bobID)
	if err != nil || !bobPrefs.CommentsAvailable || !bobPrefs.EffectiveShowComments || bobPrefs.EffectiveShowPosts {
		t.Fatalf("bob prefs with global ON: %#v err=%v", bobPrefs, err)
	}
	alicePrefs, err := s.ProfilePreferences(ctx, aliceID)
	if err != nil || !alicePrefs.CommentsAvailable || alicePrefs.ShowComments || alicePrefs.EffectiveShowComments || !alicePrefs.EffectiveShowPosts {
		t.Fatalf("alice default prefs with global ON: %#v err=%v", alicePrefs, err)
	}
	// Admin turns global profile comments OFF again: Bob's effective comment display immediately turns OFF.
	disable := false
	if _, err := s.SetReadingPolicy(ctx, aliceID, ReadingPolicyPatch{ShowProfileComments: &disable}, ID(), 7); err != nil {
		t.Fatal(err)
	}
	bobPrefs, err = s.ProfilePreferences(ctx, bobID)
	if err != nil || bobPrefs.CommentsAvailable || bobPrefs.EffectiveShowComments {
		t.Fatalf("bob prefs after global OFF: %#v err=%v", bobPrefs, err)
	}
	// Update existing member_profile_preferences row to exercise ON CONFLICT DO UPDATE across SQL dialects.
	bobPrefs, err = s.SetProfilePreferences(ctx, bobID, ProfilePreferencesInput{ShowPosts: true, ShowComments: false}, ID())
	if err != nil || !bobPrefs.ShowPosts || bobPrefs.ShowComments || !bobPrefs.EffectiveShowPosts || bobPrefs.EffectiveShowComments {
		t.Fatalf("bob prefs after second upsert: %#v err=%v", bobPrefs, err)
	}
	bobPrefs, err = s.ProfilePreferences(ctx, bobID)
	if err != nil || !bobPrefs.ShowPosts || bobPrefs.ShowComments || !bobPrefs.EffectiveShowPosts || bobPrefs.EffectiveShowComments {
		t.Fatalf("re-read bob prefs after second upsert: %#v err=%v", bobPrefs, err)
	}
}
