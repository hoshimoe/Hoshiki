package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// MySQL's default result reports changed rows, so assigning the existing lock
// key to itself reports zero even when the row exists and has been locked.
type changedRowsConnector struct{ present bool }

func (c changedRowsConnector) Connect(context.Context) (driver.Conn, error) {
	return changedRowsConn(c), nil
}
func (c changedRowsConnector) Driver() driver.Driver { return changedRowsDriver{} }

type changedRowsDriver struct{}

func (changedRowsDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use the test connector")
}

type changedRowsConn struct{ present bool }

func (changedRowsConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepared statement")
}
func (changedRowsConn) Close() error              { return nil }
func (changedRowsConn) Begin() (driver.Tx, error) { return changedRowsTx{}, nil }
func (c changedRowsConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.Begin()
}
func (changedRowsConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if query == "UPDATE hoshiki_lock SET id=id WHERE id=1" || strings.HasPrefix(query, "SAVEPOINT ") || strings.HasPrefix(query, "RELEASE SAVEPOINT ") || strings.HasPrefix(query, "ROLLBACK TO SAVEPOINT ") {
		return driver.RowsAffected(0), nil
	}
	return nil, errors.New("unexpected statement: " + query)
}
func (c changedRowsConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if query != "SELECT id FROM hoshiki_lock WHERE id=1 FOR UPDATE" {
		return nil, errors.New("unexpected query: " + query)
	}
	return &lockRows{present: c.present}, nil
}

type changedRowsTx struct{}

func (changedRowsTx) Commit() error   { return nil }
func (changedRowsTx) Rollback() error { return nil }

type lockRows struct{ present bool }

func (*lockRows) Columns() []string { return []string{"id"} }
func (*lockRows) Close() error      { return nil }
func (r *lockRows) Next(values []driver.Value) error {
	if !r.present {
		return io.EOF
	}
	r.present = false
	values[0] = int64(1)
	return nil
}

func TestMySQLWriteLockDoesNotRequireChangedRows(t *testing.T) {
	for _, bound := range []bool{false, true} {
		for _, present := range []bool{false, true} {
			name := "pool"
			if bound {
				name = "bound"
			}
			if !present {
				name += "-missing-lock"
			}
			t.Run(name, func(t *testing.T) {
				raw := sql.OpenDB(changedRowsConnector{present: present})
				defer raw.Close()
				db := Wrap(raw, "mysql")
				if bound {
					outer, err := raw.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
					if err != nil {
						t.Fatal(err)
					}
					defer outer.Rollback()
					db = Bind(outer, "mysql")
				}
				tx, err := db.BeginTx(t.Context(), nil)
				if !present {
					if err == nil {
						tx.Rollback()
						t.Fatal("write accepted without the site lock row")
					}
					return
				}
				if err != nil {
					t.Fatalf("existing lock rejected with changed-row semantics: %v", err)
				}
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
