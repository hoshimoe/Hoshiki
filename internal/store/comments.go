package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/database"
)

var commentLink = regexp.MustCompile(`(?i)(https?\s*:|www\.|\[[^\]]*\]\s*\(|<\s*a(?:\s|>)|[a-z][a-z0-9+.-]*://)`)

func ContainsLink(text string) bool {
	normalized := strings.Map(func(r rune) rune {
		if r >= 0xff01 && r <= 0xff5e {
			return r - 0xfee0
		}
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, html.UnescapeString(text))
	return commentLink.MatchString(normalized)
}
func commentPolicy(ctx context.Context, q querier) (CommentPolicy, error) {
	var value string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='comments'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return CommentPolicy{}, nil
	}
	if err != nil {
		return CommentPolicy{}, err
	}
	var p CommentPolicy
	err = json.Unmarshal([]byte(value), &p)
	return p, err
}
func (s *Store) CommentPolicy(ctx context.Context) (CommentPolicy, error) {
	return commentPolicy(ctx, s.db)
}
func (s *Store) SetCommentPolicy(ctx context.Context, actor string, p CommentPolicy) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	data, _ := json.Marshal(p)
	_, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('comments',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(data))
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "comments.policy", "site", ""); err != nil {
		return err
	}
	return tx.Commit()
}

const commentSelect = "SELECT id,entry_id,coalesce(parent_id,''),member_id,author_name,body,status,revision,created_at,updated_at,legacy_id FROM comments"

type scanner interface{ Scan(...any) error }

func scanComment(row scanner) (Comment, error) {
	var c Comment
	var created, updated string
	err := row.Scan(&c.ID, &c.EntryID, &c.ParentID, &c.MemberID, &c.AuthorName, &c.Body, &c.Status, &c.Revision, &created, &updated, &c.LegacyID)
	c.CreatedAt = parseTime(created)
	c.UpdatedAt = parseTime(updated)
	return c, notFound(err)
}
func (s *Store) AddComment(ctx context.Context, actor string, in CommentInput, key string) (Comment, error) {
	if actor == "" {
		return Comment{}, ErrForbidden
	}
	in.Body = strings.TrimSpace(in.Body)
	if !utf8.ValidString(in.Body) || len(in.Body) > 32768 || utf8.RuneCountInString(in.Body) < 1 || utf8.RuneCountInString(in.Body) > 5000 || len(in.AuthorName) > 200 {
		return Comment{}, ErrInvalid
	}
	if strings.TrimSpace(in.AuthorName) == "" {
		in.AuthorName = "讀者"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Comment{}, err
	}
	defer tx.Rollback()
	var result Comment
	entry, err := entryQuery(ctx, tx, in.EntryID, true)
	if err != nil {
		return result, err
	}
	policy, err := securityPolicy(ctx, tx)
	if err != nil {
		return result, err
	}
	if !policy.GlobalCommentsEnabled {
		return result, ErrForbidden
	}
	if ok, err := replay(ctx, tx, actor, "comment.create", key, in, &result); err != nil || ok {
		if ok {
			current, readErr := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=? AND member_id=?", result.ID, actor))
			if readErr != nil {
				return Comment{}, readErr
			}
			if current.Status != "published" && current.Status != "pending" {
				current.Body = ""
			}
			items := []Comment{current}
			if err := populateCommentParts(ctx, tx, items); err != nil {
				return Comment{}, err
			}
			current = items[0]
			return current, nil
		}
		return result, err
	}
	if policy.CommentsPaused || !entry.AllowComments {
		return result, ErrForbidden
	}
	if !policy.AllowCommentLinks && ContainsLink(in.Body) {
		return result, ErrInvalid
	}
	var until string
	err = tx.QueryRowContext(ctx, "SELECT until_time FROM restrictions WHERE member_id=?", actor).Scan(&until)
	if err == nil && (until == "" || parseTime(until).After(time.Now())) {
		return result, ErrForbidden
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if in.ParentID != "" {
		parent, err := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=? AND entry_id=?", in.ParentID, in.EntryID))
		if err != nil {
			return result, ErrInvalid
		}
		if parent.Status != "published" && !(parent.Status == "pending" && parent.MemberID == actor) {
			return result, ErrInvalid
		}
	}
	var recent, day int
	var last sql.NullString
	now := time.Now().UTC()
	windowStart := now.Add(-time.Duration(policy.CommentWindowMinutes) * time.Minute)
	intervalStart := now.Add(-time.Duration(policy.CommentMinIntervalSeconds) * time.Second)
	lookback := windowStart
	if intervalStart.Before(lookback) {
		lookback = intervalStart
	}
	err = tx.QueryRowContext(ctx, "SELECT count(CASE WHEN created_at>? THEN 1 END),max(created_at) FROM comments WHERE member_id=? AND created_at>?", stamp(windowStart), actor, stamp(lookback)).Scan(&recent, &last)
	if err != nil {
		return result, err
	}
	if recent >= policy.CommentWindowLimit || (last.Valid && parseTime(last.String).After(intervalStart)) {
		return result, ErrRateLimited
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM comments WHERE member_id=? AND created_at>?", actor, stamp(time.Now().Add(-24*time.Hour))).Scan(&day); err != nil {
		return result, err
	}
	if day >= policy.CommentDailyLimit {
		return result, ErrRateLimited
	}
	var duplicate int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM comments WHERE member_id=? AND body=? AND created_at>?", actor, in.Body, stamp(time.Now().Add(-10*time.Minute))).Scan(&duplicate); err != nil {
		return result, err
	}
	if duplicate > 0 {
		return result, ErrConflict
	}
	status := "published"
	if policy.ModerationRequired {
		status = "pending"
	}
	if strings.TrimSpace(in.AuthorName) == "" {
		in.AuthorName = "讀者"
	}
	ts := nowTime()
	result = Comment{ID: ID(), EntryID: in.EntryID, ParentID: in.ParentID, MemberID: actor, AuthorName: in.AuthorName, Body: in.Body, Status: status, Revision: 1, CreatedAt: ts, UpdatedAt: ts}
	_, err = tx.ExecContext(ctx, "INSERT INTO comments VALUES(?,?,?,?,?,?,?,?,?,?,?)", result.ID, result.EntryID, nullString(result.ParentID), actor, result.AuthorName, result.Body, status, 1, stamp(result.CreatedAt), stamp(result.UpdatedAt), "")
	if err != nil {
		return result, err
	}
	if err = remember(ctx, tx, actor, "comment.create", key, in, result); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "comment.create", result.ID, ""); err != nil {
		return result, err
	}
	if err = enqueueCommentNotifications(ctx, tx, result); err != nil {
		return result, err
	}
	items := []Comment{result}
	if err = populateCommentParts(ctx, tx, items); err != nil {
		return result, err
	}
	result = items[0]
	return result, tx.Commit()
}
func (s *Store) ListComments(ctx context.Context, entryID, memberID string, admin bool, page, limit int) ([]Comment, int, error) {
	return s.ListCommentsOrdered(ctx, entryID, memberID, admin, page, limit, "")
}

func (s *Store) ListCommentsOrdered(ctx context.Context, entryID, memberID string, admin bool, page, limit int, requestedOrder string) ([]Comment, int, error) {
	return s.listCommentsOrdered(ctx, entryID, memberID, admin, page, limit, requestedOrder, false)
}

func (s *Store) PublicCommentSnapshot(ctx context.Context, entryID, memberID, order string) ([]Comment, error) {
	items, _, err := s.listCommentsOrdered(ctx, entryID, memberID, false, 0, 0, order, true)
	return items, err
}

func (s *Store) listCommentsOrdered(ctx context.Context, entryID, memberID string, admin bool, page, limit int, requestedOrder string, snapshot bool) ([]Comment, int, error) {
	if !admin {
		policy, err := s.SecurityPolicy(ctx)
		if err != nil {
			return nil, 0, err
		}
		if !policy.GlobalCommentsEnabled {
			return nil, 0, ErrForbidden
		}
		if _, err := s.Entry(ctx, entryID, true); err != nil {
			return nil, 0, err
		}
	}
	reading, err := s.ReadingPolicy(ctx, 7)
	if err != nil {
		return nil, 0, err
	}
	orderSQL := "ASC"
	if reading.ResolveCommentOrder(requestedOrder) == "newest" {
		orderSQL = "DESC"
	}
	args := []any{entryID}
	where := "entry_id=?"
	prefix := ""
	if admin && entryID == "" {
		where = "1=1"
		args = nil
	}
	if !admin {
		prefix = `WITH RECURSIVE visible(id,parent_id) AS (SELECT id,parent_id FROM comments WHERE entry_id=? AND (status='published' OR (?<>'' AND member_id=? AND status='pending')) UNION SELECT c.id,c.parent_id FROM comments c JOIN visible v ON c.id=v.parent_id WHERE c.entry_id=?) `
		where = "id IN (SELECT id FROM visible)"
		args = []any{entryID, memberID, memberID, entryID}
	}
	var total int
	query := prefix + commentSelect + " WHERE " + where + " ORDER BY created_at " + orderSQL + ",id " + orderSQL
	if !snapshot {
		page, limit = boundedPage(page, limit)
		if err := s.db.QueryRowContext(ctx, prefix+"SELECT count(*) FROM comments WHERE "+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, (page-1)*limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result := []Comment{}
	redactedIndexes := []int{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, 0, err
		}
		c.CanWithdraw = memberID != "" && memberID == c.MemberID && c.Status != "deleted"
		if c.Status == "deleted" || (!admin && c.Status != "published" && !(memberID != "" && c.Status == "pending" && c.MemberID == memberID)) {
			c.Body = ""
			c.AuthorName = ""
			redactedIndexes = append(redactedIndexes, len(result))
		}
		result = append(result, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	for chunk := range slices.Chunk(result, 100) {
		if err = s.hydrateComments(ctx, chunk, reading.GravatarEnabled, admin); err != nil {
			return nil, 0, err
		}
	}
	// Hydration, including the legacy avatar projection, must not restore an
	// identity whose comment content is hidden from this reader.
	for _, index := range redactedIndexes {
		result[index].AvatarURL = ""
		result[index].AuthorKey = ""
	}
	if snapshot {
		total = len(result)
	}
	return result, total, nil
}

func (s *Store) hydrateComments(ctx context.Context, result []Comment, gravatar, admin bool) error {
	members := []string{}
	seen := map[string]bool{}
	for _, comment := range result {
		if comment.MemberID != "" && !seen[comment.MemberID] && (comment.Status == "published" || comment.Status == "pending") {
			members = append(members, comment.MemberID)
			seen[comment.MemberID] = true
		}
	}
	avatars := map[string]string{}
	if gravatar && len(members) > 0 {
		var err error
		avatars, err = s.avatarURLs(ctx, members)
		if err != nil {
			return err
		}
	}
	publicKeys, err := s.memberPublicKeys(ctx, members)
	if err != nil {
		return err
	}
	for index := range result {
		if result[index].Status == "published" || result[index].Status == "pending" {
			result[index].AvatarURL = avatars[result[index].MemberID]
			result[index].AuthorKey = publicKeys[result[index].MemberID]
		}
		if !admin {
			result[index].MemberID = ""
		}
	}
	if err := s.projectLegacyCommentAvatars(ctx, result); err != nil {
		return err
	}
	return populateCommentParts(ctx, s.db, result)
}

func (s *Store) memberPublicKeys(ctx context.Context, members []string) (map[string]string, error) {
	result := map[string]string{}
	if len(members) == 0 {
		return result, nil
	}
	arguments := make([]any, 0, len(members))
	for _, member := range members {
		arguments = append(arguments, member)
	}
	query := "SELECT id,public_key FROM members WHERE id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(members)), ",") + ")"
	rows, err := s.db.QueryContext(ctx, query, arguments...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, key string
		if err = rows.Scan(&id, &key); err != nil {
			return result, err
		}
		if key != "" {
			result[id] = key
		}
	}
	return result, rows.Err()
}
func (s *Store) Comment(ctx context.Context, id string) (Comment, error) {
	return scanComment(s.db.QueryRowContext(ctx, commentSelect+" WHERE id=?", id))
}
func (s *Store) ChangeComment(ctx context.Context, actor, id string, expected int64, status, key string, admin bool) (Comment, error) {
	if actor == "" {
		return Comment{}, ErrForbidden
	}
	if !contains([]string{"published", "pending", "spam", "hidden", "deleted"}, status) {
		return Comment{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Comment{}, err
	}
	defer tx.Rollback()
	current, err := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=?", id))
	if err != nil {
		return current, err
	}
	if !admin && (current.MemberID != actor || status != "deleted") {
		return Comment{}, ErrForbidden
	}
	input := struct {
		ID       string
		Revision int64
		Status   string
	}{id, expected, status}
	var result Comment
	if ok, err := replay(ctx, tx, actor, "comment.state", key, input, &result); err != nil || ok {
		return result, err
	}
	if current.Revision != expected {
		return Comment{}, ErrConflict
	}
	_, err = tx.ExecContext(ctx, "UPDATE comments SET status=?,body=CASE WHEN ?='deleted' THEN '' ELSE body END,revision=revision+1,updated_at=? WHERE id=?", status, status, now(), id)
	if err != nil {
		return result, err
	}
	result, err = scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=?", id))
	if err != nil {
		return result, err
	}
	if err = remember(ctx, tx, actor, "comment.state", key, input, result); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "comment.state", id, status); err != nil {
		return result, err
	}
	if err = enqueueCommentNotifications(ctx, tx, result); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
func (s *Store) ModerateComments(ctx context.Context, actor string, ids []string, status string) ([]ActionResult, error) {
	if len(ids) == 0 || len(ids) > 100 {
		return nil, ErrInvalid
	}
	if !contains([]string{"pending", "published", "hidden", "spam", "deleted"}, status) {
		results := make([]ActionResult, 0, len(ids))
		for _, id := range ids {
			results = append(results, ActionResult{ID: id, OK: false, Error: ErrInvalid.Error()})
		}
		return results, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	results := make([]ActionResult, 0, len(ids))
	for _, id := range ids {
		row := ActionResult{ID: id}
		c, cErr := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=?", id))
		if cErr != nil {
			if !errors.Is(cErr, ErrNotFound) && !errors.Is(cErr, ErrInvalid) {
				return nil, cErr
			}
			row.Error = cErr.Error()
			results = append(results, row)
			continue
		}
		if _, err = tx.ExecContext(ctx, "UPDATE comments SET status=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?", status, now(), id, c.Revision); err != nil {
			return nil, err
		}
		if err = audit(ctx, tx, actor, "comment.state", id, status); err != nil {
			return nil, err
		}
		c.Status = status
		c.Revision++
		if err = enqueueCommentNotifications(ctx, tx, c); err != nil {
			return nil, err
		}
		row.OK = true
		results = append(results, row)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

// CommentPurgeRepository permanently removes comments. Direct replies move up
// to the removed comment's parent (or become top-level) so the rest of the
// thread stays connected.
type CommentPurgeRepository interface {
	PurgeComment(ctx context.Context, actor, id string, expected int64, key string, admin bool) error
	PurgeComments(ctx context.Context, actor string, ids []string) ([]ActionResult, error)
}

var _ CommentPurgeRepository = (*Store)(nil)

func purgeCommentTx(ctx context.Context, tx *database.Tx, actor string, c Comment) error {
	var parent any
	if c.ParentID != "" {
		parent = c.ParentID
	}
	if _, err := tx.ExecContext(ctx, "UPDATE comments SET parent_id=? WHERE parent_id=?", parent, c.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM notification_outbox WHERE comment_id=?", c.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM legacy_comment_avatars WHERE comment_id=?", c.ID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM comments WHERE id=?", c.ID)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return ErrNotFound
	}
	return audit(ctx, tx, actor, "comment.purge", c.ID, c.Status)
}

func (s *Store) PurgeComment(ctx context.Context, actor, id string, expected int64, key string, admin bool) error {
	if actor == "" {
		return ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	input := struct {
		ID       string
		Revision int64
	}{id, expected}
	var done bool
	if ok, err := replay(ctx, tx, actor, "comment.purge", key, input, &done); err != nil || ok {
		return err
	}
	current, err := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=?", id))
	if err != nil {
		return err
	}
	if !admin && current.MemberID != actor {
		return ErrForbidden
	}
	if current.Revision != expected {
		return ErrConflict
	}
	if err = purgeCommentTx(ctx, tx, actor, current); err != nil {
		return err
	}
	if err = remember(ctx, tx, actor, "comment.purge", key, input, true); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) PurgeComments(ctx context.Context, actor string, ids []string) ([]ActionResult, error) {
	if actor == "" {
		return nil, ErrForbidden
	}
	if len(ids) == 0 || len(ids) > 100 {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	results := make([]ActionResult, 0, len(ids))
	for _, id := range ids {
		row := ActionResult{ID: id}
		c, cErr := scanComment(tx.QueryRowContext(ctx, commentSelect+" WHERE id=?", id))
		if cErr != nil {
			if !errors.Is(cErr, ErrNotFound) && !errors.Is(cErr, ErrInvalid) {
				return nil, cErr
			}
			row.Error = cErr.Error()
			results = append(results, row)
			continue
		}
		if err = purgeCommentTx(ctx, tx, actor, c); err != nil {
			return nil, err
		}
		row.OK = true
		results = append(results, row)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}
func (s *Store) RestrictMember(ctx context.Context, actor, memberID, reason string, until time.Time) error {
	_, err := s.RestrictMemberAndHide(ctx, actor, memberID, reason, until, false)
	return err
}

func (s *Store) RestrictMemberAndHide(ctx context.Context, actor, memberID, reason string, until time.Time, hide bool) (int, error) {
	if actor == "" || memberID == "" || len(reason) > 2000 || (!until.IsZero() && !until.After(time.Now())) {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	when := ""
	if !until.IsZero() {
		when = stamp(until)
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO restrictions VALUES(?,?,?,?) ON CONFLICT(member_id) DO UPDATE SET reason=excluded.reason,until_time=excluded.until_time,actor=excluded.actor", memberID, reason, when, actor)
	if err != nil {
		return 0, err
	}
	hidden := int64(0)
	if hide {
		result, err := tx.ExecContext(ctx, "UPDATE comments SET status='hidden',revision=revision+1,updated_at=? WHERE member_id=? AND status IN ('published','pending')", now(), memberID)
		if err != nil {
			return 0, err
		}
		hidden, err = result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE notification_outbox SET status='cancelled',recipient='',token='',claim='' WHERE status IN ('pending','sending') AND comment_id IN (SELECT id FROM comments WHERE member_id=? AND status='hidden')", memberID); err != nil {
			return 0, err
		}
	}
	if err = audit(ctx, tx, actor, "member.restrict", memberID, reason); err != nil {
		return 0, err
	}
	return int(hidden), tx.Commit()
}
func (s *Store) UnrestrictMember(ctx context.Context, actor, memberID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM restrictions WHERE member_id=?", memberID); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, "member.unrestrict", memberID, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) AddMedia(ctx context.Context, actor string, m Media) error {
	if actor == "" || m.ID == "" || m.StorageKey == "" || m.Size < 0 || len(m.Name) > 1000 || m.Checksum == "" {
		return ErrInvalid
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = nowTime()
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO media VALUES(?,?,?,?,?,?,?,?,?,?)", m.ID, m.StorageKey, m.Name, m.MIME, m.Size, m.Checksum, stamp(m.CreatedAt), actor, m.LegacyPath, m.LegacyID)
	return constraint(err)
}

func (s *Store) SaveMedia(ctx context.Context, actor string, m Media, key string) (Media, error) {
	if actor == "" || m.ID == "" || m.StorageKey == "" || m.Size < 0 || len(m.Name) > 1000 || m.Checksum == "" {
		return Media{}, ErrInvalid
	}
	payload := struct {
		Checksum string
		Size     int64
		Name     string
		MIME     string
	}{m.Checksum, m.Size, m.Name, m.MIME}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Media{}, err
	}
	defer tx.Rollback()
	var result Media
	if ok, err := replay(ctx, tx, actor, "media.create", key, payload, &result); err != nil || ok {
		return result, err
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = nowTime()
	}
	m.CreatedBy = actor
	if _, err = tx.ExecContext(ctx, "INSERT INTO media VALUES(?,?,?,?,?,?,?,?,?,?)", m.ID, m.StorageKey, m.Name, m.MIME, m.Size, m.Checksum, stamp(m.CreatedAt), actor, m.LegacyPath, m.LegacyID); err != nil {
		return Media{}, constraint(err)
	}
	if err = remember(ctx, tx, actor, "media.create", key, payload, m); err != nil {
		return Media{}, err
	}
	if err = audit(ctx, tx, actor, "media.create", m.ID, ""); err != nil {
		return Media{}, err
	}
	return m, tx.Commit()
}
func (s *Store) Media(ctx context.Context, id string) (Media, error) {
	var m Media
	var t string
	err := s.db.QueryRowContext(ctx, "SELECT id,storage_key,name,mime,size,checksum,created_at,created_by,legacy_path,legacy_id FROM media WHERE id=?", id).Scan(&m.ID, &m.StorageKey, &m.Name, &m.MIME, &m.Size, &m.Checksum, &t, &m.CreatedBy, &m.LegacyPath, &m.LegacyID)
	m.CreatedAt = parseTime(t)
	return m, notFound(err)
}

func (s *Store) MediaByLegacyID(ctx context.Context, legacyID string) (Media, error) {
	var id string
	if err := s.db.QueryRowContext(ctx, "SELECT id FROM media WHERE legacy_id=?", legacyID).Scan(&id); err != nil {
		return Media{}, notFound(err)
	}
	return s.Media(ctx, id)
}
func (s *Store) MediaByLegacyPath(ctx context.Context, path string) (Media, error) {
	var id string
	if err := s.db.QueryRowContext(ctx, "SELECT id FROM media WHERE legacy_path=?", path).Scan(&id); err != nil {
		return Media{}, notFound(err)
	}
	return s.Media(ctx, id)
}
func (s *Store) MediaPublic(ctx context.Context, id string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM media_refs ref JOIN entries e ON e.published_revision_id=ref.revision_id JOIN entry_revisions r ON r.id=e.published_revision_id WHERE ref.media_id=? AND e.status='published' AND r.query_visibility='public')+(SELECT count(*) FROM emotes WHERE media_id=? AND status='active')`, id, id).Scan(&count)
	if err != nil || count > 0 {
		return count > 0, err
	}
	policy, err := s.ReadingPolicy(ctx, 7)
	if err != nil || policy.DefaultCoverMediaID != id {
		return false, err
	}
	media, err := s.Media(ctx, id)
	return err == nil && contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, media.MIME), err
}
func (s *Store) ListMedia(ctx context.Context, page, limit int) ([]Media, int, error) {
	page, limit = boundedPage(page, limit)
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM media").Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,storage_key,name,mime,size,checksum,created_at,created_by,legacy_path,legacy_id FROM media ORDER BY created_at DESC LIMIT ? OFFSET ?", limit, (page-1)*limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Media{}
	for rows.Next() {
		var m Media
		var t string
		if err = rows.Scan(&m.ID, &m.StorageKey, &m.Name, &m.MIME, &m.Size, &m.Checksum, &t, &m.CreatedBy, &m.LegacyPath, &m.LegacyID); err != nil {
			return nil, 0, err
		}
		m.CreatedAt = parseTime(t)
		out = append(out, m)
	}
	return out, count, rows.Err()
}

// ContentFingerprint is used by the import planner without exposing source data.
func ContentFingerprint(value any) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
