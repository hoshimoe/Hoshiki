package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/hoshimoe/hoshiki/authstate"
	"github.com/hoshimoe/hoshiki/internal/database"
)

func remoteTestStore(t *testing.T, driver, dsn string) *Store {
	t.Helper()
	if dsn == "" {
		t.Fatal("HOSHIKI_TEST_DATABASE_DSN is required for external database tests")
	}
	admin, err := database.Open(testContext, driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "hoshiki_test_" + ID()
	var isolated string
	switch driver {
	case "postgres":
		if _, err = admin.Raw().Exec("CREATE SCHEMA " + name); err != nil {
			admin.Close()
			t.Fatal(err)
		}
		if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
			u, e := url.Parse(dsn)
			if e != nil {
				t.Fatal(e)
			}
			q := u.Query()
			q.Set("search_path", name)
			u.RawQuery = q.Encode()
			isolated = u.String()
		} else {
			isolated = dsn + " search_path=" + name
		}
	case "mysql":
		if _, err = admin.Raw().Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin"); err != nil {
			admin.Close()
			t.Fatal(err)
		}
		cfg, e := mysql.ParseDSN(dsn)
		if e != nil {
			t.Fatal(e)
		}
		cfg.DBName = name
		isolated = cfg.FormatDSN()
	default:
		admin.Close()
		t.Fatalf("unsupported test driver %q", driver)
	}
	t.Cleanup(func() {
		query := "DROP DATABASE " + name
		if driver == "postgres" {
			query = "DROP SCHEMA " + name + " CASCADE"
		}
		if _, err := admin.Raw().Exec(query); err != nil {
			t.Errorf("test database cleanup: %v", err)
		}
		admin.Close()
	})
	s, err := OpenSQL(driver, isolated)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err = s.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	return s
}

func TestIndependentConnectionsSerializePublicationAndNotificationClaims(t *testing.T) {
	s := testStore(t)
	if s.Driver() == "sqlite" {
		t.Skip("external database integration; set HOSHIKI_TEST_DATABASE_DRIVER and DSN")
	}
	// Independent pools represent different server processes. A process-local
	// mutex or MaxOpenConns(1) cannot make this test pass.
	dsn := testDatabaseDSN(t, s)
	peer, err := OpenSQL(s.Driver(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	pools := []*Store{s, peer}
	entry := published(t, s)
	const contenders = 8
	start := make(chan struct{})
	results := make(chan error, contenders)
	var group sync.WaitGroup
	for i := 0; i < contenders; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			<-start
			in := input("Concurrent")
			in.Slug = entry.Slug
			_, err := pools[i%len(pools)].SaveEntry(testContext, "admin", entry.ID, entry.Revision, in, ID())
			results <- err
		}(i)
	}
	close(start)
	group.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		} else if !errors.Is(err, ErrConflict) {
			t.Fatalf("concurrent save: %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("same revision accepted %d writes", succeeded)
	}
	if err = s.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddComment(testContext, "reader", CommentInput{EntryID: entry.ID, Body: "Concurrent notification"}, ID()); err != nil {
		t.Fatal(err)
	}
	claims := make(chan *NotificationJob, contenders)
	failures := make(chan error, contenders)
	for i := range contenders {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			job, err := pools[i%len(pools)].ClaimNotification(testContext, 60, 5)
			claims <- job
			failures <- err
		}(i)
	}
	group.Wait()
	close(claims)
	close(failures)
	claimed := 0
	for job := range claims {
		if job != nil {
			claimed++
		}
	}
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if claimed != 1 {
		t.Fatalf("notification claimed %d times", claimed)
	}
}

func testDatabaseDSN(t *testing.T, s *Store) string {
	t.Helper()
	dsn := os.Getenv("HOSHIKI_TEST_DATABASE_DSN")
	var name string
	if s.Driver() == "postgres" {
		if err := s.DB().QueryRow("SELECT current_schema()").Scan(&name); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			q.Set("search_path", name)
			u.RawQuery = q.Encode()
			return u.String()
		}
		return dsn + " search_path=" + name
	}
	if err := s.DB().QueryRow("SELECT DATABASE()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = name
	return cfg.FormatDSN()
}

func TestUpsertRejectsConflictOnDifferentUniqueKey(t *testing.T) {
	s := testStore(t)
	if _, err := s.db.Exec("INSERT INTO taxonomies VALUES(?,?,?,?,?)", "first", "tag", "Original", "same-slug", ""); err != nil {
		t.Fatal(err)
	}
	_, err := s.db.Exec("INSERT INTO taxonomies VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,parent_id=excluded.parent_id", "other", "tag", "Overwritten", "same-slug", "")
	if !database.IsConstraint(err) {
		t.Fatalf("different unique key did not reject upsert: %v", err)
	}
	var name string
	if err = s.db.QueryRow("SELECT name FROM taxonomies WHERE id='first'").Scan(&name); err != nil || name != "Original" {
		t.Fatalf("unrelated row changed: %q %v", name, err)
	}
}

func TestSQLWriteLockHonorsCancellation(t *testing.T) {
	s := testStore(t)
	if s.Driver() == "sqlite" {
		t.Skip("external database lock cancellation")
	}
	tx, err := s.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ctx, cancel := context.WithTimeout(testContext, 50*time.Millisecond)
	defer cancel()
	_, err = s.db.BeginTx(ctx, nil)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("blocked writer ignored cancellation: %v", err)
	}
}

func TestBoundSQLSavepointsPreserveOuterCommitAndFailedOperationIsolation(t *testing.T) {
	for _, commit := range []bool{false, true} {
		name := "rollback"
		if commit {
			name = "commit"
		}
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			opts := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
			if s.Driver() == "sqlite" {
				opts.Isolation = sql.LevelDefault
			}
			outer, err := s.DB().BeginTx(testContext, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer outer.Rollback()
			bound := BindSQL(outer, s.Driver())
			first, err := bound.CreateEntry(testContext, "owner", input("Outer entry"), ID())
			if err != nil {
				t.Fatal(err)
			}
			bad := input("Must roll back")
			bad.Slug = "failed-entry"
			bad.Taxonomies = []Taxonomy{{ID: ID(), Kind: "tag", Name: "First", Slug: "collision"}, {ID: ID(), Kind: "tag", Name: "Second", Slug: "collision"}}
			if _, err = bound.CreateEntry(testContext, "owner", bad, ID()); !errors.Is(err, ErrConflict) {
				t.Fatalf("failed operation: %v", err)
			}
			second := input("Following entry")
			second.Slug = "following-entry"
			if _, err = bound.CreateEntry(testContext, "owner", second, ID()); err != nil {
				t.Fatalf("failed savepoint poisoned outer transaction: %v", err)
			}
			if err = bound.ConfigureNotifications(testContext, true, "owner@example.test"); err != nil {
				t.Fatal(err)
			}
			first, err = bound.PublishEntry(testContext, "owner", first.ID, first.Revision, ID())
			if err != nil {
				t.Fatal(err)
			}
			key := ID()
			commentInput := CommentInput{EntryID: first.ID, Body: "Transactional notification"}
			for range 2 {
				if _, err = bound.AddComment(testContext, "reader", commentInput, key); err != nil {
					t.Fatal(err)
				}
			}
			var queued int
			if err = bound.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&queued); err != nil || queued != 1 {
				t.Fatalf("idempotent outbox count %d: %v", queued, err)
			}
			snapshot, err := bound.ExportSnapshot(testContext, false)
			if err != nil || len(snapshot.Entries) != 2 || len(snapshot.Taxonomies) != 0 {
				t.Fatalf("bound snapshot retained failed operation: entries=%d taxonomies=%d err=%v", len(snapshot.Entries), len(snapshot.Taxonomies), err)
			}
			if commit {
				err = outer.Commit()
			} else {
				err = outer.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			_, total, err := s.ListEntries(testContext, ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if commit {
				want = 2
			}
			if total != want {
				t.Fatalf("outer %s persisted %d entries, want %d", name, total, want)
			}
			if err = s.db.QueryRow("SELECT count(*) FROM notification_outbox").Scan(&queued); err != nil {
				t.Fatal(err)
			}
			want = 0
			if commit {
				want = 1
			}
			if queued != want {
				t.Fatalf("outer %s persisted %d outbox jobs, want %d", name, queued, want)
			}
		})
	}
}

func TestSQLAuthStateConsumptionCiphertextCASAndUnchangedTouch(t *testing.T) {
	s := testStore(t)
	now := time.Now().Unix()
	flow := authstate.Flow{StateHash: ID(), BindingHash: ID(), Ciphertext: "encrypted-flow", Expires: now + 60}
	if err := s.CreateAuthFlow(testContext, flow, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeAuthFlow(testContext, flow.StateHash, "wrong-binding", now); !errors.Is(err, authstate.ErrNotFound) {
		t.Fatalf("wrong binding accepted: %v", err)
	}
	if payload, err := s.ConsumeAuthFlow(testContext, flow.StateHash, flow.BindingHash, now); err != nil || payload != flow.Ciphertext {
		t.Fatalf("flow consume %q: %v", payload, err)
	}
	if _, err := s.ConsumeAuthFlow(testContext, flow.StateHash, flow.BindingHash, now); !errors.Is(err, authstate.ErrNotFound) {
		t.Fatalf("flow reused: %v", err)
	}
	session := authstate.Session{Hash: ID(), MemberID: "reader", Issuer: "https://identity.example.test", Subject: "reader", DisplayName: "Reader", CSRF: "csrf", Ciphertext: "before", Created: now, LastSeen: now, Expires: now + 3600}
	if err := s.RotateAuthSession(testContext, "", session, now, 3600); err != nil {
		t.Fatal(err)
	}
	if live, err := s.TouchAuthSession(testContext, session.Hash, now, 3600); err != nil || !live {
		t.Fatalf("same-second touch lost session: %v %v", live, err)
	}
	if live, err := s.TouchAuthSession(testContext, session.Hash, now-1, 3600); err != nil || !live {
		t.Fatalf("out-of-order touch lost session: %v %v", live, err)
	}
	if current, err := s.AuthSession(testContext, session.Hash); err != nil || current.LastSeen != now {
		t.Fatalf("out-of-order touch moved last_seen backwards: %#v %v", current, err)
	}
	if changed, err := s.SwapAuthCiphertext(testContext, session.Hash, "before", "before"); err != nil || !changed {
		t.Fatalf("unchanged ciphertext CAS lost matching session: %v %v", changed, err)
	}
	if changed, err := s.SwapAuthCiphertext(testContext, session.Hash, "before", "after"); err != nil || !changed {
		t.Fatalf("ciphertext CAS: %v %v", changed, err)
	}
	if changed, err := s.SwapAuthCiphertext(testContext, session.Hash, "before", "stale"); err != nil || changed {
		t.Fatalf("stale ciphertext CAS: %v %v", changed, err)
	}
	if payload, err := s.ConsumeAuthSession(testContext, session.Hash); err != nil || payload != "after" {
		t.Fatalf("session consume %q: %v", payload, err)
	}
	if _, err := s.AuthSession(testContext, session.Hash); !errors.Is(err, authstate.ErrNotFound) {
		t.Fatalf("consumed session remained: %v", err)
	}
	for _, subject := range []string{"original", "replacement"} {
		if err := s.BindAuthAdministrator(testContext, "owner-binding", subject); err != nil {
			t.Fatal(err)
		}
	}
	if subject, err := s.AuthAdministrator(testContext, "owner-binding"); err != nil || subject != "original" {
		t.Fatalf("administrator binding changed: %q %v", subject, err)
	}
}

func TestMySQLExternalPoolWithoutFoundRows(t *testing.T) {
	if os.Getenv("HOSHIKI_TEST_DATABASE_DRIVER") != "mysql" {
		t.Skip("requires the real MySQL integration fixture")
	}
	s := testStore(t)
	// Open an independent, caller-owned pool using the driver's default UPDATE
	// result semantics. OpenSQL's connector options must not mask this case.
	cfg, err := mysql.ParseDSN(os.Getenv("HOSHIKI_TEST_DATABASE_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DB().QueryRowContext(t.Context(), "SELECT DATABASE()").Scan(&cfg.DBName); err != nil {
		t.Fatal(err)
	}
	cfg.ClientFoundRows = false
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw := sql.OpenDB(connector)
	raw.SetMaxOpenConns(4)
	t.Cleanup(func() { raw.Close() })
	for _, bound := range []bool{false, true} {
		name := "wrapped-pool"
		if bound {
			name = "bound-transaction"
		}
		t.Run(name, func(t *testing.T) {
			repository := WrapSQL(raw, "mysql")
			var outer *sql.Tx
			if bound {
				outer, err = raw.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
				if err != nil {
					t.Fatal(err)
				}
				defer outer.Rollback()
				repository = BindSQL(outer, "mysql")
			}
			in := input("Entry from an external pool")
			in.Slug = ID()
			if _, err := repository.CreateEntry(t.Context(), "owner", in, ID()); err != nil {
				t.Fatalf("external pool rejected an existing write lock: %v", err)
			}
			now := time.Now().Unix()
			session := authstate.Session{Hash: ID(), MemberID: "reader", Issuer: "https://identity.example.test", Subject: "reader", DisplayName: "Reader", CSRF: "csrf", Ciphertext: "before", Created: now, LastSeen: now, Expires: now + 3600}
			if err := repository.RotateAuthSession(t.Context(), "", session, now, 3600); err != nil {
				t.Fatal(err)
			}
			for _, seen := range []int64{now, now - 1, now + 60, now + 60, now} {
				if live, err := repository.TouchAuthSession(t.Context(), session.Hash, seen, 3600); err != nil || !live {
					t.Errorf("touch at %d: live=%v err=%v", seen-now, live, err)
				}
			}
			for _, change := range []struct {
				previous, next string
				match          bool
			}{{"before", "before", true}, {"stale", "stale", false}, {"before", "after", true}, {"before", "after", false}, {"after", "after", true}} {
				if matched, err := repository.SwapAuthCiphertext(t.Context(), session.Hash, change.previous, change.next); err != nil || matched != change.match {
					t.Errorf("CAS %q -> %q: matched=%v want=%v err=%v", change.previous, change.next, matched, change.match, err)
				}
			}
			if current, err := repository.AuthSession(t.Context(), session.Hash); err != nil || current.LastSeen != now+60 || current.Ciphertext != "after" {
				t.Fatalf("session state after unchanged operations: %#v %v", current, err)
			}
			if live, err := repository.TouchAuthSession(t.Context(), session.Hash, now+3600, 3600); err != nil || live {
				t.Errorf("expired session accepted: %v %v", live, err)
			}
			missing := ID()
			if live, err := repository.TouchAuthSession(t.Context(), missing, now, 3600); err != nil || live {
				t.Errorf("missing session accepted: %v %v", live, err)
			}
			if matched, err := repository.SwapAuthCiphertext(t.Context(), missing, "", ""); err != nil || matched {
				t.Errorf("missing session CAS accepted: %v %v", matched, err)
			}
			if outer != nil {
				if err := outer.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			if err := repository.Close(); err != nil {
				t.Fatal(err)
			}
			if err := raw.PingContext(t.Context()); err != nil {
				t.Fatalf("closing wrapper closed its caller-owned pool: %v", err)
			}
		})
	}
}

func TestSQLAuthCiphertextCASAllowsOnlyOneWinner(t *testing.T) {
	s := testStore(t)
	now := time.Now().Unix()
	session := authstate.Session{Hash: ID(), MemberID: "reader", Issuer: "https://identity.example.test", Subject: "reader", DisplayName: "Reader", CSRF: "csrf", Ciphertext: "before", Created: now, LastSeen: now, Expires: now + 3600}
	if err := s.RotateAuthSession(t.Context(), "", session, now, 3600); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		next    string
		matched bool
		err     error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, next := range []string{"first", "second"} {
		go func() {
			<-start
			matched, err := s.SwapAuthCiphertext(t.Context(), session.Hash, "before", next)
			results <- outcome{next: next, matched: matched, err: err}
		}()
	}
	close(start)
	winner := ""
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Errorf("concurrent CAS failed: %v", result.err)
		}
		if result.matched {
			if winner != "" {
				t.Fatal("both refreshers replaced the same previous ciphertext")
			}
			winner = result.next
		}
	}
	current, err := s.AuthSession(t.Context(), session.Hash)
	if err != nil || winner == "" || current.Ciphertext != winner {
		t.Fatalf("CAS winner=%q stored=%q err=%v", winner, current.Ciphertext, err)
	}
}

func TestCancelledSavepointDoesNotCommitOrPoisonOuterTransaction(t *testing.T) {
	s := testStore(t)
	opts := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	if s.Driver() == "sqlite" {
		opts.Isolation = sql.LevelDefault
	}
	outer, err := s.DB().BeginTx(testContext, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Rollback()
	bound := database.Bind(outer, s.Driver())
	ctx, cancel := context.WithCancel(testContext)
	child, err := bound.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = child.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('cancelled-savepoint','value')"); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err = child.Commit(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled child committed: %v", err)
	}
	if _, err = child.ExecContext(testContext, "DELETE FROM settings"); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("completed child remained usable: %v", err)
	}
	var count int
	if err = bound.QueryRow("SELECT count(*) FROM settings WHERE key='cancelled-savepoint'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("savepoint cancellation leaked or poisoned outer: %d %v", count, err)
	}
	if err = outer.Commit(); err != nil {
		t.Fatalf("outer commit after cancelled savepoint: %v", err)
	}
}

func TestMissingSiteWriteLockFailsClosed(t *testing.T) {
	s := testStore(t)
	if _, err := s.DB().Exec("DELETE FROM hoshiki_lock"); err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(testContext); err == nil {
		t.Fatal("missing site write lock passed readiness")
	}
	if _, err := s.CreateEntry(testContext, "owner", input("Must not write"), ID()); err == nil {
		t.Fatal("write proceeded without serialization lock")
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM entries").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unlocked operation wrote content: %d %v", count, err)
	}
}

func TestReadyRequiresAuthSchemaUntilExplicitMigration(t *testing.T) {
	s := testStore(t)
	if _, err := s.db.Exec("DROP TABLE auth_sessions"); err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(testContext); err == nil {
		t.Fatal("missing authentication schema passed readiness")
	}
	var version int
	if err := s.db.QueryRow("SELECT version FROM hoshiki_schema").Scan(&version); err != nil || version != 1 {
		t.Fatalf("unexpected core schema version: %d %v", version, err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(testContext); err != nil {
		t.Fatalf("explicit migration did not restore readiness: %v", err)
	}
}
