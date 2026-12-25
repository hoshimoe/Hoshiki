package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/hoshimoe/hoshiki/internal/database"
)

var ErrNotificationsUnavailable = errors.New("email notifications unavailable")

type NotificationPreferences struct {
	Available           bool   `json:"available"`
	Email               string `json:"email"`
	Verified            bool   `json:"verified"`
	Replies             bool   `json:"replies"`
	PendingVerification bool   `json:"pending_verification"`
}

type notificationPreference struct {
	NotificationPreferences
	verifyHash   string
	verifyExpiry int64
	unsubscribe  string
}

type NotificationJob struct {
	ID, Claim, Kind, MemberID, Recipient, Token, CommentID string
	Title, AuthorName, Body, EntryPath                     string
	Pending                                                bool
	Attempts                                               int
}

const notificationSchema = `
CREATE TABLE IF NOT EXISTS notification_runtime(id INTEGER PRIMARY KEY CHECK(id=1),enabled INTEGER NOT NULL,owner_email TEXT NOT NULL);
INSERT INTO notification_runtime VALUES(1,0,'') ON CONFLICT(id) DO NOTHING;
CREATE TABLE IF NOT EXISTS notification_preferences(member_id TEXT PRIMARY KEY,email TEXT NOT NULL,verified INTEGER NOT NULL,replies INTEGER NOT NULL,verify_hash TEXT NOT NULL,verify_expiry INTEGER NOT NULL,unsubscribe_token TEXT NOT NULL,updated_at INTEGER NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS notification_verify_hash ON notification_preferences(verify_hash) WHERE verify_hash<>'';
CREATE TABLE IF NOT EXISTS notification_outbox(id TEXT PRIMARY KEY,event_key TEXT NOT NULL UNIQUE,kind TEXT NOT NULL,comment_id TEXT NOT NULL,member_id TEXT NOT NULL,recipient TEXT NOT NULL,token TEXT NOT NULL,created_at INTEGER NOT NULL,due_at INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,status TEXT NOT NULL DEFAULT 'pending',lease_until INTEGER NOT NULL DEFAULT 0,claim TEXT NOT NULL DEFAULT '',last_error TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS notification_outbox_due ON notification_outbox(status,due_at,lease_until);
CREATE TABLE IF NOT EXISTS notification_attempts(id TEXT PRIMARY KEY,recipient TEXT NOT NULL,created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS notification_attempts_time ON notification_attempts(created_at);
CREATE TABLE IF NOT EXISTS notification_requests(id TEXT PRIMARY KEY,member_id TEXT NOT NULL,recipient_hash TEXT NOT NULL,created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS notification_requests_time ON notification_requests(created_at);
`

func notificationToken() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func notificationDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func validNotificationToken(value string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func notificationEmail(value string) (string, error) {
	value = strings.TrimSpace(value)
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || len(value) > 254 || strings.ContainsAny(value, "\r\n") {
		return "", ErrInvalid
	}
	index := strings.LastIndexByte(value, '@')
	return value[:index+1] + strings.ToLower(value[index+1:]), nil
}

func readNotificationPreferences(ctx context.Context, q querier, memberID string) (notificationPreference, error) {
	var p notificationPreference
	err := q.QueryRowContext(ctx, `SELECT email,verified,replies,verify_hash,verify_expiry,unsubscribe_token FROM notification_preferences WHERE member_id=?`, memberID).Scan(&p.Email, &p.Verified, &p.Replies, &p.verifyHash, &p.verifyExpiry, &p.unsubscribe)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.PendingVerification = !p.Verified && p.verifyHash != "" && p.verifyExpiry > time.Now().Unix()
	return p, err
}

type VerifiedEmailRepository interface {
	SyncVerifiedEmail(ctx context.Context, memberID, email string) error
}

var _ VerifiedEmailRepository = (*Store)(nil)

func (s *Store) NotificationPreferences(ctx context.Context, memberID string) (NotificationPreferences, error) {
	p, err := readNotificationPreferences(ctx, s.db, memberID)
	return p.NotificationPreferences, err
}

// SyncVerifiedEmail upserts a member's verified email from an identity provider.
// The provider email stays authoritative for both notifications and Gravatar
// while preserving the member's reply-notification toggle and unsubscribe token.
func (s *Store) SyncVerifiedEmail(ctx context.Context, memberID, email string) error {
	if memberID == "" {
		return ErrForbidden
	}
	normalized, err := notificationEmail(email)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existingEmail string
	var existingVerified bool
	err = tx.QueryRowContext(ctx, "SELECT email,verified FROM notification_preferences WHERE member_id=?", memberID).Scan(&existingEmail, &existingVerified)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = tx.ExecContext(ctx, "INSERT INTO notification_preferences VALUES(?,?,?,?,?,?,?,?)", memberID, normalized, 1, 0, "", 0, "", time.Now().Unix()); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if existingEmail == normalized && existingVerified {
		return nil
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_preferences SET email=?,verified=1,verify_hash='',verify_expiry=0,updated_at=? WHERE member_id=?", normalized, time.Now().Unix(), memberID); err != nil {
		return err
	}
	if existingEmail != normalized {
		if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',token='',recipient='' WHERE member_id=? AND status IN ('pending','sending')", memberID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE member_avatars SET email_hash=?,updated_at=? WHERE member_id=? AND enabled=1", gravatarHash(normalized), now(), memberID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ConfigureNotifications(ctx context.Context, enabled bool, ownerEmail string) error {
	if enabled {
		var err error
		ownerEmail, err = notificationEmail(ownerEmail)
		if err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx, "UPDATE notification_runtime SET enabled=?,owner_email=? WHERE id=1", enabled, ownerEmail)
	return err
}

func (s *Store) SetNotificationPreferences(ctx context.Context, memberID, email string, replies bool, key string, available bool) (NotificationPreferences, error) {
	return s.changeNotificationPreferences(ctx, memberID, email, replies, key, available, false)
}

func (s *Store) ResendNotificationVerification(ctx context.Context, memberID, key string, available bool) (NotificationPreferences, error) {
	return s.changeNotificationPreferences(ctx, memberID, "", false, key, available, true)
}

func (s *Store) changeNotificationPreferences(ctx context.Context, memberID, email string, replies bool, key string, available, resend bool) (NotificationPreferences, error) {
	if memberID == "" {
		return NotificationPreferences{}, ErrForbidden
	}
	var err error
	if email != "" {
		email, err = notificationEmail(email)
		if err != nil {
			return NotificationPreferences{}, err
		}
	}
	input := struct {
		Email           string
		Replies, Resend bool
	}{email, replies, resend}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return NotificationPreferences{}, err
	}
	defer tx.Rollback()
	var result NotificationPreferences
	if ok, err := replay(ctx, tx, memberID, "notifications.preferences", key, input, &result); err != nil || ok {
		return result, err
	}
	p, err := readNotificationPreferences(ctx, tx, memberID)
	if err != nil {
		return result, err
	}
	if resend {
		if p.Email == "" || p.Verified {
			return result, ErrInvalid
		}
		email, replies = p.Email, p.Replies
	}
	if replies && email == "" {
		return result, ErrInvalid
	}
	if (replies || resend) && !available {
		return result, ErrNotificationsUnavailable
	}
	changed := email != p.Email
	if changed {
		p.Verified = false
		p.verifyHash, p.verifyExpiry = "", 0
		if _, err = tx.ExecContext(ctx, "UPDATE member_avatars SET enabled=0,email_hash='' WHERE member_id=?", memberID); err != nil {
			return result, err
		}
	}
	if !replies || changed || resend {
		if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',token='',recipient='' WHERE member_id=? AND status IN ('pending','sending')", memberID); err != nil {
			return result, err
		}
	}
	var token string
	if (replies || resend) && !p.Verified && (resend || changed || !p.Replies || p.verifyExpiry <= time.Now().Unix()) {
		var recent, hourly int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM notification_requests WHERE (member_id=? OR recipient_hash=?) AND created_at>?`, memberID, notificationDigest(email), time.Now().Add(-time.Minute).Unix()).Scan(&recent); err != nil {
			return result, err
		}
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM notification_requests WHERE (member_id=? OR recipient_hash=?) AND created_at>?`, memberID, notificationDigest(email), time.Now().Add(-time.Hour).Unix()).Scan(&hourly); err != nil {
			return result, err
		}
		if recent > 0 || hourly >= 5 {
			return result, ErrRateLimited
		}
		token, err = notificationToken()
		if err != nil {
			return result, err
		}
		p.verifyHash, p.verifyExpiry = notificationDigest(token), time.Now().Add(30*time.Minute).Unix()
	}
	if replies && (!p.Replies || changed || p.unsubscribe == "") {
		p.unsubscribe, err = notificationToken()
		if err != nil {
			return result, err
		}
	}
	if email == "" {
		p.Verified, p.unsubscribe = false, ""
		p.verifyHash, p.verifyExpiry = "", 0
	}
	p.Email, p.Replies = email, replies
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_preferences VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(member_id) DO UPDATE SET email=excluded.email,verified=excluded.verified,replies=excluded.replies,verify_hash=excluded.verify_hash,verify_expiry=excluded.verify_expiry,unsubscribe_token=excluded.unsubscribe_token,updated_at=excluded.updated_at`, memberID, p.Email, p.Verified, p.Replies, p.verifyHash, p.verifyExpiry, p.unsubscribe, time.Now().Unix())
	if err != nil {
		return result, err
	}
	if token != "" {
		if err = enqueueNotification(ctx, tx, "verify:"+p.verifyHash, "verify", "", memberID, p.Email, token); err != nil {
			return result, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO notification_requests VALUES(?,?,?,?)", ID(), memberID, notificationDigest(email), time.Now().Unix()); err != nil {
			return result, err
		}
	}
	if email == "" {
		if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET recipient='',token='' WHERE member_id=?", memberID); err != nil {
			return result, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE idempotency SET result='{"available":false,"email":"","verified":false,"replies":false,"pending_verification":false}' WHERE actor=? AND operation='notifications.preferences'`, memberID); err != nil {
			return result, err
		}
	}
	p.PendingVerification = !p.Verified && p.verifyHash != "" && p.verifyExpiry > time.Now().Unix()
	result = p.NotificationPreferences
	if err = remember(ctx, tx, memberID, "notifications.preferences", key, input, result); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, memberID, "notifications.preferences", memberID, ""); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *Store) VerifyNotificationEmail(ctx context.Context, token string) (NotificationPreferences, error) {
	if !validNotificationToken(token) {
		return NotificationPreferences{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return NotificationPreferences{}, err
	}
	defer tx.Rollback()
	var memberID string
	err = tx.QueryRowContext(ctx, "SELECT member_id FROM notification_preferences WHERE verify_hash=? AND verify_expiry>?", notificationDigest(token), time.Now().Unix()).Scan(&memberID)
	if err != nil {
		return NotificationPreferences{}, notFound(err)
	}
	current, err := readNotificationPreferences(ctx, tx, memberID)
	if err != nil {
		return NotificationPreferences{}, err
	}
	if current.Verified {
		return current.NotificationPreferences, nil
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_preferences SET verified=1 WHERE member_id=?", memberID); err != nil {
		return NotificationPreferences{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',token='',recipient='' WHERE member_id=? AND kind='verify' AND status IN ('pending','sending')", memberID); err != nil {
		return NotificationPreferences{}, err
	}
	p, err := readNotificationPreferences(ctx, tx, memberID)
	if err != nil {
		return NotificationPreferences{}, err
	}
	if err = audit(ctx, tx, memberID, "notifications.verified", memberID, ""); err != nil {
		return NotificationPreferences{}, err
	}
	return p.NotificationPreferences, tx.Commit()
}

func (s *Store) UnsubscribeNotifications(ctx context.Context, token string) error {
	if !validNotificationToken(token) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var memberID string
	if err = tx.QueryRowContext(ctx, "SELECT member_id FROM notification_preferences WHERE unsubscribe_token=?", token).Scan(&memberID); err != nil {
		return notFound(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_preferences SET replies=0 WHERE member_id=?", memberID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',token='',recipient='' WHERE member_id=? AND status IN ('pending','sending')", memberID); err != nil {
		return err
	}
	if err = audit(ctx, tx, memberID, "notifications.unsubscribed", memberID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func enqueueNotification(ctx context.Context, tx *database.Tx, eventKey, kind, commentID, memberID, recipient, token string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notification_outbox(id,event_key,kind,comment_id,member_id,recipient,token,created_at,due_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(event_key) DO NOTHING`, ID(), eventKey, kind, commentID, memberID, recipient, token, time.Now().Unix(), time.Now().Unix())
	return err
}

func enqueueCommentNotifications(ctx context.Context, tx *database.Tx, c Comment) error {
	var enabled bool
	var owner string
	if err := tx.QueryRowContext(ctx, "SELECT enabled,owner_email FROM notification_runtime WHERE id=1").Scan(&enabled, &owner); err != nil {
		return err
	}
	if !enabled || (c.Status != "published" && c.Status != "pending") {
		return nil
	}
	if owner != "" {
		if err := enqueueNotification(ctx, tx, "owner:"+c.ID, "owner", c.ID, "", owner, ""); err != nil {
			return err
		}
	}
	if c.Status != "published" || c.ParentID == "" {
		return nil
	}
	var memberID string
	if err := tx.QueryRowContext(ctx, "SELECT member_id FROM comments WHERE id=? AND entry_id=?", c.ParentID, c.EntryID).Scan(&memberID); err != nil {
		return err
	}
	if memberID == "" || memberID == c.MemberID {
		return nil
	}
	p, err := readNotificationPreferences(ctx, tx, memberID)
	if err != nil {
		return err
	}
	if !p.Verified || !p.Replies {
		return nil
	}
	return enqueueNotification(ctx, tx, "reply:"+c.ID+":"+memberID, "reply", c.ID, memberID, p.Email, p.unsubscribe)
}
