package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestHomepagePageSizeBoundsAndRetries(t *testing.T) {
	s := testStore(t)
	if size, err := s.HomepagePageSize(testContext, 11); err != nil || size != 11 {
		t.Fatalf("legacy fallback %d %v", size, err)
	}
	if size, err := s.HomepagePageSize(testContext, 0); err != nil || size != 7 {
		t.Fatalf("default fallback %d %v", size, err)
	}
	for _, size := range []int{-1, 0, 31, 100} {
		if err := s.SetHomepagePageSize(testContext, "owner", size, ID()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted page size %d: %v", size, err)
		}
	}
	key := ID()
	if err := s.SetHomepagePageSize(testContext, "owner", 7, key); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHomepagePageSize(testContext, "owner", 7, key); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHomepagePageSize(testContext, "owner", 8, key); !errors.Is(err, ErrConflict) {
		t.Fatalf("different retry accepted: %v", err)
	}
	if err := s.SetHomepagePageSize(testContext, "owner", 9, ID()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHomepagePageSize(testContext, "owner", 7, key); err != nil {
		t.Fatal(err)
	}
	if size, err := s.HomepagePageSize(testContext, 7); err != nil || size != 9 {
		t.Fatalf("old retry reverted latest setting %d %v", size, err)
	}
	for _, public := range []bool{false, true} {
		snapshot, err := s.ExportSnapshot(testContext, public)
		if err != nil || string(snapshot.Settings["home_page_size"]) != "9" {
			t.Fatalf("export %#v %v", snapshot.Settings, err)
		}
	}
}

func TestHomepagePageSizeSnapshotValidation(t *testing.T) {
	for _, raw := range []string{"0", "31", "7.5", `"7"`, "null"} {
		s := testStore(t)
		_, err := s.ImportSnapshot(testContext, Snapshot{Version: 1, Source: "reading", Checksum: "one", Settings: map[string]json.RawMessage{"home_page_size": json.RawMessage(raw)}})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid snapshot setting %s: %v", raw, err)
		}
	}
	s := testStore(t)
	if _, err := s.ImportSnapshot(testContext, Snapshot{Version: 1, Source: "legacy", Checksum: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if size, err := s.HomepagePageSize(testContext, 7); err != nil || size != 7 {
		t.Fatalf("legacy import %d %v", size, err)
	}
	if _, err := s.ImportSnapshot(testContext, Snapshot{Version: 1, Source: "reading", Checksum: "one", Settings: map[string]json.RawMessage{"home_page_size": json.RawMessage("30")}}); err != nil {
		t.Fatal(err)
	}
	if size, err := s.HomepagePageSize(testContext, 7); err != nil || size != 30 {
		t.Fatalf("imported setting %d %v", size, err)
	}
}
