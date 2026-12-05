package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
)

const profilePreferencesSchema = `CREATE TABLE IF NOT EXISTS member_profile_preferences(member_id TEXT PRIMARY KEY,show_posts INTEGER NOT NULL,show_comments INTEGER NOT NULL,updated_at TEXT NOT NULL);`

// PublicProfileRepository is an optional capability supplying public member
// profiles, per-member visibility preferences, public author listings, and
// management author filters.
type PublicProfileRepository interface {
	PublicMemberProfile(ctx context.Context, publicKey string) (PublicMemberProfile, error)
	ListPublicMemberComments(ctx context.Context, memberID string, page, limit int) ([]PublicMemberComment, int, error)
	PublicAuthors(ctx context.Context) ([]PublicAuthor, error)
	AdminAuthors(ctx context.Context, kind string) ([]AdminAuthor, error)
	ProfilePreferences(ctx context.Context, memberID string) (ProfilePreferences, error)
	SetProfilePreferences(ctx context.Context, memberID string, in ProfilePreferencesInput, key string) (ProfilePreferences, error)
}

var _ PublicProfileRepository = (*Store)(nil)

func (s *Store) PublicMemberProfile(ctx context.Context, publicKey string) (PublicMemberProfile, error) {
	publicKey = strings.TrimSpace(publicKey)
	if publicKey == "" || len(publicKey) > 128 {
		return PublicMemberProfile{}, ErrNotFound
	}
	var profile PublicMemberProfile
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT id,issuer,subject,display_name,public_key,created_at FROM members WHERE public_key=?`, publicKey).Scan(
		&profile.MemberID, &profile.Issuer, &profile.Subject, &profile.DisplayName, &profile.PublicKey, &created,
	)
	if err != nil {
		return PublicMemberProfile{}, notFound(err)
	}
	profile.CreatedAt = parseTime(created)
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM entries e JOIN entry_revisions r ON r.id=e.published_revision_id WHERE e.author_id=? AND `+publicEntryCondition+` AND r.query_kind='post'`, profile.MemberID).Scan(&profile.PostCount); err != nil {
		return PublicMemberProfile{}, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM comments c JOIN entries e ON e.id=c.entry_id JOIN entry_revisions r ON r.id=e.published_revision_id WHERE c.member_id=? AND c.status='published' AND `+publicEntryCondition, profile.MemberID).Scan(&profile.CommentCount); err != nil {
		return PublicMemberProfile{}, err
	}
	if prefs, err := s.AvatarPreferences(ctx, profile.MemberID); err == nil && prefs.Effective {
		profile.AvatarURL = prefs.AvatarURL
	}
	return profile, nil
}

func (s *Store) ListPublicMemberComments(ctx context.Context, memberID string, page, limit int) ([]PublicMemberComment, int, error) {
	if strings.TrimSpace(memberID) == "" {
		return []PublicMemberComment{}, 0, nil
	}
	page, limit = boundedPage(page, limit)
	const where = ` FROM comments c JOIN entries e ON e.id=c.entry_id JOIN entry_revisions r ON r.id=e.published_revision_id WHERE c.member_id=? AND c.status='published' AND ` + publicEntryCondition
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*)`+where, memberID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.entry_id,r.query_kind,r.query_slug,e.legacy_id,r.query_title,c.body,c.created_at,c.legacy_id`+where+` ORDER BY c.created_at DESC,c.id DESC LIMIT ? OFFSET ?`, memberID, limit, (page-1)*limit)
	if err != nil {
		return nil, 0, err
	}
	items := []PublicMemberComment{}
	for rows.Next() {
		var item PublicMemberComment
		var created string
		if err = rows.Scan(&item.ID, &item.EntryID, &item.EntryKind, &item.EntrySlug, &item.EntryLegacyID, &item.EntryTitle, &item.Body, &created, &item.LegacyID); err != nil {
			rows.Close()
			return nil, 0, err
		}
		item.CreatedAt = parseTime(created)
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	for i := range items {
		parts, err := s.RenderEmoteParts(ctx, items[i].Body)
		if err != nil {
			return nil, 0, err
		}
		items[i].BodyParts = parts
	}
	return items, total, nil
}

func (s *Store) PublicAuthors(ctx context.Context) ([]PublicAuthor, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.public_key,MAX(CASE WHEN m.display_name<>'' THEN m.display_name ELSE e.author_name END),count(*) FROM entries e JOIN entry_revisions r ON r.id=e.published_revision_id JOIN members m ON m.id=e.author_id WHERE `+publicEntryCondition+` AND r.query_kind='post' AND m.public_key<>'' GROUP BY m.public_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	authors := []PublicAuthor{}
	for rows.Next() {
		var item PublicAuthor
		if err = rows.Scan(&item.PublicKey, &item.DisplayName, &item.PostCount); err != nil {
			return nil, err
		}
		if item.DisplayName == "" {
			item.DisplayName = "作者"
		}
		authors = append(authors, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(authors, func(i, j int) bool {
		if authors[i].PostCount != authors[j].PostCount {
			return authors[i].PostCount > authors[j].PostCount
		}
		if authors[i].DisplayName != authors[j].DisplayName {
			return authors[i].DisplayName < authors[j].DisplayName
		}
		return authors[i].PublicKey < authors[j].PublicKey
	})
	return authors, nil
}

func (s *Store) AdminAuthors(ctx context.Context, kind string) ([]AdminAuthor, error) {
	if kind != "" && kind != "post" && kind != "page" {
		return nil, ErrInvalid
	}
	query := `SELECT e.author_id,MAX(CASE WHEN coalesce(m.display_name,'')<>'' THEN m.display_name ELSE e.author_name END),MAX(coalesce(m.public_key,'')),count(*) FROM entries e LEFT JOIN members m ON m.id=e.author_id WHERE e.author_id<>''`
	args := []any{}
	if kind != "" {
		query += ` AND e.kind=?`
		args = append(args, kind)
	}
	query += ` GROUP BY e.author_id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	authors := []AdminAuthor{}
	for rows.Next() {
		var item AdminAuthor
		if err = rows.Scan(&item.ID, &item.DisplayName, &item.PublicKey, &item.Count); err != nil {
			return nil, err
		}
		if item.DisplayName == "" {
			item.DisplayName = item.ID
		}
		authors = append(authors, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(authors, func(i, j int) bool {
		if authors[i].Count != authors[j].Count {
			return authors[i].Count > authors[j].Count
		}
		if authors[i].DisplayName != authors[j].DisplayName {
			return authors[i].DisplayName < authors[j].DisplayName
		}
		return authors[i].ID < authors[j].ID
	})
	return authors, nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func profilePreferences(ctx context.Context, q querier, memberID string) (ProfilePreferences, error) {
	reading, err := readingPolicy(ctx, q, 7)
	if err != nil {
		return ProfilePreferences{}, err
	}
	security, err := securityPolicy(ctx, q)
	if err != nil {
		return ProfilePreferences{}, err
	}
	commentsAvailable := security.GlobalCommentsEnabled && reading.ShowProfileComments
	showPosts := true
	showComments := false
	if memberID != "" {
		var sp, sc int
		err = q.QueryRowContext(ctx, `SELECT show_posts,show_comments FROM member_profile_preferences WHERE member_id=?`, memberID).Scan(&sp, &sc)
		if err == nil {
			showPosts = sp != 0
			showComments = sc != 0
		} else if !errors.Is(err, sql.ErrNoRows) {
			return ProfilePreferences{}, err
		}
	}
	return ProfilePreferences{
		ShowPosts:             showPosts,
		ShowComments:          showComments,
		CommentsAvailable:     commentsAvailable,
		EffectiveShowPosts:    showPosts,
		EffectiveShowComments: commentsAvailable && showComments,
	}, nil
}

func (s *Store) ProfilePreferences(ctx context.Context, memberID string) (ProfilePreferences, error) {
	return profilePreferences(ctx, s.db, memberID)
}

func (s *Store) SetProfilePreferences(ctx context.Context, memberID string, in ProfilePreferencesInput, key string) (ProfilePreferences, error) {
	if memberID == "" {
		return ProfilePreferences{}, ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProfilePreferences{}, err
	}
	defer tx.Rollback()
	var result ProfilePreferences
	if ok, err := replay(ctx, tx, memberID, "profile.preferences", key, in, &result); err != nil || ok {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO member_profile_preferences(member_id,show_posts,show_comments,updated_at) VALUES(?,?,?,?) ON CONFLICT(member_id) DO UPDATE SET show_posts=excluded.show_posts,show_comments=excluded.show_comments,updated_at=excluded.updated_at`, memberID, boolInt(in.ShowPosts), boolInt(in.ShowComments), now()); err != nil {
		return result, err
	}
	result, err = profilePreferences(ctx, tx, memberID)
	if err != nil {
		return result, err
	}
	if err = audit(ctx, tx, memberID, "profile.preferences", memberID, ""); err != nil {
		return result, err
	}
	if err = remember(ctx, tx, memberID, "profile.preferences", key, in, result); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
