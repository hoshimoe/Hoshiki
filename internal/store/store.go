package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"

	"github.com/hoshimoe/hoshiki/internal/database"
)

type Store struct {
	db                    *database.DB
	owned                 bool
	permissionDefinitions atomic.Pointer[permissionDefinitions]
}

func WrapSQL(raw *sql.DB, dialect string) *Store { return &Store{db: database.Wrap(raw, dialect)} }
func BindSQL(raw *sql.Tx, dialect string) *Store { return &Store{db: database.Bind(raw, dialect)} }

func OpenSQL(driver, dsn string) (*Store, error) {
	return OpenSQLContext(context.Background(), driver, dsn)
}

func OpenSQLContext(ctx context.Context, driver, dsn string) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if driver == "sqlite" {
		return Open(dsn)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	db, err := database.Open(ctx, driver, dsn)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, owned: true}, nil
}

func (s *Store) Driver() string { return s.db.Dialect() }

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("database path is required")
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
	}
	connector, err := sqlite.NewConnector(path)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(storeConnector{connector})
	db.SetMaxOpenConns(1)
	if err = db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if path != ":memory:" {
		if err = os.Chmod(path, 0600); err != nil {
			db.Close()
			return nil, err
		}
	}
	wrapped := database.Wrap(db, "sqlite")
	if path != ":memory:" && !strings.Contains(path, "mode=memory") {
		if rConn, rErr := sqlite.NewConnector(path); rErr == nil {
			reader := sql.OpenDB(readOnlyConnector{rConn})
			maxReaders := runtime.NumCPU()
			if maxReaders < 4 {
				maxReaders = 4
			}
			reader.SetMaxOpenConns(maxReaders)
			reader.SetMaxIdleConns(maxReaders)
			if reader.Ping() == nil {
				wrapped.SetReader(reader)
			} else {
				_ = reader.Close()
			}
		}
	}
	return &Store{db: wrapped, owned: true}, nil
}
func (s *Store) DB() *sql.DB { return s.db.Raw() }
func (s *Store) Close() error {
	if !s.owned {
		return nil
	}
	return s.db.Close()
}
func (s *Store) Migrate() error {
	schemaExists, err := s.db.TableExists(context.Background(), "hoshiki_schema")
	if err != nil {
		return err
	}
	if schemaExists {
		var count, minimum, maximum int
		if err := s.db.QueryRow("SELECT count(*),coalesce(min(version),0),coalesce(max(version),0) FROM hoshiki_schema").Scan(&count, &minimum, &maximum); err != nil {
			return err
		}
		if count > 0 && (count != 1 || minimum != 1 || maximum != 1) {
			return fmt.Errorf("unsupported schema")
		}
	}
	if err := s.db.EnsureLock(context.Background()); err != nil {
		return err
	}
	_, err = s.db.Exec(schema)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec(notificationSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(avatarSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(profilePreferencesSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(legacyCommentAvatarSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(emotesSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(emotePacksSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(mediaGroupsSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(friendsSchema); err != nil {
		return err
	}
	if _, err = s.db.Exec(accessSchema); err != nil {
		return err
	}
	if err = s.ensureColumn("media", "legacy_id", "ALTER TABLE media ADD COLUMN legacy_id TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err = s.ensureColumn("friends", "card_template", "ALTER TABLE friends ADD COLUMN card_template TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err = s.migrateRevisionQueries(context.Background()); err != nil {
		return err
	}
	if err = s.EnsureModuleData(context.Background()); err != nil {
		return err
	}
	if err = s.MigrateFriendsModule(context.Background()); err != nil {
		return err
	}
	if err = s.MigrateLinkApplyModule(context.Background()); err != nil {
		return err
	}
	if err = s.MigrateCircleModule(context.Background()); err != nil {
		return err
	}
	if err = s.MigrateNoticesModule(context.Background()); err != nil {
		return err
	}
	if err = s.MigrateLegacyFriends(context.Background()); err != nil {
		return err
	}
	if err = s.migrateCommentOrderDefault(context.Background()); err != nil {
		return err
	}
	return s.MigrateAuth()
}

func (s *Store) ensureColumn(table, column, statement string) error {
	switch table {
	case "media", "friends", "entry_revisions":
	default:
		return fmt.Errorf("unsupported table %q", table)
	}
	exists, err := s.db.ColumnExists(context.Background(), table, column)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = s.db.Exec(statement)
	return err
}
func (s *Store) Ready(ctx context.Context) error {
	var count, minimum, maximum int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*),coalesce(min(version),0),coalesce(max(version),0) FROM hoshiki_schema").Scan(&count, &minimum, &maximum); err != nil {
		return err
	}
	if count != 1 || minimum != 1 || maximum != 1 {
		return fmt.Errorf("unsupported schema")
	}
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM hoshiki_lock WHERE id=1").Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return errors.New("site write lock is unavailable")
	}
	for _, query := range []string{
		"SELECT query_kind,query_slug,query_title,query_body,query_visibility,query_published_at,query_published_unix,query_published_nano,query_pinned,query_priority,query_path FROM entry_revisions LIMIT 0",
		"SELECT revision_id,id,kind,name,slug,parent_id FROM revision_taxonomies LIMIT 0",
		"SELECT member_id,show_posts,show_comments,updated_at FROM member_profile_preferences LIMIT 0",
		"SELECT state_hash,binding_hash,ciphertext,expires FROM auth_flows LIMIT 0",
		"SELECT session_hash,member_id,issuer,subject,display_name,csrf,ciphertext,created,last_seen,expires FROM auth_sessions LIMIT 0",
	} {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	var incomplete int
	err := s.db.QueryRowContext(ctx, "SELECT 1 FROM entry_revisions WHERE query_kind='' LIMIT 1").Scan(&incomplete)
	if err == nil {
		return errors.New("revision query migration is incomplete")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}
func ID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func LegacyID(source, kind, old string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + kind + "\x00" + old))
	return hex.EncodeToString(sum[:16])
}

var lastNowNano atomic.Int64

func nowTime() time.Time {
	current := time.Now().UTC().UnixNano()
	for {
		prev := lastNowNano.Load()
		next := current
		if next <= prev {
			next = prev + 1
		}
		if lastNowNano.CompareAndSwap(prev, next) {
			return time.Unix(0, next).UTC()
		}
	}
}

func stamp(t time.Time) string         { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }
func parseTime(value string) time.Time { t, _ := time.Parse(time.RFC3339Nano, value); return t }
func now() string                      { return stamp(nowTime()) }
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
func constraint(err error) error {
	if database.IsConstraint(err) {
		return ErrConflict
	}
	return err
}

const schema = `
CREATE TABLE IF NOT EXISTS hoshiki_schema(version INTEGER NOT NULL);
INSERT INTO hoshiki_schema SELECT 1 WHERE NOT EXISTS(SELECT 1 FROM hoshiki_schema);
CREATE TABLE IF NOT EXISTS members(id TEXT PRIMARY KEY,issuer TEXT NOT NULL,subject TEXT NOT NULL,display_name TEXT NOT NULL,public_key TEXT NOT NULL UNIQUE,created_at TEXT NOT NULL,UNIQUE(issuer,subject));
CREATE TABLE IF NOT EXISTS entries(id TEXT PRIMARY KEY,kind TEXT NOT NULL,slug TEXT NOT NULL UNIQUE,author_id TEXT NOT NULL,author_name TEXT NOT NULL,status TEXT NOT NULL,revision INTEGER NOT NULL,working_revision_id TEXT,published_revision_id TEXT,created_at TEXT NOT NULL,updated_at TEXT NOT NULL,legacy_id TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS entry_revisions(id TEXT PRIMARY KEY,entry_id TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,input TEXT NOT NULL,author_id TEXT NOT NULL,created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS entry_revisions_entry ON entry_revisions(entry_id,created_at);
CREATE TABLE IF NOT EXISTS aliases(path TEXT PRIMARY KEY,entry_id TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS comments(id TEXT PRIMARY KEY,entry_id TEXT NOT NULL REFERENCES entries(id),parent_id TEXT REFERENCES comments(id),member_id TEXT NOT NULL,author_name TEXT NOT NULL,body TEXT NOT NULL,status TEXT NOT NULL,revision INTEGER NOT NULL,created_at TEXT NOT NULL,updated_at TEXT NOT NULL,legacy_id TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS comments_entry ON comments(entry_id,created_at,id);
CREATE INDEX IF NOT EXISTS comments_member_time ON comments(member_id,created_at);
CREATE TABLE IF NOT EXISTS restrictions(member_id TEXT PRIMARY KEY,reason TEXT NOT NULL,until_time TEXT NOT NULL,actor TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS media(id TEXT PRIMARY KEY,storage_key TEXT NOT NULL UNIQUE,name TEXT NOT NULL,mime TEXT NOT NULL,size INTEGER NOT NULL,checksum TEXT NOT NULL,created_at TEXT NOT NULL,created_by TEXT NOT NULL,legacy_path TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS media_refs(revision_id TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,media_id TEXT NOT NULL REFERENCES media(id),PRIMARY KEY(revision_id,media_id));
CREATE INDEX IF NOT EXISTS media_refs_media ON media_refs(media_id,revision_id);
CREATE INDEX IF NOT EXISTS entries_published_rev ON entries(published_revision_id);
CREATE INDEX IF NOT EXISTS entries_working_rev ON entries(working_revision_id);
CREATE INDEX IF NOT EXISTS entries_status_kind ON entries(status,kind,updated_at);
CREATE INDEX IF NOT EXISTS entries_author ON entries(author_id,kind,status);
CREATE INDEX IF NOT EXISTS media_created ON media(created_at,id);
CREATE INDEX IF NOT EXISTS entry_revisions_history ON entry_revisions(entry_id,created_at,id);
CREATE TABLE IF NOT EXISTS taxonomies(id TEXT PRIMARY KEY,kind TEXT NOT NULL,name TEXT NOT NULL,slug TEXT NOT NULL,parent_id TEXT NOT NULL DEFAULT '',UNIQUE(kind,slug));
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS idempotency(actor TEXT NOT NULL,operation TEXT NOT NULL,key TEXT NOT NULL,hash TEXT NOT NULL,result TEXT NOT NULL,created_at TEXT NOT NULL,PRIMARY KEY(actor,operation,key));
CREATE TABLE IF NOT EXISTS audit(id TEXT PRIMARY KEY,actor TEXT NOT NULL,operation TEXT NOT NULL,target TEXT NOT NULL,reason TEXT NOT NULL,created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS imports(source TEXT PRIMARY KEY,checksum TEXT NOT NULL,completed_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS legacy_map(source TEXT NOT NULL,kind TEXT NOT NULL,legacy_id TEXT NOT NULL,target_id TEXT NOT NULL,digest TEXT NOT NULL,PRIMARY KEY(source,kind,legacy_id));
`

func (s *Store) ResolveMember(ctx context.Context, issuer, subject, name string) (string, error) {
	if issuer == "" || subject == "" {
		return "", ErrInvalid
	}
	if name == "" {
		name = "讀者"
	}
	id := ID()
	_, err := s.db.ExecContext(ctx, `INSERT INTO members(id,issuer,subject,display_name,public_key,created_at) VALUES(?,?,?,?,?,?) ON CONFLICT(issuer,subject) DO UPDATE SET display_name=excluded.display_name`, id, issuer, subject, name, ID(), now())
	if err != nil {
		return "", err
	}
	err = s.db.QueryRowContext(ctx, "SELECT id FROM members WHERE issuer=? AND subject=?", issuer, subject).Scan(&id)
	return id, err
}
func (s *Store) GetMember(ctx context.Context, id string) (Member, error) {
	var m Member
	var created string
	err := s.db.QueryRowContext(ctx, "SELECT id,issuer,subject,display_name,public_key,created_at FROM members WHERE id=?", id).Scan(&m.ID, &m.Issuer, &m.Subject, &m.DisplayName, &m.PublicKey, &created)
	if err == nil {
		m.CreatedAt = parseTime(created)
	}
	return m, notFound(err)
}

func audit(ctx context.Context, tx *database.Tx, actor, operation, target, reason string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO audit VALUES(?,?,?,?,?,?)", ID(), actor, operation, target, reason, now())
	return err
}
func replay(ctx context.Context, tx *database.Tx, actor, operation, key string, input any, result any) (bool, error) {
	if len(key) < 8 || len(key) > 160 {
		return false, ErrInvalid
	}
	b, _ := json.Marshal(input)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	var prior, payload string
	err := tx.QueryRowContext(ctx, "SELECT hash,result FROM idempotency WHERE actor=? AND operation=? AND key=?", actor, operation, key).Scan(&prior, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if prior != hash {
		return false, ErrConflict
	}
	return true, json.Unmarshal([]byte(payload), result)
}
func remember(ctx context.Context, tx *database.Tx, actor, operation, key string, input, result any) error {
	b, _ := json.Marshal(input)
	sum := sha256.Sum256(b)
	value, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO idempotency VALUES(?,?,?,?,?,?)", actor, operation, key, hex.EncodeToString(sum[:]), string(value), now())
	return err
}
