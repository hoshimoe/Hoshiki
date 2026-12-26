package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

func (s *Store) NotificationsReady(ctx context.Context) error {
	for _, query := range []string{
		"SELECT id,enabled,owner_email FROM notification_runtime LIMIT 0",
		"SELECT member_id,email,verified,replies,verify_hash,verify_expiry,unsubscribe_token,updated_at FROM notification_preferences LIMIT 0",
		"SELECT id,event_key,kind,comment_id,member_id,recipient,token,created_at,due_at,attempts,status,lease_until,claim,last_error FROM notification_outbox LIMIT 0",
		"SELECT id,recipient,created_at FROM notification_attempts LIMIT 0",
		"SELECT id,member_id,recipient_hash,created_at FROM notification_requests LIMIT 0",
		"SELECT member_id,enabled,email_hash,updated_at FROM member_avatars LIMIT 0",
		"SELECT id,owner_id,site_owned,label,media_id,status,created_at FROM emotes LIMIT 0",
	} {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return fmt.Errorf("notification schema unavailable; run init: %w", err)
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM notification_runtime WHERE id=1").Scan(&count); err != nil {
		return err
	}
	if count != 1 {
		return errors.New("notification runtime unavailable; run init")
	}
	return nil
}

func (s *Store) ClaimNotification(ctx context.Context, ratePerMinute, maxAttempts int) (*NotificationJob, error) {
	// Lock-free probe first so empty queues never acquire SQLite's write lock every tick.
	var probeEnabled bool
	if err := s.db.QueryRowContext(ctx, "SELECT enabled FROM notification_runtime WHERE id=1").Scan(&probeEnabled); err != nil {
		return nil, err
	}
	if !probeEnabled {
		return nil, nil
	}
	probeNow := time.Now().Unix()
	var hasDue int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM notification_outbox WHERE (attempts>=? AND status='pending') OR (status='pending' AND due_at<=?) OR (status='sending' AND lease_until<=?) LIMIT 1", maxAttempts, probeNow, probeNow).Scan(&hasDue); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var enabled bool
	var owner string
	if err = tx.QueryRowContext(ctx, "SELECT enabled,owner_email FROM notification_runtime WHERE id=1").Scan(&enabled, &owner); err != nil {
		return nil, err
	}
	if !enabled {
		return nil, nil
	}
	now := time.Now().Unix()
	if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='failed',token='',recipient='',claim='' WHERE attempts>=? AND (status='pending' OR (status='sending' AND lease_until<=?))", maxAttempts, now); err != nil {
		return nil, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM notification_attempts WHERE created_at>?", now-60).Scan(&count); err != nil {
		return nil, err
	}
	if count >= ratePerMinute {
		return nil, tx.Commit()
	}
	var job NotificationJob
	var created int64
	err = tx.QueryRowContext(ctx, `SELECT id,kind,comment_id,member_id,recipient,token,attempts,created_at FROM notification_outbox WHERE attempts<? AND ((status='pending' AND due_at<=?) OR (status='sending' AND lease_until<=?)) ORDER BY due_at,id LIMIT 1`, maxAttempts, now, now).Scan(&job.ID, &job.Kind, &job.CommentID, &job.MemberID, &job.Recipient, &job.Token, &job.Attempts, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	valid := created > now-86400
	if job.Kind == "verify" {
		p, err := readNotificationPreferences(ctx, tx, job.MemberID)
		if err != nil {
			return nil, err
		}
		valid = valid && p.Email == job.Recipient && !p.Verified && p.verifyExpiry > now && p.verifyHash == notificationDigest(job.Token)
	} else {
		policy, err := securityPolicy(ctx, tx)
		if err != nil {
			return nil, err
		}
		valid = valid && policy.GlobalCommentsEnabled
		comment, err := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=?", job.CommentID))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if errors.Is(err, ErrNotFound) {
			valid = false
		}
		entry, err := entryQuery(ctx, tx, comment.EntryID, true)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if errors.Is(err, ErrNotFound) {
			valid = false
		}
		job.Title, job.AuthorName, job.Body, job.Pending = entry.Title, comment.AuthorName, comment.Body, comment.Status == "pending"
		parts := []Comment{comment}
		if err = populateCommentParts(ctx, tx, parts); err != nil {
			return nil, err
		}
		job.Body = ""
		for _, part := range parts[0].BodyParts {
			if part.Emote != nil {
				job.Body += "[" + part.Emote.Label + "]"
			} else if part.Link != nil {
				job.Body += part.Link.Text
			} else {
				job.Body += part.Text
			}
		}
		prefix := "posts"
		if policy, policyErr := readingPolicy(ctx, tx, 7); policyErr == nil {
			prefix = policy.PostURLPrefix
		}
		job.EntryPath = EntryPathWithPrefix(entry, prefix)
		job.EntryPath += "#comment-" + comment.ID
		switch job.Kind {
		case "owner":
			valid = valid && job.Recipient == owner && (comment.Status == "pending" || comment.Status == "published")
		case "reply":
			p, err := readNotificationPreferences(ctx, tx, job.MemberID)
			if err != nil {
				return nil, err
			}
			valid = valid && p.Email == job.Recipient && p.Verified && p.Replies && p.unsubscribe == job.Token && comment.Status == "published" && comment.MemberID != job.MemberID
		default:
			valid = false
		}
	}
	if !valid {
		_, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',token='',recipient='',claim='' WHERE id=?", job.ID)
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	recipientHash := notificationDigest(job.Recipient)
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM notification_attempts WHERE recipient=? AND created_at>?", recipientHash, now-60).Scan(&count); err != nil {
		return nil, err
	}
	if count >= 3 {
		if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='pending',due_at=?,lease_until=0,claim='' WHERE id=?", now+60, job.ID); err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	job.Claim = ID()
	job.Attempts++
	if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='sending',attempts=?,lease_until=?,claim=? WHERE id=?", job.Attempts, now+60, job.Claim, job.ID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO notification_attempts VALUES(?,?,?)", ID(), recipientHash, now); err != nil {
		return nil, err
	}
	return &job, tx.Commit()
}

func (s *Store) FinishNotification(ctx context.Context, job NotificationJob, errorCode string, permanent bool, maxAttempts int) error {
	if job.Attempts < 1 || maxAttempts < 1 || !contains([]string{"", "smtp_configuration", "message_invalid", "smtp_connect", "smtp_protocol", "smtp_tls_required", "smtp_tls", "smtp_auth", "smtp_envelope", "smtp_recipient", "smtp_data", "smtp_delivery", "delivery_configuration", "delivery_connect", "delivery_protocol", "delivery_auth", "delivery_recipient", "delivery_unavailable", "delivery_failed"}, errorCode) {
		return ErrInvalid
	}
	status, due := "sent", time.Now().Unix()
	if errorCode != "" {
		status = "pending"
		delay := time.Minute << min(job.Attempts-1, 6)
		due = time.Now().Add(delay).Unix()
		if permanent || job.Attempts >= maxAttempts {
			status = "failed"
		}
	}
	result, err := s.db.ExecContext(ctx, "UPDATE notification_outbox SET status=?,due_at=?,lease_until=0,claim='',last_error=?,token=CASE WHEN ? IN ('sent','failed') THEN '' ELSE token END,recipient=CASE WHEN ? IN ('sent','failed') THEN '' ELSE recipient END WHERE id=? AND claim=? AND status='sending'", status, due, errorCode, status, status, job.ID, job.Claim)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows != 1 {
		return ErrConflict
	}
	return err
}

func (s *Store) CancelRestoredNotifications(ctx context.Context) error {
	exists, err := s.db.TableExists(ctx, "notification_outbox")
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status=CASE WHEN status='sent' THEN 'sent' ELSE 'cancelled' END,recipient='',token='',lease_until=0,claim=''"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_preferences SET verify_hash='',verify_expiry=0,replies=CASE WHEN verified=0 THEN 0 ELSE replies END"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE notification_runtime SET enabled=0"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CleanNotifications(ctx context.Context) error {
	cutoff := time.Now().Add(-24 * time.Hour).Unix()
	for _, statement := range []string{
		"DELETE FROM notification_attempts WHERE id IN (SELECT id FROM (SELECT id FROM notification_attempts WHERE created_at<? LIMIT 1000) expired)",
		"DELETE FROM notification_requests WHERE id IN (SELECT id FROM (SELECT id FROM notification_requests WHERE created_at<? LIMIT 1000) expired)",
	} {
		if _, err := s.db.ExecContext(ctx, statement, cutoff); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE notification_preferences SET verify_hash='',verify_expiry=0 WHERE member_id IN (SELECT member_id FROM (SELECT member_id FROM notification_preferences WHERE verify_expiry>0 AND verify_expiry<? LIMIT 1000) expired)", time.Now().Unix()); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM idempotency WHERE (actor,operation,key) IN (SELECT actor,operation,key FROM (SELECT actor,operation,key FROM idempotency WHERE operation IN ('notifications.preferences','avatar.preferences') AND created_at<? LIMIT 1000) expired)", stamp(time.Now().Add(-24*time.Hour))); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',recipient='',token='',claim='',lease_until=0 WHERE id IN (SELECT id FROM (SELECT id FROM notification_outbox WHERE created_at<? AND status IN ('pending','sending') AND lease_until<=? LIMIT 1000) expired)", cutoff, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM notification_outbox WHERE id IN (SELECT id FROM (SELECT id FROM notification_outbox WHERE created_at<? AND status IN ('sent','failed','cancelled') LIMIT 1000) expired)", time.Now().Add(-7*24*time.Hour).Unix())
	return err
}
