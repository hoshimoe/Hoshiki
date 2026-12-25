// Package linkapply owns self-service friend-link applications, backlink
// verification rules, outbound proxy configuration, and application records.
// Its only persistence dependency is the core's scoped moduledata contract.
package linkapply

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/moduledata"
)

const (
	ModuleID               = "linkapply"
	CollectionConfig       = "config"
	CollectionApplications = "applications"
	ConfigRecordID         = "default"

	StatusAutoApproved = "auto_approved"
	StatusApproved     = "approved"
	StatusPending      = "pending"
	StatusFailed       = "failed"
	StatusRejected     = "rejected"
	StatusRevoked      = "revoked"

	MatchHost  = "host"
	MatchExact = "exact"

	SameDomainRegistrable = "registrable"
	SameDomainExactHost   = "exact_host"

	DefaultUserAgent = "Mozilla/5.0 (compatible; HoshikiLinkVerifier/1.0)"

	maxRequiredTargets = 12
	maxListScan        = 5000
)

func Definition() moduledata.Definition {
	return moduledata.Definition{
		ID:      ModuleID,
		Version: 1,
		Collections: []moduledata.Collection{
			{Name: CollectionConfig},
			{Name: CollectionApplications, Indexes: []string{"status", "domain", "created"}},
		},
	}
}

type ConfigInput struct {
	Enabled              bool     `json:"enabled"`
	AutoApprove          bool     `json:"auto_approve"`
	RecordFailedAttempts bool     `json:"record_failed_attempts"`
	RequiredTargets      []string `json:"required_targets"`
	MatchMode            string   `json:"match_mode"`
	SameDomainMode       string   `json:"same_domain_mode"`
	RejectNofollow       bool     `json:"reject_nofollow"`
	DefaultCategory      string   `json:"default_category"`
	DefaultVisible       bool     `json:"default_visible"`
	DefaultSortOrder     int      `json:"default_sort_order"`
	AppendFromParam      bool     `json:"append_from_param"`
	SiteName             string   `json:"site_name"`
	SiteURL              string   `json:"site_url"`
	SiteAvatar           string   `json:"site_avatar"`
	SiteDescription      string   `json:"site_description"`
	Guidelines           string   `json:"guidelines"`
	ProxyURL             string   `json:"proxy_url"`
	ProxyFallbackDirect  bool     `json:"proxy_fallback_direct"`
	TimeoutSeconds       int      `json:"timeout_seconds"`
	MaxRedirects         int      `json:"max_redirects"`
	UserAgent            string   `json:"user_agent"`
	CooldownMinutes      int      `json:"cooldown_minutes"`
}

type Config struct {
	ConfigInput
	Revision  int64     `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PublicConfig exposes only non-sensitive settings safe for unauthenticated
// visitors. ProxyURL and outbound fetcher settings are deliberately omitted.
type PublicConfig struct {
	Enabled         bool     `json:"enabled"`
	AutoApprove     bool     `json:"auto_approve"`
	RequiredTargets []string `json:"required_targets"`
	MatchMode       string   `json:"match_mode"`
	SameDomainMode  string   `json:"same_domain_mode"`
	RejectNofollow  bool     `json:"reject_nofollow"`
	SiteName        string   `json:"site_name"`
	SiteURL         string   `json:"site_url"`
	SiteAvatar      string   `json:"site_avatar"`
	SiteDescription string   `json:"site_description"`
	Guidelines      string   `json:"guidelines"`
	CooldownMinutes int      `json:"cooldown_minutes"`
}

func DefaultConfig() Config {
	return Config{
		ConfigInput: ConfigInput{
			Enabled:              true,
			AutoApprove:          true,
			RecordFailedAttempts: true,
			RequiredTargets:      []string{},
			MatchMode:            MatchHost,
			SameDomainMode:       SameDomainRegistrable,
			RejectNofollow:       false,
			DefaultCategory:      "friend",
			DefaultVisible:       true,
			DefaultSortOrder:     100,
			AppendFromParam:      true,
			TimeoutSeconds:       15,
			MaxRedirects:         5,
			CooldownMinutes:      10,
		},
	}
}

func (c Config) Public(fallbackSiteName, fallbackSiteURL, fallbackSiteDesc string) PublicConfig {
	targets := make([]string, 0, len(c.RequiredTargets))
	for _, target := range c.RequiredTargets {
		if t := strings.TrimSpace(target); t != "" {
			targets = append(targets, t)
		}
	}
	siteURL := strings.TrimSpace(c.SiteURL)
	if siteURL == "" {
		siteURL = strings.TrimRight(strings.TrimSpace(fallbackSiteURL), "/")
	}
	if len(targets) == 0 && siteURL != "" {
		targets = append(targets, siteURL)
	}
	siteName := strings.TrimSpace(c.SiteName)
	if siteName == "" {
		siteName = strings.TrimSpace(fallbackSiteName)
	}
	siteDesc := strings.TrimSpace(c.SiteDescription)
	if siteDesc == "" {
		siteDesc = strings.TrimSpace(fallbackSiteDesc)
	}
	return PublicConfig{
		Enabled:         c.Enabled,
		AutoApprove:     c.AutoApprove,
		RequiredTargets: targets,
		MatchMode:       c.MatchMode,
		SameDomainMode:  c.SameDomainMode,
		RejectNofollow:  c.RejectNofollow,
		SiteName:        siteName,
		SiteURL:         siteURL,
		SiteAvatar:      strings.TrimSpace(c.SiteAvatar),
		SiteDescription: siteDesc,
		Guidelines:      strings.TrimSpace(c.Guidelines),
		CooldownMinutes: c.CooldownMinutes,
	}
}

type CheckReport struct {
	Verified       bool      `json:"verified"`
	FailureCode    string    `json:"failure_code,omitempty"`
	FailureMessage string    `json:"failure_message,omitempty"`
	HTTPStatus     int       `json:"http_status,omitempty"`
	FinalURL       string    `json:"final_url,omitempty"`
	MatchedURL     string    `json:"matched_url,omitempty"`
	MatchedText    string    `json:"matched_text,omitempty"`
	MatchedRel     string    `json:"matched_rel,omitempty"`
	MatchSource    string    `json:"match_source,omitempty"`
	PageTitle      string    `json:"page_title,omitempty"`
	CheckedLinks   int       `json:"checked_links,omitempty"`
	ViaProxy       bool      `json:"via_proxy"`
	UsedFallback   bool      `json:"used_fallback,omitempty"`
	LatencyMs      int64     `json:"latency_ms,omitempty"`
	CheckedAt      time.Time `json:"checked_at,omitempty"`
}

type ApplicationInput struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	VerifyURL    string `json:"verify_url"`
	Description  string `json:"description"`
	AvatarURL    string `json:"avatar_url"`
	RSSURL       string `json:"rss_url"`
	ContactEmail string `json:"contact_email"`
	Note         string `json:"note"`
	Website      string `json:"website,omitempty"` // honeypot
}

type Application struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	URL          string      `json:"url"`
	VerifyURL    string      `json:"verify_url"`
	Domain       string      `json:"domain"`
	Description  string      `json:"description"`
	AvatarURL    string      `json:"avatar_url"`
	RSSURL       string      `json:"rss_url"`
	ContactEmail string      `json:"contact_email,omitempty"`
	Note         string      `json:"note,omitempty"`
	Status       string      `json:"status"`
	FriendID     string      `json:"friend_id,omitempty"`
	AdminNote    string      `json:"admin_note,omitempty"`
	IPHash       string      `json:"ip_hash,omitempty"`
	LastCheck    CheckReport `json:"last_check"`
	CheckCount   int         `json:"check_count"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
	Revision     int64       `json:"revision"`
}

type StatusCounts struct {
	All          int `json:"all"`
	AutoApproved int `json:"auto_approved"`
	Approved     int `json:"approved"`
	Pending      int `json:"pending"`
	Failed       int `json:"failed"`
	Rejected     int `json:"rejected"`
	Revoked      int `json:"revoked"`
}

type ListFilter struct {
	Status string `json:"status"`
	Query  string `json:"q"`
	Page   int    `json:"page"`
	Limit  int    `json:"limit"`
}

type ListResult struct {
	Items    []Application `json:"items"`
	Total    int           `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"page_size"`
	Counts   StatusCounts  `json:"counts"`
}

type Repository struct {
	data moduledata.Namespace
}

func Open(ctx context.Context, provider moduledata.Provider) (*Repository, error) {
	data, err := provider.OpenModule(ctx, Definition())
	if err != nil {
		return nil, err
	}
	return New(data), nil
}

func New(data moduledata.Namespace) *Repository {
	return &Repository{data: data}
}

func ValidStatus(status string) bool {
	switch status {
	case StatusAutoApproved, StatusApproved, StatusPending, StatusFailed, StatusRejected, StatusRevoked:
		return true
	default:
		return false
	}
}

func validText(value string, multiline bool) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			if multiline && (r == '\n' || r == '\t') {
				continue
			}
			return false
		}
	}
	return true
}

func normalizeTargetURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", moduledata.ErrInvalid
	}
	if !validText(trimmed, false) || len(trimmed) > 512 {
		return "", moduledata.ErrInvalid
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	if u.Path == "/" {
		u.Path = ""
	}
	return u.String(), nil
}

func validOptionalHTTPURL(raw string, maxLen int) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > maxLen || !validText(trimmed, false) {
		return "", moduledata.ErrInvalid
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", moduledata.ErrInvalid
	}
	return trimmed, nil
}

func ValidateProxyURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 512 || !validText(trimmed, false) {
		return "", moduledata.ErrInvalid
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", moduledata.ErrInvalid
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", moduledata.ErrInvalid
	}
	if u.Hostname() == "" {
		return "", moduledata.ErrInvalid
	}
	return trimmed, nil
}

func ValidateConfig(in *ConfigInput) error {
	if in == nil {
		return moduledata.ErrInvalid
	}
	in.MatchMode = strings.TrimSpace(in.MatchMode)
	if in.MatchMode == "" {
		in.MatchMode = MatchHost
	}
	if in.MatchMode != MatchHost && in.MatchMode != MatchExact {
		return moduledata.ErrInvalid
	}
	in.SameDomainMode = strings.TrimSpace(in.SameDomainMode)
	if in.SameDomainMode == "" {
		in.SameDomainMode = SameDomainRegistrable
	}
	if in.SameDomainMode != SameDomainRegistrable && in.SameDomainMode != SameDomainExactHost {
		return moduledata.ErrInvalid
	}
	if len(in.RequiredTargets) > maxRequiredTargets {
		return moduledata.ErrInvalid
	}
	targets := make([]string, 0, len(in.RequiredTargets))
	for _, raw := range in.RequiredTargets {
		normalized, err := normalizeTargetURL(raw)
		if err != nil {
			return err
		}
		if normalized != "" && !slices.Contains(targets, normalized) {
			targets = append(targets, normalized)
		}
	}
	in.RequiredTargets = targets

	in.DefaultCategory = strings.TrimSpace(in.DefaultCategory)
	if in.DefaultCategory == "" {
		in.DefaultCategory = "friend"
	}
	if len(in.DefaultCategory) > 120 || !validText(in.DefaultCategory, false) {
		return moduledata.ErrInvalid
	}
	if in.DefaultSortOrder < -100000 || in.DefaultSortOrder > 100000 {
		return moduledata.ErrInvalid
	}
	in.SiteName = strings.TrimSpace(in.SiteName)
	in.SiteDescription = strings.TrimSpace(in.SiteDescription)
	in.Guidelines = strings.TrimSpace(strings.ReplaceAll(in.Guidelines, "\r\n", "\n"))
	in.UserAgent = strings.TrimSpace(in.UserAgent)
	if len(in.SiteName) > 200 || !validText(in.SiteName, false) {
		return moduledata.ErrInvalid
	}
	if len(in.SiteDescription) > 1000 || !validText(in.SiteDescription, true) {
		return moduledata.ErrInvalid
	}
	if len(in.Guidelines) > 8000 || !validText(in.Guidelines, true) {
		return moduledata.ErrInvalid
	}
	if len(in.UserAgent) > 300 || !validText(in.UserAgent, false) {
		return moduledata.ErrInvalid
	}
	var err error
	if in.SiteURL, err = validOptionalHTTPURL(in.SiteURL, 512); err != nil {
		return err
	}
	if in.SiteAvatar, err = validOptionalHTTPURL(in.SiteAvatar, 2048); err != nil {
		return err
	}
	if in.ProxyURL, err = ValidateProxyURL(in.ProxyURL); err != nil {
		return err
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 15
	}
	if in.TimeoutSeconds < 3 || in.TimeoutSeconds > 30 {
		return moduledata.ErrInvalid
	}
	if in.MaxRedirects < 0 || in.MaxRedirects > 10 {
		return moduledata.ErrInvalid
	}
	if in.CooldownMinutes < 0 || in.CooldownMinutes > 1440 {
		return moduledata.ErrInvalid
	}
	return nil
}

func ValidateApplicationInput(in *ApplicationInput) error {
	if in == nil {
		return moduledata.ErrInvalid
	}
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	in.VerifyURL = strings.TrimSpace(in.VerifyURL)
	in.Description = strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n"))
	in.AvatarURL = strings.TrimSpace(in.AvatarURL)
	in.RSSURL = strings.TrimSpace(in.RSSURL)
	in.ContactEmail = strings.TrimSpace(in.ContactEmail)
	in.Note = strings.TrimSpace(strings.ReplaceAll(in.Note, "\r\n", "\n"))

	if in.Name == "" || len(in.Name) > 120 || !validText(in.Name, false) {
		return moduledata.ErrInvalid
	}
	if in.URL == "" || len(in.URL) > 2048 || !validText(in.URL, false) {
		return moduledata.ErrInvalid
	}
	if in.VerifyURL == "" || len(in.VerifyURL) > 2048 || !validText(in.VerifyURL, false) {
		return moduledata.ErrInvalid
	}
	if len(in.Description) > 600 || !validText(in.Description, true) {
		return moduledata.ErrInvalid
	}
	if len(in.Note) > 1000 || !validText(in.Note, true) {
		return moduledata.ErrInvalid
	}
	var err error
	if in.AvatarURL, err = validOptionalHTTPURL(in.AvatarURL, 2048); err != nil {
		return err
	}
	if in.RSSURL, err = validOptionalHTTPURL(in.RSSURL, 2048); err != nil {
		return err
	}
	if in.ContactEmail != "" {
		if len(in.ContactEmail) > 254 || !validText(in.ContactEmail, false) || !strings.Contains(in.ContactEmail, "@") || strings.ContainsAny(in.ContactEmail, " \t\n\r") {
			return moduledata.ErrInvalid
		}
	}
	return nil
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// invertedCreatedKey orders newest applications first under ascending index scans.
func invertedCreatedKey(t time.Time, id string) string {
	var buf [8]byte
	inv := ^uint64(t.UTC().UnixNano())
	binary.BigEndian.PutUint64(buf[:], inv)
	return hex.EncodeToString(buf[:]) + "/" + id
}

func encodeConfig(c Config) (moduledata.Record, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return moduledata.Record{}, err
	}
	if len(data) > moduledata.MaxDataBytes {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	return moduledata.Record{ID: ConfigRecordID, Data: data}, nil
}

func decodeConfig(record moduledata.Record) (Config, error) {
	cfg := DefaultConfig()
	if err := json.Unmarshal(record.Data, &cfg); err != nil {
		return Config{}, err
	}
	if cfg.RequiredTargets == nil {
		cfg.RequiredTargets = []string{}
	}
	return cfg, nil
}

func encodeApplication(app Application) (moduledata.Record, error) {
	if app.ID == "" || app.Revision < 1 || app.CreatedAt.IsZero() || app.UpdatedAt.IsZero() || !ValidStatus(app.Status) {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	data, err := json.Marshal(app)
	if err != nil {
		return moduledata.Record{}, err
	}
	if len(data) > moduledata.MaxDataBytes {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	return moduledata.Record{
		ID:   app.ID,
		Data: data,
		Indexes: map[string]string{
			"status":  app.Status,
			"domain":  strings.ToLower(strings.TrimSpace(app.Domain)),
			"created": invertedCreatedKey(app.CreatedAt, app.ID),
		},
	}, nil
}

func decodeApplication(record moduledata.Record) (Application, error) {
	var app Application
	if err := json.Unmarshal(record.Data, &app); err != nil {
		return Application{}, err
	}
	if app.ID != record.ID {
		return Application{}, moduledata.ErrInvalid
	}
	return app, nil
}

func emitEvent(tx moduledata.Tx, topic string, payload any) error {
	writer, ok := tx.(moduledata.EventWriter)
	if !ok {
		return nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return writer.Emit(topic, data)
}

func readConfigTx(tx moduledata.Tx) (Config, error) {
	record, err := tx.Get(CollectionConfig, ConfigRecordID)
	if errors.Is(err, moduledata.ErrNotFound) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	return decodeConfig(record)
}

func saveConfigTx(tx moduledata.Tx, expected int64, in ConfigInput) (Config, error) {
	if err := ValidateConfig(&in); err != nil {
		return Config{}, err
	}
	var currentRev int64
	current, err := tx.Get(CollectionConfig, ConfigRecordID)
	if err == nil {
		stored, decErr := decodeConfig(current)
		if decErr != nil {
			return Config{}, decErr
		}
		if expected >= 0 && stored.Revision != expected {
			return Config{}, moduledata.ErrConflict
		}
		currentRev = current.Revision
	} else if !errors.Is(err, moduledata.ErrNotFound) {
		return Config{}, err
	} else if expected > 0 {
		return Config{}, moduledata.ErrConflict
	}

	next := Config{
		ConfigInput: in,
		Revision:    currentRev + 1,
		UpdatedAt:   time.Now().UTC(),
	}
	record, err := encodeConfig(next)
	if err != nil {
		return Config{}, err
	}
	if _, err = tx.Put(CollectionConfig, record, currentRev); err != nil {
		return Config{}, err
	}
	if err = emitEvent(tx, "linkapply.config.updated", map[string]any{
		"enabled":      next.Enabled,
		"auto_approve": next.AutoApprove,
		"revision":     next.Revision,
	}); err != nil {
		return Config{}, err
	}
	return next, nil
}

func (r *Repository) Config(ctx context.Context) (Config, error) {
	record, err := r.data.Get(ctx, CollectionConfig, ConfigRecordID)
	if errors.Is(err, moduledata.ErrNotFound) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	return decodeConfig(record)
}

func (r *Repository) SaveConfig(ctx context.Context, actor string, expected int64, in ConfigInput, key string) (Config, error) {
	if len(key) < 8 || len(key) > 160 {
		return Config{}, moduledata.ErrInvalid
	}
	if err := ValidateConfig(&in); err != nil {
		return Config{}, err
	}
	payload, _ := json.Marshal(struct {
		Expected int64       `json:"expected"`
		Input    ConfigInput `json:"input"`
	}{Expected: expected, Input: in})
	raw, err := r.data.Update(ctx, actor, "config.save", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		cfg, err := saveConfigTx(tx, expected, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(cfg)
	})
	if err != nil {
		return Config{}, err
	}
	var out Config
	err = json.Unmarshal(raw, &out)
	return out, err
}

func (r *Repository) Get(ctx context.Context, id string) (Application, error) {
	if strings.TrimSpace(id) == "" {
		return Application{}, moduledata.ErrInvalid
	}
	record, err := r.data.Get(ctx, CollectionApplications, id)
	if err != nil {
		return Application{}, err
	}
	return decodeApplication(record)
}

func boundedPage(page, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}

func (r *Repository) List(ctx context.Context, filter ListFilter) (ListResult, error) {
	if filter.Status != "" && !ValidStatus(filter.Status) {
		return ListResult{}, moduledata.ErrInvalid
	}
	page, limit := boundedPage(filter.Page, filter.Limit)
	queryText := strings.ToLower(strings.TrimSpace(filter.Query))
	if len(queryText) > 200 {
		return ListResult{}, moduledata.ErrInvalid
	}

	all := make([]Application, 0, 64)
	for offset := 0; offset < maxListScan; offset += 100 {
		rows, err := r.data.List(ctx, moduledata.Query{
			Collection: CollectionApplications,
			OrderBy:    "created",
			Offset:     offset,
			Limit:      100,
		})
		if err != nil {
			return ListResult{}, err
		}
		for _, rec := range rows.Items {
			app, err := decodeApplication(rec)
			if err != nil {
				return ListResult{}, err
			}
			all = append(all, app)
		}
		if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
			break
		}
	}

	var counts StatusCounts
	matched := make([]Application, 0, len(all))
	for _, app := range all {
		counts.All++
		switch app.Status {
		case StatusAutoApproved:
			counts.AutoApproved++
		case StatusApproved:
			counts.Approved++
		case StatusPending:
			counts.Pending++
		case StatusFailed:
			counts.Failed++
		case StatusRejected:
			counts.Rejected++
		case StatusRevoked:
			counts.Revoked++
		}
		if filter.Status != "" && app.Status != filter.Status {
			continue
		}
		if queryText != "" && !matchesQuery(app, queryText) {
			continue
		}
		matched = append(matched, app)
	}

	total := len(matched)
	start := (page - 1) * limit
	if start >= total {
		return ListResult{Items: []Application{}, Total: total, Page: page, PageSize: limit, Counts: counts}, nil
	}
	end := start + limit
	if end > total {
		end = total
	}
	return ListResult{
		Items:    matched[start:end],
		Total:    total,
		Page:     page,
		PageSize: limit,
		Counts:   counts,
	}, nil
}

func matchesQuery(app Application, q string) bool {
	haystack := strings.ToLower(strings.Join([]string{
		app.Name,
		app.URL,
		app.VerifyURL,
		app.Domain,
		app.Description,
		app.ContactEmail,
		app.AdminNote,
		app.LastCheck.FailureCode,
		app.LastCheck.FailureMessage,
	}, " "))
	return strings.Contains(haystack, q)
}

// LatestByDomain returns the most recent application submitted for domain, if any.
func (r *Repository) LatestByDomain(ctx context.Context, domain string) (Application, bool, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		return Application{}, false, nil
	}
	rows, err := r.data.List(ctx, moduledata.Query{
		Collection: CollectionApplications,
		Filters:    map[string]string{"domain": domain},
		OrderBy:    "created",
		Offset:     0,
		Limit:      1,
	})
	if err != nil {
		return Application{}, false, err
	}
	if len(rows.Items) == 0 {
		return Application{}, false, nil
	}
	app, err := decodeApplication(rows.Items[0])
	if err != nil {
		return Application{}, false, err
	}
	return app, true, nil
}

func (r *Repository) Create(ctx context.Context, actor string, app Application, key string) (Application, error) {
	if len(key) < 8 || len(key) > 160 {
		return Application{}, moduledata.ErrInvalid
	}
	now := time.Now().UTC()
	if app.ID == "" {
		app.ID = newID()
	}
	app.CreatedAt = now
	app.UpdatedAt = now
	app.Revision = 1
	if app.CheckCount < 1 && !app.LastCheck.CheckedAt.IsZero() {
		app.CheckCount = 1
	}
	payload, _ := json.Marshal(app)
	raw, err := r.data.Update(ctx, actor, "application.create", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		record, err := encodeApplication(app)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Put(CollectionApplications, record, 0); err != nil {
			return nil, err
		}
		if err = emitEvent(tx, "linkapply.application.created", map[string]any{
			"id":        app.ID,
			"domain":    app.Domain,
			"status":    app.Status,
			"friend_id": app.FriendID,
			"revision":  app.Revision,
		}); err != nil {
			return nil, err
		}
		return json.Marshal(app)
	})
	if err != nil {
		return Application{}, err
	}
	var out Application
	err = json.Unmarshal(raw, &out)
	return out, err
}

func (r *Repository) Update(ctx context.Context, actor, operation, id string, expected int64, key string, mutate func(*Application) error) (Application, error) {
	if strings.TrimSpace(id) == "" || len(key) < 8 || len(key) > 160 || mutate == nil {
		return Application{}, moduledata.ErrInvalid
	}
	if operation == "" {
		operation = "application.update"
	}
	payload, _ := json.Marshal(struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
		Op       string `json:"op"`
	}{ID: id, Revision: expected, Op: operation})
	raw, err := r.data.Update(ctx, actor, operation, key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		current, err := tx.Get(CollectionApplications, id)
		if err != nil {
			return nil, err
		}
		app, err := decodeApplication(current)
		if err != nil {
			return nil, err
		}
		if expected > 0 && app.Revision != expected {
			return nil, moduledata.ErrConflict
		}
		if err = mutate(&app); err != nil {
			return nil, err
		}
		app.Revision++
		app.UpdatedAt = time.Now().UTC()
		record, err := encodeApplication(app)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Put(CollectionApplications, record, current.Revision); err != nil {
			return nil, err
		}
		if err = emitEvent(tx, "linkapply."+operation, map[string]any{
			"id":        app.ID,
			"domain":    app.Domain,
			"status":    app.Status,
			"friend_id": app.FriendID,
			"revision":  app.Revision,
		}); err != nil {
			return nil, err
		}
		return json.Marshal(app)
	})
	if err != nil {
		return Application{}, err
	}
	var out Application
	err = json.Unmarshal(raw, &out)
	return out, err
}

func (r *Repository) Delete(ctx context.Context, actor, id string, expected int64, key string) error {
	if strings.TrimSpace(id) == "" || len(key) < 8 || len(key) > 160 {
		return moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}{ID: id, Revision: expected})
	_, err := r.data.Update(ctx, actor, "application.delete", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		current, err := tx.Get(CollectionApplications, id)
		if err != nil {
			return nil, err
		}
		app, err := decodeApplication(current)
		if err != nil {
			return nil, err
		}
		if expected > 0 && app.Revision != expected {
			return nil, moduledata.ErrConflict
		}
		if err = tx.Delete(CollectionApplications, id, current.Revision); err != nil {
			return nil, err
		}
		if err = emitEvent(tx, "linkapply.application.deleted", map[string]any{
			"id":       app.ID,
			"domain":   app.Domain,
			"revision": app.Revision,
		}); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), nil
	})
	return err
}
