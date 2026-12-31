package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

type ReadingPolicy struct {
	HomePageSize                int      `json:"home_page_size"`
	OpenExternalNewTab          bool     `json:"open_external_new_tab"`
	AllowExternalTargetOverride bool     `json:"allow_external_target_override"`
	CommentOrder                string   `json:"comment_order"`
	CommentPageSize             int      `json:"comment_page_size"`
	ShowCommentTime             bool     `json:"show_comment_time"`
	ShowExactCommentTime        bool     `json:"show_exact_comment_time"`
	CommentExternalLinkHint     bool     `json:"comment_external_link_hint"`
	ShowProfileComments         bool     `json:"show_profile_comments"`
	AllowedCommentOrders        []string `json:"allowed_comment_orders"`
	LinksSort                   string   `json:"links_sort"`
	LinksDirection              string   `json:"links_direction"`
	AllowedLinksSorts           []string `json:"allowed_links_sorts"`
	AllowLinksDirectionOverride bool     `json:"allow_links_direction_override"`
	AllowLinksCategoryFilter    bool     `json:"allow_links_category_filter"`
	LinksPageSize               int      `json:"links_page_size"`
	GravatarEnabled             bool     `json:"gravatar_enabled"`
	DefaultCoverMediaID         string   `json:"default_cover_media_id"`
	ArchiveSort                 string   `json:"archive_sort"`
	ArchiveDirection            string   `json:"archive_direction"`
	PostURLPrefix               string   `json:"post_url_prefix,omitempty"`
	PostSlugMode                string   `json:"post_slug_mode,omitempty"`
	FuturePublishPolicy         string   `json:"future_publish_policy,omitempty"`
}

type ReadingPolicyPatch struct {
	HomePageSize                *int      `json:"home_page_size,omitempty"`
	OpenExternalNewTab          *bool     `json:"open_external_new_tab,omitempty"`
	AllowExternalTargetOverride *bool     `json:"allow_external_target_override,omitempty"`
	CommentOrder                *string   `json:"comment_order,omitempty"`
	CommentPageSize             *int      `json:"comment_page_size,omitempty"`
	ShowCommentTime             *bool     `json:"show_comment_time,omitempty"`
	ShowExactCommentTime        *bool     `json:"show_exact_comment_time,omitempty"`
	CommentExternalLinkHint     *bool     `json:"comment_external_link_hint,omitempty"`
	ShowProfileComments         *bool     `json:"show_profile_comments,omitempty"`
	AllowedCommentOrders        *[]string `json:"allowed_comment_orders,omitempty"`
	LinksSort                   *string   `json:"links_sort,omitempty"`
	LinksDirection              *string   `json:"links_direction,omitempty"`
	AllowedLinksSorts           *[]string `json:"allowed_links_sorts,omitempty"`
	AllowLinksDirectionOverride *bool     `json:"allow_links_direction_override,omitempty"`
	AllowLinksCategoryFilter    *bool     `json:"allow_links_category_filter,omitempty"`
	LinksPageSize               *int      `json:"links_page_size,omitempty"`
	GravatarEnabled             *bool     `json:"gravatar_enabled,omitempty"`
	DefaultCoverMediaID         *string   `json:"default_cover_media_id,omitempty"`
	ArchiveSort                 *string   `json:"archive_sort,omitempty"`
	ArchiveDirection            *string   `json:"archive_direction,omitempty"`
	PostURLPrefix               *string   `json:"post_url_prefix,omitempty"`
	PostSlugMode                *string   `json:"post_slug_mode,omitempty"`
	FuturePublishPolicy         *string   `json:"future_publish_policy,omitempty"`
}

var postURLPrefixSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

func isReservedPostURLPrefix(firstSegment string) bool {
	switch firstSegment {
	case "admin", "api", "auth", "assets", "avatars", "comment-avatars", "emotes", "media", "themes",
		"usr", "attachment", "search", "people", "category", "tag", "date", "feed", "sitemap.xml",
		"robots.txt", "favicon.ico", "healthz", "readyz", "login", "account", "write", "settings",
		"privacy", "notifications", "circle", "news", "links", "index.php":
		return true
	}
	return false
}

// CleanPostURLPrefix validates and normalizes a custom post URL path prefix.
// Empty input resets to the default "posts". Multi-segment prefixes up to 3
// segments (e.g. "blog/posts") are accepted as long as the first segment does
// not collide with reserved system or module routes.
func CleanPostURLPrefix(v string) (string, bool) {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return "posts", true
	}
	if strings.Contains(trimmed, "//") {
		return "", false
	}
	clean := strings.ToLower(strings.Trim(trimmed, "/"))
	if clean == "" || len(clean) > 80 {
		return "", false
	}
	parts := strings.Split(clean, "/")
	if len(parts) < 1 || len(parts) > 3 {
		return "", false
	}
	for _, part := range parts {
		if !postURLPrefixSegment.MatchString(part) {
			return "", false
		}
	}
	if isReservedPostURLPrefix(parts[0]) {
		return "", false
	}
	return clean, true
}

func ValidPostURLPrefix(v string) bool {
	_, ok := CleanPostURLPrefix(v)
	return ok
}

func NormalizePostURLPrefix(v string) string {
	if clean, ok := CleanPostURLPrefix(v); ok {
		return clean
	}
	return "posts"
}

func NormalizePostSlugMode(v string) string {
	switch v {
	case "cid", "short_id", "date", "title", "date_id":
		return v
	default:
		return "date_id"
	}
}

func NormalizeFuturePublishPolicy(v string) string {
	switch v {
	case "allow", "admins_only", "disallow":
		return v
	default:
		return "allow"
	}
}

func DefaultReadingPolicy(homeSize int) ReadingPolicy {
	if homeSize < 1 || homeSize > 30 {
		homeSize = 7
	}
	return ReadingPolicy{GravatarEnabled: true, HomePageSize: homeSize, AllowExternalTargetOverride: true, CommentOrder: "newest", CommentPageSize: 8, ShowExactCommentTime: true, CommentExternalLinkHint: true, AllowedCommentOrders: []string{"oldest", "newest"}, LinksSort: "created", LinksDirection: "asc", AllowedLinksSorts: []string{"name", "created", "category", "random"}, AllowLinksDirectionOverride: true, AllowLinksCategoryFilter: true, LinksPageSize: 24, ArchiveSort: "date", ArchiveDirection: "desc", PostURLPrefix: "posts", PostSlugMode: "date_id", FuturePublishPolicy: "allow"}
}

func validChoices(values, allowed []string, chosen string) bool {
	if len(values) == 0 || len(values) > len(allowed) || !contains(values, chosen) {
		return false
	}
	seen := map[string]bool{}
	for _, value := range values {
		if seen[value] || !contains(allowed, value) {
			return false
		}
		seen[value] = true
	}
	return true
}

func (p ReadingPolicy) Validate() error {
	if p.CommentPageSize < 1 || p.CommentPageSize > 100 {
		return ErrInvalid
	}
	if p.HomePageSize < 1 || p.HomePageSize > 30 || p.LinksPageSize < 1 || p.LinksPageSize > 100 || !validChoices(p.AllowedCommentOrders, []string{"oldest", "newest"}, p.CommentOrder) || !validChoices(p.AllowedLinksSorts, []string{"order", "name", "created", "category", "random"}, p.LinksSort) || !contains([]string{"asc", "desc"}, p.LinksDirection) {
		return ErrInvalid
	}
	if !contains([]string{"date", "title"}, p.ArchiveSort) || !contains([]string{"asc", "desc"}, p.ArchiveDirection) || (p.DefaultCoverMediaID != "" && !mediaIDPattern.MatchString(p.DefaultCoverMediaID)) {
		return ErrInvalid
	}
	if p.PostURLPrefix != "" && !ValidPostURLPrefix(p.PostURLPrefix) {
		return ErrInvalid
	}
	if p.PostSlugMode != "" && !contains([]string{"date_id", "cid", "short_id", "date", "title"}, p.PostSlugMode) {
		return ErrInvalid
	}
	if p.FuturePublishPolicy != "" && !contains([]string{"allow", "admins_only", "disallow"}, p.FuturePublishPolicy) {
		return ErrInvalid
	}
	return nil
}

func decodeReadingPolicy(raw []byte, fallback int) (ReadingPolicy, error) {
	p := DefaultReadingPolicy(fallback)
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, ErrInvalid
	}
	return p, p.Validate()
}

func readingPolicy(ctx context.Context, q querier, fallback int) (ReadingPolicy, error) {
	p := DefaultReadingPolicy(fallback)
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='home_page_size'").Scan(&raw)
	if err == nil {
		if json.Unmarshal([]byte(raw), &p.HomePageSize) != nil {
			return p, ErrInvalid
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	err = q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='reading_policy'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, p.Validate()
	}
	if err != nil {
		return p, err
	}
	if json.Unmarshal([]byte(raw), &p) != nil {
		return p, ErrInvalid
	}
	return p, p.Validate()
}

func (s *Store) ReadingPolicy(ctx context.Context, fallbackHome int) (ReadingPolicy, error) {
	return readingPolicy(ctx, s.db, fallbackHome)
}

func (s *Store) SetReadingPolicy(ctx context.Context, actor string, patch ReadingPolicyPatch, key string, fallbackHome int) (ReadingPolicy, error) {
	if actor == "" {
		return ReadingPolicy{}, ErrForbidden
	}
	encoded, _ := json.Marshal(patch)
	if string(encoded) == "{}" {
		return ReadingPolicy{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReadingPolicy{}, err
	}
	defer tx.Rollback()
	var result ReadingPolicy
	if ok, err := replay(ctx, tx, actor, "reading.policy", key, patch, &result); err != nil || ok {
		return result, err
	}
	result, err = readingPolicy(ctx, tx, fallbackHome)
	if err != nil {
		return result, err
	}
	if json.Unmarshal(encoded, &result) != nil {
		return result, ErrInvalid
	}
	if patch.PostURLPrefix != nil {
		clean, ok := CleanPostURLPrefix(*patch.PostURLPrefix)
		if !ok {
			return result, ErrInvalid
		}
		result.PostURLPrefix = clean
	}
	if err = result.Validate(); err != nil {
		return result, err
	}
	if err = validateReadingMedia(ctx, tx, result); err != nil {
		return result, err
	}
	value, _ := json.Marshal(result)
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('reading_policy',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(value)); err != nil {
		return result, err
	}
	home, _ := json.Marshal(result.HomePageSize)
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings VALUES('home_page_size',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(home)); err != nil {
		return result, err
	}
	if err = audit(ctx, tx, actor, "reading.policy", "site", ""); err != nil {
		return result, err
	}
	if err = remember(ctx, tx, actor, "reading.policy", key, patch, result); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func validateReadingMedia(ctx context.Context, q querier, p ReadingPolicy) error {
	if p.DefaultCoverMediaID == "" {
		return nil
	}
	var contentType string
	if err := q.QueryRowContext(ctx, "SELECT mime FROM media WHERE id=?", p.DefaultCoverMediaID).Scan(&contentType); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalid
		}
		return err
	}
	if !contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, contentType) {
		return ErrInvalid
	}
	return nil
}

func (p ReadingPolicy) ResolveCommentOrder(requested string) string {
	if contains(p.AllowedCommentOrders, requested) {
		return requested
	}
	return p.CommentOrder
}
