package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledEntryLifecycleAndPublicIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "scheduled.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authorID, err := st.ResolveMember(ctx, "https://issuer.example", "owner", "Author")
	if err != nil {
		t.Fatal(err)
	}

	futureTime := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	pastTime := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)

	// Past timestamp cannot be scheduled.
	pastEntry, err := st.CreateEntry(ctx, authorID, EntryInput{
		Kind:        "post",
		Slug:        "past-post",
		Title:       "Past Post",
		Body:        "Body",
		Visibility:  "public",
		PublishedAt: pastTime,
	}, "create-past-01")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ScheduleEntry(ctx, authorID, pastEntry.ID, pastEntry.Revision, "sched-past-01"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ScheduleEntry(past) error = %v, want ErrInvalid", err)
	}

	// Future timestamp schedules cleanly.
	schedEntry, err := st.CreateEntry(ctx, authorID, EntryInput{
		Kind:        "post",
		Slug:        "future-scheduled",
		Title:       "Future Scheduled",
		Body:        "Scheduled body",
		Visibility:  "public",
		PublishedAt: futureTime,
		Taxonomies:  []Taxonomy{{Kind: "tag", Name: "SecretTag", Slug: "secret-tag"}},
	}, "create-future-01")
	if err != nil {
		t.Fatal(err)
	}
	scheduled, err := st.ScheduleEntry(ctx, authorID, schedEntry.ID, schedEntry.Revision, "sched-future-01")
	if err != nil {
		t.Fatalf("ScheduleEntry(future) failed: %v", err)
	}
	if scheduled.Status != "scheduled" || scheduled.PublishedRevisionID != "" {
		t.Fatalf("unexpected scheduled entry state: status=%q pubRev=%q", scheduled.Status, scheduled.PublishedRevisionID)
	}

	// Admin tally and active list include scheduled entry.
	tally, err := st.AdminEntryTally(ctx, "post", "")
	if err != nil {
		t.Fatal(err)
	}
	if tally.Scheduled != 1 || tally.Draft != 1 || tally.Active != 2 || tally.Published != 0 {
		t.Fatalf("unexpected tally: %+v", tally)
	}
	listSched, totalSched, err := st.ListEntries(ctx, ListOptions{Kind: "post", Status: "scheduled", Page: 1, Limit: 20})
	if err != nil || totalSched != 1 || len(listSched) != 1 || listSched[0].ID != scheduled.ID {
		t.Fatalf("ListEntries(status=scheduled) = (%d, %d, %v)", len(listSched), totalSched, err)
	}

	// Scheduled entry must NOT leak to any public query.
	if _, err := st.Entry(ctx, scheduled.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("public Entry(scheduled) = %v, want ErrNotFound", err)
	}
	if _, err := st.FindEntry(ctx, "/posts/future-scheduled", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindEntry(scheduled) = %v, want ErrNotFound", err)
	}
	if pubList, pubTotal, err := st.ListEntries(ctx, ListOptions{Public: true, Kind: "post", Page: 1, Limit: 20}); err != nil || pubTotal != 0 || len(pubList) != 0 {
		t.Fatalf("public ListEntries leaked scheduled entry: %d/%d err=%v", len(pubList), pubTotal, err)
	}
	if arch, err := st.PublicArchive(ctx, ListOptions{Public: true, Kind: "post"}, "date", "desc"); err != nil || len(arch) != 0 {
		t.Fatalf("PublicArchive leaked scheduled entry: %d err=%v", len(arch), err)
	}
	if sm, err := st.PublicSitemap(ctx); err != nil || len(sm) != 0 {
		t.Fatalf("PublicSitemap leaked scheduled entry: %d err=%v", len(sm), err)
	}
	if search, err := st.PublicSearchEntries(ctx); err != nil || len(search) != 0 {
		t.Fatalf("PublicSearchEntries leaked scheduled entry: %d err=%v", len(search), err)
	}
	if pubTax, err := st.Taxonomies(ctx); err != nil || len(pubTax) != 0 {
		t.Fatalf("public Taxonomies leaked scheduled tag: %+v err=%v", pubTax, err)
	}

	// Before due time, PublishDueScheduledEntries publishes nothing.
	early, err := st.PublishDueScheduledEntries(ctx, futureTime.Add(-time.Minute), 10)
	if err != nil || len(early) != 0 {
		t.Fatalf("PublishDueScheduledEntries(early) = %d, %v", len(early), err)
	}

	// At due time, PublishDueScheduledEntries promotes the entry to published.
	promoted, err := st.PublishDueScheduledEntries(ctx, futureTime, 10)
	if err != nil || len(promoted) != 1 || promoted[0].ID != scheduled.ID || promoted[0].Status != "published" {
		t.Fatalf("PublishDueScheduledEntries(due) = %+v, %v", promoted, err)
	}
	// Idempotent: second run publishes nothing.
	again, err := st.PublishDueScheduledEntries(ctx, futureTime.Add(time.Minute), 10)
	if err != nil || len(again) != 0 {
		t.Fatalf("second PublishDueScheduledEntries = %d, %v", len(again), err)
	}

	// Now publicly visible everywhere.
	pubEntry, err := st.FindEntry(ctx, "/posts/future-scheduled", true)
	if err != nil || pubEntry.Title != "Future Scheduled" {
		t.Fatalf("FindEntry after publish = %+v, %v", pubEntry, err)
	}
	// Already published entry cannot be re-scheduled without withdrawing first.
	if _, err := st.ScheduleEntry(ctx, authorID, pubEntry.ID, promoted[0].Revision, "sched-pub-01"); !errors.Is(err, ErrConflict) {
		t.Fatalf("ScheduleEntry(published) = %v, want ErrConflict", err)
	}
}

func TestReadingPolicyFuturePublishPolicy(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	actor, err := st.ResolveMember(ctx, "https://issuer.example", "owner", "Owner")
	if err != nil {
		t.Fatal(err)
	}

	def, err := st.ReadingPolicy(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if def.FuturePublishPolicy != "allow" {
		t.Fatalf("default FuturePublishPolicy = %q, want allow", def.FuturePublishPolicy)
	}

	adminsOnly := "admins_only"
	updated, err := st.SetReadingPolicy(ctx, actor, ReadingPolicyPatch{FuturePublishPolicy: &adminsOnly}, "policy-fpp-1", 7)
	if err != nil || updated.FuturePublishPolicy != "admins_only" {
		t.Fatalf("SetReadingPolicy(admins_only) = %+v, %v", updated, err)
	}

	bogus := "invalid_mode"
	if _, err := st.SetReadingPolicy(ctx, actor, ReadingPolicyPatch{FuturePublishPolicy: &bogus}, "policy-fpp-2", 7); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetReadingPolicy(invalid_mode) = %v, want ErrInvalid", err)
	}
}

func TestPublishDueScheduledEntriesSkipsUnpublishableHead(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "scheduled-skip.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	authorID, err := st.ResolveMember(ctx, "https://issuer.example", "owner", "Author")
	if err != nil {
		t.Fatal(err)
	}

	firstDue := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Second)
	secondDue := firstDue.Add(time.Minute)

	// Schedule the earliest entry with valid content, then introduce a missing media
	// reference (simulating a media deletion or broken edit after scheduling).
	blocked, err := st.CreateEntry(ctx, authorID, EntryInput{
		Kind:        "post",
		Slug:        "blocked-head",
		Title:       "Blocked Head",
		Body:        "Will become unpublishable",
		Visibility:  "public",
		PublishedAt: firstDue,
	}, "create-blocked-01")
	if err != nil {
		t.Fatal(err)
	}
	blocked, err = st.ScheduleEntry(ctx, authorID, blocked.ID, blocked.Revision, "sched-blocked-01")
	if err != nil {
		t.Fatal(err)
	}
	missingID := "0123456789abcdef0123456789abcdef"
	if _, err := st.SaveEntry(ctx, authorID, blocked.ID, blocked.Revision, EntryInput{
		Kind:        "post",
		Slug:        "blocked-head",
		Title:       "Blocked Head",
		Body:        "![missing](/media/" + missingID + "/gone.png)",
		Visibility:  "public",
		PublishedAt: firstDue,
	}, "save-blocked-02"); err != nil {
		t.Fatal(err)
	}

	// Schedule a later valid entry.
	validEntry, err := st.CreateEntry(ctx, authorID, EntryInput{
		Kind:        "post",
		Slug:        "valid-tail",
		Title:       "Valid Tail",
		Body:        "Ready to publish",
		Visibility:  "public",
		PublishedAt: secondDue,
	}, "create-valid-01")
	if err != nil {
		t.Fatal(err)
	}
	validEntry, err = st.ScheduleEntry(ctx, authorID, validEntry.ID, validEntry.Revision, "sched-valid-01")
	if err != nil {
		t.Fatal(err)
	}

	// With limit=1, the unpublishable head must NOT starve the valid later entry.
	promoted, err := st.PublishDueScheduledEntries(ctx, secondDue, 1)
	if err != nil {
		t.Fatalf("PublishDueScheduledEntries returned error: %v", err)
	}
	if len(promoted) != 1 || promoted[0].ID != validEntry.ID || promoted[0].Status != "published" {
		t.Fatalf("expected valid tail %q to be published despite blocked head, got %+v", validEntry.ID, promoted)
	}
	stillBlocked, err := st.Entry(ctx, blocked.ID, false)
	if err != nil || stillBlocked.Status != "scheduled" {
		t.Fatalf("blocked head should remain scheduled, got %+v err=%v", stillBlocked, err)
	}
}
