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

const (
	siteLayoutKey      = "site_layout"
	maxSiteLinks       = 64
	maxLayoutLocales   = 16
	maxUILabelKeys     = 160
	maxTaxonomyLabels  = 128
)

type SiteLayoutLink struct {
	Label       string            `json:"label"`
	PageID      string            `json:"page_id,omitempty"`
	URL         string            `json:"url,omitempty"`
	Group       string            `json:"group,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	GroupLabels map[string]string `json:"group_labels,omitempty"`
}

type SiteLayoutTranslation struct {
	SiteTitle       string `json:"site_title,omitempty"`
	SiteTagline     string `json:"site_tagline,omitempty"`
	SiteDescription string `json:"site_description,omitempty"`
	HeaderTitle     string `json:"header_title,omitempty"`
	HeroKicker      string `json:"hero_kicker,omitempty"`
	FeedHeading     string `json:"feed_heading,omitempty"`
	FooterText      string `json:"footer_text,omitempty"`
}

type SiteLayout struct {
	Revision         int64                            `json:"revision"`
	HeaderEnabled    bool                             `json:"header_enabled"`
	HeaderTitle      string                           `json:"header_title"`
	HeaderLinks      []SiteLayoutLink                 `json:"header_links"`
	FooterEnabled    bool                             `json:"footer_enabled"`
	FooterText       string                           `json:"footer_text"`
	FooterLinks      []SiteLayoutLink                 `json:"footer_links"`
	HomePageID       string                           `json:"home_page_id"`
	SiteTitle        string                           `json:"site_title,omitempty"`
	SiteTagline      string                           `json:"site_tagline,omitempty"`
	SiteDescription  string                           `json:"site_description,omitempty"`
	HeroKicker       string                           `json:"hero_kicker,omitempty"`
	HeroLinksEnabled *bool                            `json:"hero_links_enabled,omitempty"`
	HeroLinks        []SiteLayoutLink                 `json:"hero_links,omitempty"`
	FeedHeading      string                           `json:"feed_heading,omitempty"`
	HideBrandSeal    bool                             `json:"hide_brand_seal,omitempty"`
	Translations     map[string]SiteLayoutTranslation `json:"translations,omitempty"`
	UILabels         map[string]map[string]string     `json:"ui_labels,omitempty"`
	TaxonomyLabels   map[string]map[string]string     `json:"taxonomy_labels,omitempty"`
}

func (l SiteLayout) ShowHeroLinks() bool {
	return l.HeroLinksEnabled == nil || *l.HeroLinksEnabled
}

func DefaultHeroLinks(searchURL string) []SiteLayoutLink {
	if strings.TrimSpace(searchURL) == "" {
		searchURL = "/search"
	}
	return []SiteLayoutLink{
		{Label: "搜尋", URL: searchURL, Icon: "search"},
		{Label: "歸檔", URL: "/archives/", Icon: "archive"},
		{Label: "關於", URL: "/about", Icon: "about"},
		{Label: "RSS", URL: "/feed/", Icon: "rss"},
	}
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
	layout.SiteTitle = strings.TrimSpace(layout.SiteTitle)
	layout.SiteTagline = strings.TrimSpace(layout.SiteTagline)
	layout.SiteDescription = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(layout.SiteDescription))
	layout.HeroKicker = strings.TrimSpace(layout.HeroKicker)
	layout.FeedHeading = strings.TrimSpace(layout.FeedHeading)
	if layout.Revision < 1 || layout.Revision == math.MaxInt64 || len(layout.HeaderTitle) > 400 || len(layout.FooterText) > 4000 ||
		len(layout.SiteTitle) > 240 || len(layout.SiteTagline) > 240 || len(layout.SiteDescription) > 1000 ||
		len(layout.HeroKicker) > 240 || len(layout.FeedHeading) > 160 ||
		!validLayoutText(layout.HeaderTitle, false) || !validLayoutText(layout.FooterText, true) ||
		!validLayoutText(layout.SiteTitle, false) || !validLayoutText(layout.SiteTagline, false) ||
		!validLayoutText(layout.SiteDescription, true) ||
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
	layout.Translations, err = normalizeSiteLayoutTranslations(layout.Translations)
	if err != nil {
		return SiteLayout{}, err
	}
	layout.UILabels, err = normalizeUILabels(layout.UILabels)
	if err != nil {
		return SiteLayout{}, err
	}
	layout.TaxonomyLabels, err = normalizeTaxonomyLabels(layout.TaxonomyLabels)
	if err != nil {
		return SiteLayout{}, err
	}
	return layout, nil
}

func validLayoutIcon(icon string) bool {
	switch icon {
	case "", "none", "search", "archive", "about", "rss", "links", "forum", "board", "notice", "support", "faq", "account", "settings", "link":
		return true
	default:
		return false
	}
}

func normalizeLangTextMap(input map[string]string, maxLen int, multiline bool) (map[string]string, error) {
	if len(input) == 0 {
		return nil, nil
	}
	if len(input) > maxLayoutLocales {
		return nil, ErrInvalid
	}
	out := make(map[string]string, len(input))
	for rawLang, rawVal := range input {
		lang := NormalizeLanguageTag(rawLang)
		if lang == "" {
			return nil, ErrInvalid
		}
		val := strings.TrimSpace(rawVal)
		if multiline {
			val = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(rawVal))
		}
		if val == "" {
			continue
		}
		if len(val) > maxLen || !validLayoutText(val, multiline) {
			return nil, ErrInvalid
		}
		out[lang] = val
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeSiteLayoutTranslations(input map[string]SiteLayoutTranslation) (map[string]SiteLayoutTranslation, error) {
	if len(input) == 0 {
		return nil, nil
	}
	if len(input) > maxLayoutLocales {
		return nil, ErrInvalid
	}
	out := make(map[string]SiteLayoutTranslation, len(input))
	for rawLang, tr := range input {
		lang := NormalizeLanguageTag(rawLang)
		if lang == "" {
			return nil, ErrInvalid
		}
		tr.SiteTitle = strings.TrimSpace(tr.SiteTitle)
		tr.SiteTagline = strings.TrimSpace(tr.SiteTagline)
		tr.SiteDescription = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(tr.SiteDescription))
		tr.HeaderTitle = strings.TrimSpace(tr.HeaderTitle)
		tr.HeroKicker = strings.TrimSpace(tr.HeroKicker)
		tr.FeedHeading = strings.TrimSpace(tr.FeedHeading)
		tr.FooterText = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(tr.FooterText))
		if len(tr.SiteTitle) > 240 || len(tr.SiteTagline) > 240 || len(tr.SiteDescription) > 1000 ||
			len(tr.HeaderTitle) > 400 || len(tr.HeroKicker) > 240 || len(tr.FeedHeading) > 160 || len(tr.FooterText) > 4000 ||
			!validLayoutText(tr.SiteTitle, false) || !validLayoutText(tr.SiteTagline, false) ||
			!validLayoutText(tr.SiteDescription, true) || !validLayoutText(tr.HeaderTitle, false) ||
			!validLayoutText(tr.HeroKicker, false) || !validLayoutText(tr.FeedHeading, false) ||
			!validLayoutText(tr.FooterText, true) {
			return nil, ErrInvalid
		}
		if tr == (SiteLayoutTranslation{}) {
			continue
		}
		out[lang] = tr
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeUILabels(input map[string]map[string]string) (map[string]map[string]string, error) {
	if len(input) == 0 {
		return nil, nil
	}
	if len(input) > maxLayoutLocales {
		return nil, ErrInvalid
	}
	out := make(map[string]map[string]string, len(input))
	for rawLang, entries := range input {
		lang := NormalizeLanguageTag(rawLang)
		if lang == "" {
			return nil, ErrInvalid
		}
		if len(entries) > maxUILabelKeys {
			return nil, ErrInvalid
		}
		clean := make(map[string]string, len(entries))
		for k, v := range entries {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			if val == "" {
				continue
			}
			if key == "" || len(key) > 64 || len(val) > 240 || !validLayoutText(key, false) || !validLayoutText(val, false) {
				return nil, ErrInvalid
			}
			clean[key] = val
		}
		if len(clean) > 0 {
			out[lang] = clean
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeTaxonomyLabels(input map[string]map[string]string) (map[string]map[string]string, error) {
	if len(input) == 0 {
		return nil, nil
	}
	if len(input) > maxTaxonomyLabels {
		return nil, ErrInvalid
	}
	out := make(map[string]map[string]string, len(input))
	for rawSlug, byLang := range input {
		slug := strings.TrimSpace(rawSlug)
		if slug == "" || len(slug) > 160 || !validLayoutText(slug, false) {
			return nil, ErrInvalid
		}
		clean, err := normalizeLangTextMap(byLang, 160, false)
		if err != nil {
			return nil, err
		}
		if len(clean) > 0 {
			out[slug] = clean
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeSiteLinks(input []SiteLayoutLink) ([]SiteLayoutLink, error) {
	if len(input) > maxSiteLinks {
		return nil, ErrInvalid
	}
	links := append([]SiteLayoutLink{}, input...)
	for i := range links {
		link := &links[i]
		link.Label = strings.TrimSpace(link.Label)
		link.Group = strings.TrimSpace(link.Group)
		link.Icon = strings.ToLower(strings.TrimSpace(link.Icon))
		if (link.URL != "" && link.Label == "") || len(link.Label) > 240 || len(link.Group) > 160 ||
			!validLayoutText(link.Label, false) || !validLayoutText(link.Group, false) ||
			!validLayoutIcon(link.Icon) ||
			(link.PageID == "") == (link.URL == "") {
			return nil, ErrInvalid
		}
		if !validLayoutPageID(link.PageID) || link.URL != "" && !validSiteLinkURL(link.URL) {
			return nil, ErrInvalid
		}
		var err error
		link.Labels, err = normalizeLangTextMap(link.Labels, 240, false)
		if err != nil {
			return nil, err
		}
		link.GroupLabels, err = normalizeLangTextMap(link.GroupLabels, 160, false)
		if err != nil {
			return nil, err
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
	if layout.ShowHeroLinks() {
		if len(layout.HeroLinks) > 0 {
			layout.HeroLinks = filter(layout.HeroLinks)
		}
	} else {
		layout.HeroLinks = nil
	}
	if !public[layout.HomePageID] {
		layout.HomePageID = ""
	}
	return layout
}
