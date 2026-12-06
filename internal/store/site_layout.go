package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const siteLayoutKey = "site_layout"
const maxSiteLinks = 64

type SiteLayoutLink struct {
	Label  string `json:"label"`
	PageID string `json:"page_id,omitempty"`
	URL    string `json:"url,omitempty"`
	Group  string `json:"group,omitempty"`
}

type SiteLayout struct {
	Revision      int64            `json:"revision"`
	HeaderEnabled bool             `json:"header_enabled"`
	HeaderTitle   string           `json:"header_title"`
	HeaderLinks   []SiteLayoutLink `json:"header_links"`
	FooterEnabled bool             `json:"footer_enabled"`
	FooterText    string           `json:"footer_text"`
	FooterLinks   []SiteLayoutLink `json:"footer_links"`
	HomePageID    string           `json:"home_page_id"`
	HeroKicker    string           `json:"hero_kicker,omitempty"`
	HeroLinks     []SiteLayoutLink `json:"hero_links,omitempty"`
	FeedHeading   string           `json:"feed_heading,omitempty"`
	HideBrandSeal bool             `json:"hide_brand_seal,omitempty"`
}

// SiteLayoutRepository optionally manages public navigation and the homepage.
type SiteLayoutRepository interface {
	SiteLayout(context.Context) (SiteLayout, error)
	SetSiteLayout(ctx context.Context, actor string, expectedRevision int64, layout SiteLayout, key string) (SiteLayout, error)
}

var _ SiteLayoutRepository = (*Store)(nil)

func DefaultSiteLayout() SiteLayout {
	return SiteLayout{
		Revision: 1, HeaderEnabled: true, FooterEnabled: true,
		HeaderLinks: []SiteLayoutLink{
			{Label: "文章", URL: "/"},
			{Label: "歸檔", URL: "/archives/"},
			{Label: "友鏈", URL: "/links"},
			{Label: "關於", URL: "/about"},
		},
		FooterLinks: []SiteLayoutLink{
			{Label: "輕語", URL: "/lilt"},
			{Label: "RSS", URL: "/feed/"},
			{Label: "隱私", URL: "/privacy"},
		},
	}
}

func (s *Store) SiteLayout(ctx context.Context) (SiteLayout, error) { return readSiteLayout(ctx, s.db) }

func readSiteLayout(ctx context.Context, q querier) (SiteLayout, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", siteLayoutKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultSiteLayout(), nil
	}
	if err != nil {
		return SiteLayout{}, err
	}
	return decodeSiteLayout([]byte(raw))
}

func decodeSiteLayout(raw []byte) (SiteLayout, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var layout SiteLayout
	var extra any
	if decoder.Decode(&layout) != nil || decoder.Decode(&extra) != io.EOF {
		return SiteLayout{}, ErrInvalid
	}
	return normalizeSiteLayout(layout)
}

func normalizeSiteLayout(layout SiteLayout) (SiteLayout, error) {
	layout.HeaderTitle = strings.TrimSpace(layout.HeaderTitle)
	layout.FooterText = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(layout.FooterText))
	layout.HeroKicker = strings.TrimSpace(layout.HeroKicker)
	layout.FeedHeading = strings.TrimSpace(layout.FeedHeading)
	if layout.Revision < 1 || layout.Revision == math.MaxInt64 || len(layout.HeaderTitle) > 400 || len(layout.FooterText) > 4000 ||
		len(layout.HeroKicker) > 240 || len(layout.FeedHeading) > 160 ||
		!validLayoutText(layout.HeaderTitle, false) || !validLayoutText(layout.FooterText, true) ||
		!validLayoutText(layout.HeroKicker, false) || !validLayoutText(layout.FeedHeading, false) ||
		!validLayoutPageID(layout.HomePageID) {
		return SiteLayout{}, ErrInvalid
	}
	var err error
	layout.HeaderLinks, err = normalizeSiteLinks(layout.HeaderLinks)
	if err != nil {
		return SiteLayout{}, err
	}
	layout.FooterLinks, err = normalizeSiteLinks(layout.FooterLinks)
	if err != nil {
		return SiteLayout{}, err
	}
	if len(layout.HeroLinks) > 0 {
		layout.HeroLinks, err = normalizeSiteLinks(layout.HeroLinks)
		if err != nil {
			return SiteLayout{}, err
		}
	}
	return layout, nil
}

func normalizeSiteLinks(input []SiteLayoutLink) ([]SiteLayoutLink, error) {
	if len(input) > maxSiteLinks {
		return nil, ErrInvalid
	}
	links := append([]SiteLayoutLink{}, input...)
	for i := range links {
		link := &links[i]
		link.Label, link.Group = strings.TrimSpace(link.Label), strings.TrimSpace(link.Group)
		if (link.URL != "" && link.Label == "") || len(link.Label) > 240 || len(link.Group) > 160 ||
			!validLayoutText(link.Label, false) || !validLayoutText(link.Group, false) ||
			(link.PageID == "") == (link.URL == "") {
			return nil, ErrInvalid
		}
		if !validLayoutPageID(link.PageID) || link.URL != "" && !validSiteLinkURL(link.URL) {
			return nil, ErrInvalid
		}
	}
	return links, nil
}

func validLayoutText(value string, multiline bool) bool {
	return utf8.ValidString(value) && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t'))
	}) < 0
}

func validLayoutPageID(id string) bool {
	return len(id) <= 160 && strings.TrimSpace(id) == id && validLayoutText(id, false)
}

func validSiteLinkURL(value string) bool {
	if len(value) > 2048 || strings.TrimSpace(value) != value || !validLayoutText(value, false) ||
		strings.Contains(value, "\\") || strings.HasPrefix(value, "//") {
		return false
	}
	target, err := url.Parse(value)
	if err != nil || target.User != nil || target.Opaque != "" || !validLayoutText(target.Path, false) ||
		strings.Contains(target.Path, "\\") || !validLayoutText(target.Fragment, false) {
		return false
	}
	if target.IsAbs() {
		return (target.Scheme == "http" || target.Scheme == "https") && target.Hostname() != ""
	}
	return target.Host == "" && (strings.HasPrefix(value, "/") && !strings.HasPrefix(target.Path, "//") ||
		strings.HasPrefix(value, "#") && target.Fragment != "")
}

func verifyLayoutPages(ctx context.Context, q querier, layout SiteLayout) error {
	ids := map[string]bool{}
	if layout.HomePageID != "" {
		ids[layout.HomePageID] = true
	}
	for _, links := range [][]SiteLayoutLink{layout.HeaderLinks, layout.FooterLinks, layout.HeroLinks} {
		for _, link := range links {
			if link.PageID != "" {
				ids[link.PageID] = true
			}
		}
	}
	for id := range ids {
		var exists int
		err := q.QueryRowContext(ctx, `SELECT 1 FROM entries e JOIN entry_revisions r ON r.id=e.working_revision_id
WHERE e.id=? AND r.query_kind='page'`, id).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SetSiteLayout(ctx context.Context, actor string, expectedRevision int64, layout SiteLayout, key string) (SiteLayout, error) {
	if actor == "" {
		return SiteLayout{}, ErrForbidden
	}
	if expectedRevision < 1 || expectedRevision == math.MaxInt64 {
		return SiteLayout{}, ErrInvalid
	}
	layout.Revision = expectedRevision + 1
	next, err := normalizeSiteLayout(layout)
	if err != nil {
		return SiteLayout{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SiteLayout{}, err
	}
	defer tx.Rollback()
	var saved SiteLayout
	if found, err := replay(ctx, tx, actor, "site.layout", key, next, &saved); err != nil || found {
		return saved, err
	}
	current, err := readSiteLayout(ctx, tx)
	if err != nil {
		return SiteLayout{}, err
	}
	if current.Revision != expectedRevision {
		return SiteLayout{}, ErrConflict
	}
	if err = verifyLayoutPages(ctx, tx, next); err != nil {
		return SiteLayout{}, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return SiteLayout{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, siteLayoutKey, string(raw)); err != nil {
		return SiteLayout{}, err
	}
	if err = audit(ctx, tx, actor, "site.layout", "site", ""); err != nil {
		return SiteLayout{}, err
	}
	if err = remember(ctx, tx, actor, "site.layout", key, next, next); err != nil {
		return SiteLayout{}, err
	}
	return next, tx.Commit()
}

func publicSiteLayout(layout SiteLayout, entries []Entry) SiteLayout {
	public := make(map[string]bool)
	for _, entry := range entries {
		if entry.Kind == "page" && entry.Status == "published" && entry.Visibility == "public" {
			public[entry.ID] = true
		}
	}
	filter := func(links []SiteLayoutLink) []SiteLayoutLink {
		filtered := []SiteLayoutLink{}
		for _, link := range links {
			if link.PageID == "" || public[link.PageID] {
				filtered = append(filtered, link)
			}
		}
		return filtered
	}
	if layout.HeaderEnabled {
		layout.HeaderLinks = filter(layout.HeaderLinks)
	} else {
		layout.HeaderTitle, layout.HeaderLinks = "", []SiteLayoutLink{}
	}
	if layout.FooterEnabled {
		layout.FooterLinks = filter(layout.FooterLinks)
	} else {
		layout.FooterText, layout.FooterLinks = "", []SiteLayoutLink{}
	}
	if !public[layout.HomePageID] {
		layout.HomePageID = ""
	}
	return layout
}
