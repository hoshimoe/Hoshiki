package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/hoshimoe/hoshiki/authstate"
)

const authSchema = `
CREATE TABLE IF NOT EXISTS auth_flows (
state_hash TEXT PRIMARY KEY,binding_hash TEXT NOT NULL,ciphertext TEXT NOT NULL,expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS auth_flows_expiry ON auth_flows(expires);
CREATE TABLE IF NOT EXISTS auth_sessions (
session_hash TEXT PRIMARY KEY,member_id TEXT NOT NULL,issuer TEXT NOT NULL,subject TEXT NOT NULL,
display_name TEXT NOT NULL,csrf TEXT NOT NULL,ciphertext TEXT NOT NULL,created INTEGER NOT NULL,
last_seen INTEGER NOT NULL,expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS auth_sessions_expiry ON auth_sessions(expires);`

func (s *Store) MigrateAuth() error {
	if err := s.db.EnsureLock(context.Background()); err != nil {
		return err
	}
	_, err := s.db.Exec(authSchema)
	return err
}

func authStateError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return authstate.ErrNotFound
	}
	return err
}

func (s *Store) CreateAuthFlow(ctx context.Context, flow authstate.Flow, now int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM auth_flows WHERE expires<=?", now); err != nil {
		return err
	}
	var total, bound int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(CASE WHEN binding_hash=? THEN 1 ELSE 0 END),0) FROM auth_flows", flow.BindingHash).Scan(&total, &bound); err != nil {
		return err
	}
	if total >= 2000 {
		if _, err = tx.ExecContext(ctx, `DELETE FROM auth_flows WHERE state_hash IN (SELECT state_hash FROM auth_flows ORDER BY expires ASC LIMIT ?)`, total-1999); err != nil {
			return err
		}
	}
	if bound >= 8 {
		return authstate.ErrRateLimited
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO auth_flows VALUES(?,?,?,?)", flow.StateHash, flow.BindingHash, flow.Ciphertext, flow.Expires); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ConsumeAuthFlow(ctx context.Context, hash, binding string, now int64) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var encrypted string
	if err = tx.QueryRowContext(ctx, "SELECT ciphertext FROM auth_flows WHERE state_hash=? AND binding_hash=? AND expires>?", hash, binding, now).Scan(&encrypted); err != nil {
		return "", authStateError(err)
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM auth_flows WHERE state_hash=? AND binding_hash=? AND expires>?", hash, binding, now)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil {
		return "", err
	} else if n != 1 {
		return "", authstate.ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return encrypted, nil
}

func (s *Store) RotateAuthSession(ctx context.Context, previous string, next authstate.Session, now, idle int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if previous != "" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE session_hash=?", previous); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE expires<=? OR last_seen<=?", now, now-idle); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO auth_sessions VALUES(?,?,?,?,?,?,?,?,?,?)", next.Hash, next.MemberID, next.Issuer, next.Subject, next.DisplayName, next.CSRF, next.Ciphertext, next.Created, next.LastSeen, next.Expires); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) AuthSession(ctx context.Context, hash string) (authstate.Session, error) {
	next := authstate.Session{Hash: hash}
	err := s.db.QueryRowContext(ctx, "SELECT member_id,issuer,subject,display_name,csrf,ciphertext,created,last_seen,expires FROM auth_sessions WHERE session_hash=?", hash).Scan(&next.MemberID, &next.Issuer, &next.Subject, &next.DisplayName, &next.CSRF, &next.Ciphertext, &next.Created, &next.LastSeen, &next.Expires)
	return next, authStateError(err)
}

func (s *Store) SwapAuthCiphertext(ctx context.Context, hash, previous, next string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	query := "SELECT 1 FROM auth_sessions WHERE session_hash=? AND ciphertext=?"
	if s.db.Dialect() != "sqlite" {
		query += " FOR UPDATE"
	}
	var matched int
	if err = tx.QueryRowContext(ctx, query, hash, previous).Scan(&matched); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	// A matching CAS succeeds even if its value is unchanged. Do not derive
	// that decision from driver-dependent changed-versus-matched row counts.
	if previous != next {
		if _, err = tx.ExecContext(ctx, "UPDATE auth_sessions SET ciphertext=? WHERE session_hash=?", next, hash); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) TouchAuthSession(ctx context.Context, hash string, now, idle int64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	query := "SELECT last_seen FROM auth_sessions WHERE session_hash=? AND expires>? AND last_seen>?"
	if s.db.Dialect() != "sqlite" {
		query += " FOR UPDATE"
	}
	var lastSeen int64
	if err = tx.QueryRowContext(ctx, query, hash, now, now-idle).Scan(&lastSeen); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if now-lastSeen >= 60 {
		if _, err = tx.ExecContext(ctx, "UPDATE auth_sessions SET last_seen=? WHERE session_hash=?", now, hash); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) DeleteAuthSession(ctx context.Context, hash string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM auth_sessions WHERE session_hash=?", hash)
	return err
}

func (s *Store) ConsumeAuthSession(ctx context.Context, hash string) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var encrypted string
	if err = tx.QueryRowContext(ctx, "SELECT ciphertext FROM auth_sessions WHERE session_hash=?", hash).Scan(&encrypted); err != nil {
		return "", authStateError(err)
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE session_hash=?", hash)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil {
		return "", err
	} else if n != 1 {
		return "", authstate.ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return encrypted, nil
}

func (s *Store) BindAuthAdministrator(ctx context.Context, key, subject string) error {
	encoded, err := json.Marshal(subject)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO NOTHING", key, string(encoded))
	return err
}

func (s *Store) AuthAdministrator(ctx context.Context, key string) (string, error) {
	var encoded, subject string
	if err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&encoded); err != nil {
		return "", authStateError(err)
	}
	err := json.Unmarshal([]byte(encoded), &subject)
	return subject, err
}

var _ authstate.Store = (*Store)(nil)
