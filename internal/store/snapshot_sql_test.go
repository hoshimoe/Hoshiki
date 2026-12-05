package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

// Run a competing transaction after the export's entry list is complete and
// before it fetches revisions. Both connections still use the actual SQL driver.
type snapshotTestConnector struct {
	source      driver.Driver
	dsn         string
	beforeQuery func(string) error
}

type snapshotDriverConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ExecerContext
	driver.QueryerContext
}

type snapshotTestConn struct {
	snapshotDriverConn
	beforeQuery func(string) error
}

func (c snapshotTestConnector) Driver() driver.Driver { return c.source }

func (c snapshotTestConnector) Connect(_ context.Context) (driver.Conn, error) {
	conn, err := c.source.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return snapshotTestConn{conn.(snapshotDriverConn), c.beforeQuery}, nil
}

func (c snapshotTestConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.beforeQuery(query); err != nil {
		return nil, err
	}
	return c.snapshotDriverConn.QueryContext(ctx, query, args)
}

func snapshotRemoteStore(t *testing.T) *Store {
	t.Helper()
	if os.Getenv("HOSHIKI_TEST_DATABASE_DRIVER") == "" {
		t.Skip("requires a backend with READ COMMITTED transactions")
	}
	return testStore(t)
}

func snapshotLockBusy(err error) bool {
	var my *mysql.MySQLError
	var pg *pq.Error
	return errors.As(err, &my) && my.Number == 3572 || errors.As(err, &pg) && pg.Code == "55P03"
}

func TestBoundSnapshotCannotMixCommittedRevisions(t *testing.T) {
	s := snapshotRemoteStore(t)
	entry := published(t, s)
	attempted := false
	beforeQuery := func(query string) error {
		if attempted || !strings.Contains(query, "FROM emotes") {
			return nil
		}
		attempted = true
		writer, err := s.DB().BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return err
		}
		defer writer.Rollback()
		var id int
		err = writer.QueryRow("SELECT id FROM hoshiki_lock WHERE id=1 FOR UPDATE NOWAIT").Scan(&id)
		if snapshotLockBusy(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := BindSQL(writer, s.Driver()).SaveEntry(t.Context(), "owner", entry.ID, entry.Revision, input("Second"), ID()); err != nil {
			return err
		}
		return writer.Commit()
	}
	reader := sql.OpenDB(snapshotTestConnector{s.DB().Driver(), testDatabaseDSN(t, s), beforeQuery})
	defer reader.Close()
	outer, err := reader.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	snapshot, err := BindSQL(outer, s.Driver()).ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !attempted || len(snapshot.Entries) != 1 || len(snapshot.Revisions) != 1 || snapshot.Entries[0].WorkingRevisionID != snapshot.Revisions[0].ID {
		t.Fatalf("competing write attempted=%v, exported %d entries and %d revisions", attempted, len(snapshot.Entries), len(snapshot.Revisions))
	}
	if err := outer.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestBoundSnapshotRetainsEarlierReadOnlyView(t *testing.T) {
	s := snapshotRemoteStore(t)
	entry := published(t, s)
	outer, err := s.DB().BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	bound := BindSQL(outer, s.Driver())
	if _, err := bound.Entry(t.Context(), entry.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveEntry(t.Context(), "owner", entry.ID, entry.Revision, input("New draft"), ID()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := bound.ExportSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 1 || snapshot.Entries[0].WorkingRevisionID != entry.WorkingRevisionID || len(snapshot.Revisions) != 1 || snapshot.Revisions[0].ID != entry.WorkingRevisionID {
		t.Fatal("export lost the caller's earlier snapshot")
	}
	if err := outer.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func TestBoundSnapshotAtReadOnlyReadCommitted(t *testing.T) {
	s := snapshotRemoteStore(t)
	outer, err := s.DB().BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	_, err = BindSQL(outer, s.Driver()).ExportSnapshot(t.Context(), true)
	if s.Driver() == "postgres" {
		var pg *pq.Error
		if !errors.As(err, &pg) || pg.Code != "25006" {
			t.Fatalf("read-only transaction without a stable view: %v", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	var one int
	if err := outer.QueryRow("SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("outer transaction after export: %v", err)
	}
	if err := outer.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestBoundSnapshotPreservesPriorWriteLock(t *testing.T) {
	s := snapshotRemoteStore(t)
	outer, err := s.DB().BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	bound := BindSQL(outer, s.Driver())
	if err := bound.SetHomepagePageSize(t.Context(), "owner", 10, ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := bound.ExportSnapshot(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	peer, err := s.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Rollback()
	var id int
	err = peer.QueryRow("SELECT id FROM hoshiki_lock WHERE id=1 FOR SHARE NOWAIT").Scan(&id)
	if !snapshotLockBusy(err) {
		t.Fatalf("competing reader after write and export: %v", err)
	}
}

func TestSQLiteSnapshotRejectsReadUncommitted(t *testing.T) {
	if os.Getenv("HOSHIKI_TEST_DATABASE_DRIVER") != "" {
		t.Skip("SQLite connection pragma")
	}
	s := testStore(t)
	if _, err := s.DB().Exec("PRAGMA read_uncommitted=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExportSnapshot(t.Context(), true); err == nil {
		t.Fatal("export accepted read_uncommitted on the pool")
	}
	outer, err := s.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	if _, err := BindSQL(outer, "sqlite").ExportSnapshot(t.Context(), true); err == nil {
		t.Fatal("export accepted read_uncommitted in bound transaction")
	}
	var setting int
	if err := outer.QueryRow("PRAGMA read_uncommitted").Scan(&setting); err != nil || setting != 1 {
		t.Fatalf("caller isolation setting %d: %v", setting, err)
	}
	if err := outer.Commit(); err != nil {
		t.Fatal(err)
	}
}
