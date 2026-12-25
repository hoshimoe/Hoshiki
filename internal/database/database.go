// Package database provides the SQL dialect and transaction boundary used by
// Hoshiki's repositories. It never emulates a remote database with local data.
package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

type DB struct {
	raw     *sql.DB
	reader  *sql.DB
	dialect string
	bound   *Tx
}

type Tx struct {
	raw       *sql.Tx
	db        *DB
	ctx       context.Context
	savepoint string
	external  bool
	done      atomic.Bool
}

type Row struct {
	row *sql.Row
	err error
}

// Driver diagnostics can echo malformed connection strings. Keep the cause
// available for classification without including credentials in normal logs.
type connectionError struct {
	dialect string
	cause   error
}

func (e *connectionError) Error() string {
	return "cannot open " + e.dialect + " database; check connection configuration"
}
func (e *connectionError) Unwrap() error { return e.cause }

func (r *Row) Err() error {
	if r.err != nil {
		return r.err
	}
	return r.row.Err()
}

func (r *Row) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return r.row.Scan(dest...)
}

func Wrap(raw *sql.DB, dialect string) *DB {
	if dialect == "postgresql" {
		dialect = "postgres"
	}
	return &DB{raw: raw, dialect: dialect}
}

// Bind leaves transaction ownership with the caller. Write transactions must
// use read committed isolation (or serializable with whole-transaction retry).
// MySQL repeatable read is not suitable for these serialized write operations.
func Bind(raw *sql.Tx, dialect string) *DB {
	db := Wrap(nil, dialect)
	db.bound = &Tx{raw: raw, db: db, ctx: context.Background(), external: true}
	return db
}
func (d *DB) Raw() *sql.DB                                { return d.raw }
func (d *DB) SetReader(reader *sql.DB)                    { d.reader = reader }
func (d *DB) Dialect() string                             { return d.dialect }
func (d *DB) Close() error {
	if d.reader != nil {
		return errors.Join(d.reader.Close(), d.raw.Close())
	}
	return d.raw.Close()
}
func (d *DB) Conn(ctx context.Context) (*sql.Conn, error) { return d.raw.Conn(ctx) }
func (d *DB) Within(tx *Tx) *DB                           { return &DB{raw: d.raw, reader: d.reader, dialect: d.dialect, bound: tx} }

// Scope adapts repository operations to this transaction without transferring
// commit ownership. Nested writes use savepoints on the same connection.
func (t *Tx) Scope() *DB { return t.db.Within(t) }

func Open(ctx context.Context, dialect, dsn string) (*DB, error) {
	var raw *sql.DB
	var err error
	switch dialect {
	case "postgres", "postgresql":
		dialect = "postgres"
		connector, e := pq.NewConnector(dsn)
		if e != nil {
			return nil, &connectionError{dialect: dialect, cause: e}
		}
		raw = sql.OpenDB(connector)
	case "mysql":
		cfg, e := mysql.ParseDSN(dsn)
		if e != nil {
			return nil, &connectionError{dialect: dialect, cause: e}
		}
		cfg.ClientFoundRows = true
		cfg.MultiStatements = false
		// The handshake has an eight-bit collation identifier. Select the
		// MySQL 8 binary NO PAD collation after connecting instead.
		if err := cfg.Apply(mysql.Charset("utf8mb4", "utf8mb4_bin")); err != nil {
			return nil, &connectionError{dialect: dialect, cause: err}
		}
		if cfg.Params == nil {
			cfg.Params = map[string]string{}
		}
		cfg.Params["collation_connection"] = "'utf8mb4_0900_bin'"
		cfg.Params["sql_mode"] = "'STRICT_ALL_TABLES,NO_ENGINE_SUBSTITUTION'"
		connector, e := mysql.NewConnector(cfg)
		if e != nil {
			return nil, &connectionError{dialect: dialect, cause: e}
		}
		raw = sql.OpenDB(connector)
	default:
		return nil, fmt.Errorf("unsupported SQL driver %q", dialect)
	}
	raw.SetMaxOpenConns(10)
	raw.SetMaxIdleConns(5)
	raw.SetConnMaxLifetime(30 * time.Minute)
	if err = raw.PingContext(ctx); err != nil {
		raw.Close()
		return nil, &connectionError{dialect: dialect, cause: err}
	}
	return Wrap(raw, dialect), nil
}

// EnsureLock creates the single site-wide write serialization point. Every
// repository write participates, including writes outside an explicit Tx.
func (d *DB) EnsureLock(ctx context.Context) error {
	if d.bound != nil {
		return errors.New("schema migration requires an unbound database")
	}
	ddl := "CREATE TABLE IF NOT EXISTS hoshiki_lock(id BIGINT PRIMARY KEY)"
	if d.dialect == "mysql" {
		ddl += " ENGINE=InnoDB"
	}
	if _, err := d.raw.ExecContext(ctx, ddl); err != nil {
		return err
	}
	query := "INSERT INTO hoshiki_lock(id) VALUES(1) ON CONFLICT(id) DO NOTHING"
	if d.dialect == "mysql" {
		query = "INSERT IGNORE INTO hoshiki_lock(id) VALUES(1)"
	}
	_, err := d.raw.ExecContext(ctx, query)
	return err
}

func (d *DB) BeginTx(ctx context.Context, options *sql.TxOptions) (*Tx, error) {
	if d.bound != nil && d.bound.done.Load() {
		return nil, sql.ErrTxDone
	}
	opts := sql.TxOptions{}
	if options != nil {
		opts = *options
	}
	if d.dialect == "sqlite" {
		opts.Isolation = sql.LevelDefault
	} else if !opts.ReadOnly {
		opts.Isolation = sql.LevelReadCommitted
	}
	var raw *sql.Tx
	var err error
	tx := &Tx{db: d, ctx: ctx}
	if d.bound != nil {
		raw = d.bound.raw
		tx.savepoint = fmt.Sprintf("hoshiki_sp_%d", savepointSequence.Add(1))
		if _, err = raw.ExecContext(ctx, "SAVEPOINT "+tx.savepoint); err != nil {
			return nil, err
		}
	} else {
		target := d.raw
		if opts.ReadOnly && d.reader != nil && d.dialect != "sqlite" {
			target = d.reader
		}
		raw, err = target.BeginTx(ctx, &opts)
		if err != nil {
			return nil, err
		}
	}
	tx.raw = raw
	if !opts.ReadOnly {
		if d.dialect == "mysql" {
			// Caller-owned MySQL pools may report changed rows rather than
			// matched rows. A locking read verifies existence independently
			// of the driver's result-count configuration.
			var id int64
			err = raw.QueryRowContext(ctx, "SELECT id FROM hoshiki_lock WHERE id=1 FOR UPDATE").Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				err = errors.New("site write lock is unavailable")
			}
		} else {
			// An UPDATE also advances PostgreSQL's tuple version: a caller-owned
			// repeatable-read transaction must fail serialization rather than use
			// an older snapshot after another writer has committed.
			var result sql.Result
			result, err = raw.ExecContext(ctx, "UPDATE hoshiki_lock SET id=id WHERE id=1")
			if err == nil {
				var rows int64
				rows, err = result.RowsAffected()
				if err == nil && rows != 1 {
					err = errors.New("site write lock is unavailable")
				}
			}
		}
		if err != nil {
			tx.Rollback()
			return nil, err
		}
	}
	return tx, nil
}

// BeginSnapshot opens a stable read view or protects the caller's transaction
// with a savepoint and the site lock when its isolation is insufficient.
func (d *DB) BeginSnapshot(ctx context.Context) (*Tx, error) {
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	if err := tx.protectSnapshot(ctx); err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	return tx, nil
}

func (t *Tx) protectSnapshot(ctx context.Context) error {
	if t.db.dialect == "sqlite" {
		// Shared-cache connections can see another writer's uncommitted data
		// when this connection flag is enabled, even inside a transaction.
		var dirtyReads int
		if err := t.raw.QueryRowContext(ctx, "PRAGMA read_uncommitted").Scan(&dirtyReads); err != nil {
			return err
		}
		if dirtyReads != 0 {
			return errors.New("snapshot requires SQLite read_uncommitted=OFF")
		}
		return nil
	}
	if t.savepoint == "" {
		return nil // BeginTx selected repeatable read on this transaction.
	}
	if t.db.dialect == "postgres" {
		var isolation string
		if err := t.raw.QueryRowContext(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil {
			return err
		}
		if isolation == "repeatable read" || isolation == "serializable" {
			return nil
		}
	}
	// MySQL's session default does not identify a transaction's isolation.
	// Every repository writer takes an exclusive lock on this same row.
	var id int
	if err := t.raw.QueryRowContext(ctx, "SELECT id FROM hoshiki_lock WHERE id=1 FOR SHARE").Scan(&id); err != nil {
		return fmt.Errorf("snapshot requires repeatable read or a site lock: %w", err)
	}
	return nil
}

var savepointSequence atomic.Uint64

func (t *Tx) Commit() error {
	if t.external {
		return errors.New("outer transaction belongs to its caller")
	}
	if t.savepoint == "" {
		return t.raw.Commit()
	}
	if err := t.ctx.Err(); err != nil {
		_ = t.Rollback()
		return err
	}
	if !t.done.CompareAndSwap(false, true) {
		return sql.ErrTxDone
	}
	_, err := t.raw.ExecContext(t.ctx, "RELEASE SAVEPOINT "+t.savepoint)
	if err != nil {
		t.done.Store(false)
	}
	return err
}
func (t *Tx) Rollback() error {
	if t.external {
		return errors.New("outer transaction belongs to its caller")
	}
	if t.savepoint == "" {
		return t.raw.Rollback()
	}
	if !t.done.CompareAndSwap(false, true) {
		return sql.ErrTxDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := t.raw.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+t.savepoint); err != nil {
		return err
	}
	_, err := t.raw.ExecContext(ctx, "RELEASE SAVEPOINT "+t.savepoint)
	return err
}
func (d *DB) Exec(query string, args ...any) (sql.Result, error) {
	return d.ExecContext(context.Background(), query, args...)
}
func (d *DB) Query(query string, args ...any) (*sql.Rows, error) {
	return d.QueryContext(context.Background(), query, args...)
}
func (d *DB) QueryRow(query string, args ...any) *Row {
	return d.QueryRowContext(context.Background(), query, args...)
}
func (t *Tx) Exec(query string, args ...any) (sql.Result, error) {
	return t.ExecContext(context.Background(), query, args...)
}
func (t *Tx) Query(query string, args ...any) (*sql.Rows, error) {
	return t.QueryContext(context.Background(), query, args...)
}
func (t *Tx) QueryRow(query string, args ...any) *Row {
	return t.QueryRowContext(context.Background(), query, args...)
}

func (d *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if d.bound != nil && !d.bound.external {
		return d.bound.ExecContext(ctx, query, args...)
	}
	statements, err := splitSQL(query)
	if err != nil {
		return nil, err
	}
	if len(statements) > 1 {
		if len(args) != 0 {
			return nil, errors.New("parameters with multiple statements are not supported")
		}
		var result sql.Result = driver.RowsAffected(0)
		for _, statement := range statements {
			result, err = d.ExecContext(ctx, statement)
			if err != nil {
				return nil, err
			}
		}
		return result, nil
	}
	if len(statements) == 0 {
		return driver.RowsAffected(0), nil
	}
	query = statements[0]
	upper := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(upper, "CREATE ") || strings.HasPrefix(upper, "ALTER ") || strings.HasPrefix(upper, "DROP ") {
		if d.bound != nil {
			return nil, errors.New("schema migration requires an unbound database")
		}
		return d.execSchema(ctx, query)
	}
	if strings.HasPrefix(upper, "PRAGMA ") || strings.HasPrefix(upper, "VACUUM") {
		if d.bound != nil {
			return nil, errors.New("maintenance requires an unbound database")
		}
		if d.dialect != "sqlite" {
			return nil, errors.New("SQLite maintenance requires the SQLite backend")
		}
		return d.raw.ExecContext(ctx, query, args...)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}
func (t *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if t.done.Load() {
		return nil, sql.ErrTxDone
	}
	if t.db.dialect == "mysql" {
		if result, handled, err := t.execUpsert(ctx, query, args); handled {
			return result, err
		}
	}
	compiled, err := compileSQL(query, t.db.dialect)
	if err != nil {
		return nil, err
	}
	return t.raw.ExecContext(ctx, compiled, normalizeArgs(args)...)
}
func (d *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if d.bound != nil {
		return d.bound.QueryContext(ctx, query, args...)
	}
	compiled, err := compileSQL(query, d.dialect)
	if err != nil {
		return nil, err
	}
	target := d.raw
	if d.reader != nil {
		target = d.reader
	}
	return target.QueryContext(ctx, compiled, normalizeArgs(args)...)
}
func (t *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if t.done.Load() {
		return nil, sql.ErrTxDone
	}
	compiled, err := compileSQL(query, t.db.dialect)
	if err != nil {
		return nil, err
	}
	return t.raw.QueryContext(ctx, compiled, normalizeArgs(args)...)
}
func (d *DB) QueryRowContext(ctx context.Context, query string, args ...any) *Row {
	if d.bound != nil {
		return d.bound.QueryRowContext(ctx, query, args...)
	}
	compiled, err := compileSQL(query, d.dialect)
	if err != nil {
		return &Row{err: err}
	}
	target := d.raw
	if d.reader != nil {
		target = d.reader
	}
	return &Row{row: target.QueryRowContext(ctx, compiled, normalizeArgs(args)...)}
}
func (t *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *Row {
	if t.done.Load() {
		return &Row{err: sql.ErrTxDone}
	}
	compiled, err := compileSQL(query, t.db.dialect)
	if err != nil {
		return &Row{err: err}
	}
	return &Row{row: t.raw.QueryRowContext(ctx, compiled, normalizeArgs(args)...)}
}
func normalizeArgs(args []any) []any {
	out := append([]any(nil), args...)
	for i, arg := range out {
		if value, ok := arg.(bool); ok {
			if value {
				out[i] = int64(1)
			} else {
				out[i] = int64(0)
			}
		}
	}
	return out
}

func IsConstraint(err error) bool {
	var pg *pq.Error
	if errors.As(err, &pg) {
		return strings.HasPrefix(string(pg.Code), "23")
	}
	var my *mysql.MySQLError
	if errors.As(err, &my) {
		return my.Number == 1062 || my.Number == 1451 || my.Number == 1452 || my.Number == 3819
	}
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "constraint")
}
