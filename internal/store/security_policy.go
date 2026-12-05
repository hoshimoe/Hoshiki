package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type SecurityPolicy struct {
	CommentMinIntervalSeconds int  `json:"comment_min_interval_seconds"`
	CommentWindowMinutes      int  `json:"comment_window_minutes"`
	CommentWindowLimit        int  `json:"comment_window_limit"`
	CommentDailyLimit         int  `json:"comment_daily_limit"`
	CommentsPaused            bool `json:"comments_paused"`
	ModerationRequired        bool `json:"moderation_required"`
	AllowCommentLinks         bool `json:"allow_comment_links"`
	GlobalCommentsEnabled     bool `json:"global_comments_enabled"`
}

type SecurityPolicyPatch struct {
	CommentMinIntervalSeconds *int  `json:"comment_min_interval_seconds,omitempty"`
	CommentWindowMinutes      *int  `json:"comment_window_minutes,omitempty"`
	CommentWindowLimit        *int  `json:"comment_window_limit,omitempty"`
	CommentDailyLimit         *int  `json:"comment_daily_limit,omitempty"`
	CommentsPaused            *bool `json:"comments_paused,omitempty"`
	ModerationRequired        *bool `json:"moderation_required,omitempty"`
	AllowCommentLinks         *bool `json:"allow_comment_links,omitempty"`
	GlobalCommentsEnabled     *bool `json:"global_comments_enabled,omitempty"`
}

func DefaultSecurityPolicy() SecurityPolicy {
	return SecurityPolicy{CommentMinIntervalSeconds: 15, CommentWindowMinutes: 10, CommentWindowLimit: 10, CommentDailyLimit: 50, GlobalCommentsEnabled: true}
}

func (p SecurityPolicy) Validate() error {
	if p.CommentMinIntervalSeconds < 1 || p.CommentMinIntervalSeconds > 3600 || p.CommentWindowMinutes < 1 || p.CommentWindowMinutes > 1440 || p.CommentWindowLimit < 1 || p.CommentWindowLimit > 1000 || p.CommentDailyLimit < 1 || p.CommentDailyLimit > 10000 {
		return ErrInvalid
	}
	return nil
}

func decodeSecurityPolicy(raw []byte) (SecurityPolicy, error) {
	p := DefaultSecurityPolicy()
	if json.Unmarshal(raw, &p) != nil {
		return p, ErrInvalid
	}
	return p, p.Validate()
}

func securityPolicy(ctx context.Context, q querier) (SecurityPolicy, error) {
	p := DefaultSecurityPolicy()
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='security_policy'").Scan(&raw)
	if err == nil {
		if json.Unmarshal([]byte(raw), &p) != nil {
			return p, ErrInvalid
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	err = q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='comments'").Scan(&raw)
	if err == nil {
		var comments CommentPolicy
		if json.Unmarshal([]byte(raw), &comments) != nil {
			return p, ErrInvalid
		}
		p.CommentsPaused, p.ModerationRequired, p.AllowCommentLinks = comments.Paused, comments.Moderated, comments.AllowLinks
	} else if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	return p, p.Validate()
}

func (s *Store) SecurityPolicy(ctx context.Context) (SecurityPolicy, error) {
	return securityPolicy(ctx, s.db)
}

func (s *Store) SetSecurityPolicy(ctx context.Context, actor string, patch SecurityPolicyPatch, key string) (SecurityPolicy, error) {
	if actor == "" {
		return SecurityPolicy{}, ErrForbidden
	}
	encoded, _ := json.Marshal(patch)
	if string(encoded) == "{}" {
		return SecurityPolicy{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SecurityPolicy{}, err
	}
	defer tx.Rollback()
	var result SecurityPolicy
	if ok, err := replay(ctx, tx, actor, "security.policy", key, patch, &result); err != nil || ok {
		return result, err
	}
	result, err = securityPolicy(ctx, tx)
	if err != nil {
		return result, err
	}
	if json.Unmarshal(encoded, &result) != nil {
		return result, ErrInvalid
	}
	if err = result.Validate(); err != nil {
		return result, err
	}
	value, _ := json.Marshal(result)
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('security_policy',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(value)); err != nil {
		return result, err
	}
	comments, _ := json.Marshal(CommentPolicy{Paused: result.CommentsPaused, Moderated: result.ModerationRequired, AllowLinks: result.AllowCommentLinks})
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('comments',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(comments)); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "security.policy", "site", ""); err != nil {
		return result, err
	}
	if err = remember(ctx, tx, actor, "security.policy", key, patch, result); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

type CommentAccess struct {
	CanComment bool      `json:"can_comment"`
	Restricted bool      `json:"restricted"`
	Until      time.Time `json:"until"`
	Reason     string    `json:"reason"`
	Paused     bool      `json:"paused"`
}

func (s *Store) CanComment(ctx context.Context, memberID string) (CommentAccess, error) {
	policy, err := s.SecurityPolicy(ctx)
	if err != nil {
		return CommentAccess{}, err
	}
	result := CommentAccess{CanComment: memberID != "" && !policy.CommentsPaused && policy.GlobalCommentsEnabled, Paused: policy.CommentsPaused || !policy.GlobalCommentsEnabled}
	if memberID == "" {
		return result, nil
	}
	var until, reason string
	err = s.db.QueryRowContext(ctx, "SELECT until_time,reason FROM restrictions WHERE member_id=?", memberID).Scan(&until, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if until == "" || parseTime(until).After(time.Now()) {
		result.CanComment, result.Restricted, result.Reason = false, true, reason
		if until != "" {
			result.Until = parseTime(until)
		}
	}
	return result, nil
}
