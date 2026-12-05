package store

import (
	"database/sql/driver"
	"errors"
	"testing"
)

func TestReplacementConnectionPreservesDatabasePolicy(t *testing.T) {
	s := testStore(t)
	if s.Driver() != "sqlite" {
		t.Skip("SQLite connection pragma regression")
	}
	entry := published(t, s)
	conn, err := s.db.Conn(testContext)
	if err != nil {
		t.Fatal(err)
	}
	// A failed or cancelled transaction can cause database/sql to discard its
	// connection. Exercise the replacement without depending on timing.
	if err = conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("discard connection: %v", err)
	}
	conn.Close()
	for _, policy := range []struct {
		name string
		want string
	}{
		{"foreign_keys", "1"},
		{"busy_timeout", "5000"},
		{"journal_mode", "wal"},
		{"synchronous", "2"},
	} {
		var got string
		if err := s.db.QueryRow("PRAGMA " + policy.name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != policy.want {
			t.Errorf("replacement connection %s = %q, want %q", policy.name, got, policy.want)
		}
	}
	if _, err := s.Entry(testContext, entry.ID, true); err != nil {
		t.Fatalf("replacement lost existing entry: %v", err)
	}
	if _, err := s.db.Exec("INSERT INTO aliases(path,entry_id) VALUES('/orphan','missing-entry')"); err == nil {
		t.Error("replacement connection accepted an orphaned alias")
	}
}
