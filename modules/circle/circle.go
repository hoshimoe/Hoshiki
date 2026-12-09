// Package circle owns the server-side friend RSS aggregator ("朋友圈 / 魚塘"),
// the Hoshiki Bot protocol & robots.txt policy engine, per-friend source states,
// and aggregated feed items. Its only persistence dependency is moduledata.
package circle

import (
	"context"
	"crypto/sha256"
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
	ModuleID          = "circle"
	CollectionConfig  = "config"
	CollectionSources = "sources"
	CollectionItems   = "items"
	ConfigRecordID    = "default"

	// Four explicit per-friend crawl / Bot states.
	StateFetchable   = "fetchable"    // 可抓取（驗證通過並可定期拉取）
	StateAutoGuess   = "auto_guess"   // 未填寫 RSS 來源，自動按常見路徑猜測
	StateDisabled    = "disabled"     // 該明確禁用（管理員或 robots.txt / Hoshiki Bot 禁用）
	StateExplicitRSS = "explicit_rss" // 該鏈接明確 RSS 來源（友鏈欄位／管理員／Hoshiki-Feed 宣告）

	PolicyAuto = "" // 自動依友鏈設定與 Hoshiki Bot 協議決定

	DiscoveryNone           = "none"
	DiscoveryExplicitFriend = "explicit_friend"
	DiscoveryExplicitAdmin  = "explicit_admin"
	DiscoveryHoshikiFeed    = "hoshiki_feed"
	DiscoveryHTMLAlternate  = "html_alternate"
	DiscoveryCommonPath     = "common_path"

	RobotsUnknown    = "unknown"
	RobotsAllowed    = "allowed"
	RobotsDisallowed = "disallowed"
	RobotsNotFound   = "not_found"
	RobotsSkipped    = "skipped"
	RobotsError      = "error"

	DefaultBotName = "HoshikiBot"

	maxScanRecords = 5000
)

func Definition() moduledata.Definition {
	return moduledata.Definition{
		ID:      ModuleID,
		Version: 1,
		Collections: []moduledata.Collection{
			{Name: CollectionConfig},
			{Name: CollectionSources, Indexes: []string{"state", "name"}},
			{Name: CollectionItems, Indexes: []string{"friend", "published"}},
		},
	}
}

type ConfigInput struct {
	Enabled             bool     `json:"enabled"`
	SchedulerEnabled    bool     `json:"scheduler_enabled"`
	RespectRobots       bool     `json:"respect_robots"`
	AllowAutoGuess      bool     `json:"allow_auto_guess"`
	BotName             string   `json:"bot_name"`
	UserAgent           string   `json:"user_agent"`
	SyncIntervalMinutes int      `json:"sync_interval_minutes"`
	MaxItemsPerFriend   int      `json:"max_items_per_friend"`
	MaxTotalItems       int      `json:"max_total_items"`
	MaxItemAgeDays      int      `json:"max_item_age_days"`
	Concurrency         int      `json:"concurrency"`
	ExcludedCategories  []string `json:"excluded_categories"`
	ProxyURL            string   `json:"proxy_url"`
	ProxyFallbackDirect bool     `json:"proxy_fallback_direct"`
	TimeoutSeconds      int      `json:"timeout_seconds"`
	MaxRedirects        int      `json:"max_redirects"`
	PageTitle           string   `json:"page_title"`
	PageSubtitle        string   `json:"page_subtitle"`
	ShowBotProtocol     bool     `json:"show_bot_protocol"`
}

type Config struct {
	ConfigInput
	LastSyncAt time.Time `json:"last_sync_at,omitempty"`
	Revision   int64     `json:"revision"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// PublicConfig exposes only non-sensitive display & Bot documentation fields.
// ProxyURL, timeout, concurrency, and internal fetcher flags are omitted.
type PublicConfig struct {
	Enabled             bool      `json:"enabled"`
	RespectRobots       bool      `json:"respect_robots"`
	AllowAutoGuess      bool      `json:"allow_auto_guess"`
	BotName             string    `json:"bot_name"`
	BotUserAgent        string    `json:"bot_user_agent"`
	SyncIntervalMinutes int       `json:"sync_interval_minutes"`
	PageTitle           string    `json:"page_title"`
	PageSubtitle        string    `json:"page_subtitle"`
	ShowBotProtocol     bool      `json:"show_bot_protocol"`
	LastSyncAt          time.Time `json:"last_sync_at,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		ConfigInput: ConfigInput{
			Enabled:             true,
			SchedulerEnabled:    true,
			RespectRobots:       true,
			AllowAutoGuess:      true,
			BotName:             DefaultBotName,
			SyncIntervalMinutes: 120,
			MaxItemsPerFriend:   5,
			MaxTotalItems:       300,
			MaxItemAgeDays:      180,
			Concurrency:         4,
			ExcludedCategories:  []string{"tobec"},
			TimeoutSeconds:      15,
			MaxRedirects:        5,
			PageTitle:           "朋友圈",
			PageSubtitle:        "匯聚友人帳最新動態，由伺服器定時聚合以保護訪客隱私",
			ShowBotProtocol:     true,
		},
	}
}

func (c Config) EffectiveBotName() string {
	name := strings.TrimSpace(c.BotName)
	if name == "" {
		return DefaultBotName
	}
	return name
}

func (c Config) EffectiveUserAgent(publicURL string) string {
	if ua := strings.TrimSpace(c.UserAgent); ua != "" {
		return ua
	}
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if base != "" {
		return c.EffectiveBotName() + "/1.0 (+" + base + "/circle#hoshiki-bot)"
	}
	return c.EffectiveBotName() + "/1.0"
}

func (c Config) Public(publicURL string) PublicConfig {
	title := strings.TrimSpace(c.PageTitle)
	if title == "" {
		title = "朋友圈"
	}
	return PublicConfig{
		Enabled:             c.Enabled,
		RespectRobots:       c.RespectRobots,
		AllowAutoGuess:      c.AllowAutoGuess,
		BotName:             c.EffectiveBotName(),
		BotUserAgent:        c.EffectiveUserAgent(publicURL),
		SyncIntervalMinutes: c.SyncIntervalMinutes,
		PageTitle:           title,
		PageSubtitle:        strings.TrimSpace(c.PageSubtitle),
		ShowBotProtocol:     c.ShowBotProtocol,
		LastSyncAt:          c.LastSyncAt,
	}
}

// FriendRef is the minimal friend snapshot provided by the host without
// coupling circle directly to the friends package internals.
type FriendRef struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Category    string `json:"category"`
	AvatarURL   string `json:"avatar_url"`
	IconURL     string `json:"icon_url"`
	RSSURL      string `json:"rss_url"`
	Visible     bool   `json:"visible"`
	Description string `json:"description"`
}

// Source tracks one friend site's RSS source, Bot/robots.txt status, and policy.
type Source struct {
	FriendID         string    `json:"friend_id"`
	FriendName       string    `json:"friend_name"`
	FriendURL        string    `json:"friend_url"`
	FriendAvatar     string    `json:"friend_avatar,omitempty"`
	FriendCategory   string    `json:"friend_category,omitempty"`
	FriendRSSURL     string    `json:"friend_rss_url,omitempty"`
	PolicyMode       string    `json:"policy_mode"` // "" (auto) | fetchable | auto_guess | disabled | explicit_rss
	OverrideRSSURL   string    `json:"override_rss_url,omitempty"`
	AdminNote        string    `json:"admin_note,omitempty"`
	State            string    `json:"state"` // fetchable | auto_guess | disabled | explicit_rss
	StateReason      string    `json:"state_reason,omitempty"`
	DiscoveryMethod  string    `json:"discovery_method,omitempty"`
	DiscoveredRSSURL string    `json:"discovered_rss_url,omitempty"`
	EffectiveRSSURL  string    `json:"effective_rss_url,omitempty"`
	RobotsStatus     string    `json:"robots_status,omitempty"`
	RobotsRule       string    `json:"robots_rule,omitempty"`
	RobotsCheckedAt  time.Time `json:"robots_checked_at,omitempty"`
	FeedTitle        string    `json:"feed_title,omitempty"`
	LastHTTPStatus   int       `json:"last_http_status,omitempty"`
	LastError        string    `json:"last_error,omitempty"`
	ViaProxy         bool      `json:"via_proxy"`
	LatencyMs        int64     `json:"latency_ms,omitempty"`
	ETag             string    `json:"etag,omitempty"`
	LastModified     string    `json:"last_modified,omitempty"`
	ItemCount        int       `json:"item_count"`
	LastFetchedAt    time.Time `json:"last_fetched_at,omitempty"`
	LastSuccessAt    time.Time `json:"last_success_at,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
	Revision         int64     `json:"revision"`
}

// FeedItem represents one sanitized, server-fetched friend article.
type FeedItem struct {
	ID           string    `json:"id"`
	FriendID     string    `json:"friend_id"`
	FriendName   string    `json:"friend_name"`
	FriendURL    string    `json:"friend_url"`
	FriendAvatar string    `json:"friend_avatar,omitempty"`
	Title        string    `json:"title"`
	URL          string    `json:"url"`
	Summary      string    `json:"summary,omitempty"`
	Author       string    `json:"author,omitempty"`
	PublishedAt  time.Time `json:"published_at"`
	FetchedAt    time.Time `json:"fetched_at"`
	Hidden       bool      `json:"hidden,omitempty"`
	Revision     int64     `json:"revision"`
}

type StateCounts struct {
	All         int `json:"all"`
	Fetchable   int `json:"fetchable"`
	AutoGuess   int `json:"auto_guess"`
	Disabled    int `json:"disabled"`
	ExplicitRSS int `json:"explicit_rss"`
}

type SourceListResult struct {
	Items      []Source    `json:"items"`
	Total      int         `json:"total"`
	Page       int         `json:"page"`
	PageSize   int         `json:"page_size"`
	Counts     StateCounts `json:"counts"`
	TotalItems int         `json:"total_items"`
}

type ItemListFilter struct {
	FriendID      string
	Query         string
	IncludeHidden bool
	Page          int
	Limit         int
}

type FriendSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	AvatarURL string `json:"avatar_url,omitempty"`
	ItemCount int    `json:"item_count"`
}

type ItemListResult struct {
	Items    []FeedItem      `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
	Friends  []FriendSummary `json:"friends,omitempty"`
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

func ValidState(state string) bool {
	switch state {
	case StateFetchable, StateAutoGuess, StateDisabled, StateExplicitRSS:
		return true
	default:
		return false
	}
}

func ValidPolicyMode(mode string) bool {
	return mode == PolicyAuto || ValidState(mode)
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

func ValidateProxyURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 512 || !validText(trimmed, false) {
		return "", moduledata.ErrInvalid
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", moduledata.ErrInvalid
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", moduledata.ErrInvalid
	}
	return trimmed, nil
}

func ValidateOptionalHTTPURL(raw string, maxLen int) (string, error) {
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

func ValidateConfig(in *ConfigInput) error {
	if in == nil {
		return moduledata.ErrInvalid
	}
	in.BotName = strings.TrimSpace(in.BotName)
	if in.BotName == "" {
		in.BotName = DefaultBotName
	}
	if len(in.BotName) > 64 || !validText(in.BotName, false) || strings.ContainsAny(in.BotName, " \t\n\r/") {
		return moduledata.ErrInvalid
	}
	in.UserAgent = strings.TrimSpace(in.UserAgent)
	if len(in.UserAgent) > 300 || !validText(in.UserAgent, false) {
		return moduledata.ErrInvalid
	}
	if in.SyncIntervalMinutes == 0 {
		in.SyncIntervalMinutes = 120
	}
	if in.SyncIntervalMinutes < 15 || in.SyncIntervalMinutes > 1440 {
		return moduledata.ErrInvalid
	}
	if in.MaxItemsPerFriend == 0 {
		in.MaxItemsPerFriend = 5
	}
	if in.MaxItemsPerFriend < 1 || in.MaxItemsPerFriend > 30 {
		return moduledata.ErrInvalid
	}
	if in.MaxTotalItems == 0 {
		in.MaxTotalItems = 300
	}
	if in.MaxTotalItems < 20 || in.MaxTotalItems > 1000 {
		return moduledata.ErrInvalid
	}
	if in.MaxItemAgeDays < 0 || in.MaxItemAgeDays > 3650 {
		return moduledata.ErrInvalid
	}
	if in.Concurrency == 0 {
		in.Concurrency = 4
	}
	if in.Concurrency < 1 || in.Concurrency > 8 {
		return moduledata.ErrInvalid
	}
	if len(in.ExcludedCategories) > 24 {
		return moduledata.ErrInvalid
	}
	cats := make([]string, 0, len(in.ExcludedCategories))
	for _, c := range in.ExcludedCategories {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if len(c) > 120 || !validText(c, false) {
			return moduledata.ErrInvalid
		}
		if !slices.Contains(cats, c) {
			cats = append(cats, c)
		}
	}
	in.ExcludedCategories = cats

	var err error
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
	in.PageTitle = strings.TrimSpace(in.PageTitle)
	if in.PageTitle == "" {
		in.PageTitle = "朋友圈"
	}
	if len(in.PageTitle) > 80 || !validText(in.PageTitle, false) {
		return moduledata.ErrInvalid
	}
	in.PageSubtitle = strings.TrimSpace(strings.ReplaceAll(in.PageSubtitle, "\r\n", "\n"))
	if len(in.PageSubtitle) > 400 || !validText(in.PageSubtitle, true) {
		return moduledata.ErrInvalid
	}
	return nil
}

func MakeItemID(friendID, guidOrURL string) string {
	sum := sha256.Sum256([]byte(friendID + "\x00" + strings.TrimSpace(guidOrURL)))
	return hex.EncodeToString(sum[:16])
}

func invertedTimeKey(t time.Time, id string) string {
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
	if cfg.ExcludedCategories == nil {
		cfg.ExcludedCategories = []string{}
	}
	return cfg, nil
}

func encodeSource(s Source) (moduledata.Record, error) {
	if strings.TrimSpace(s.FriendID) == "" || !ValidState(s.State) || !ValidPolicyMode(s.PolicyMode) {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	data, err := json.Marshal(s)
	if err != nil {
		return moduledata.Record{}, err
	}
	if len(data) > moduledata.MaxDataBytes {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	nameKey := strings.ToLower(strings.TrimSpace(s.FriendName))
	if len(nameKey) > 120 {
		nameKey = nameKey[:120]
	}
	return moduledata.Record{
		ID:   s.FriendID,
		Data: data,
		Indexes: map[string]string{
			"state": s.State,
			"name":  nameKey + "/" + s.FriendID,
		},
	}, nil
}

func decodeSource(record moduledata.Record) (Source, error) {
	var s Source
	if err := json.Unmarshal(record.Data, &s); err != nil {
		return Source{}, err
	}
	if s.FriendID == "" {
		s.FriendID = record.ID
	}
	if !ValidState(s.State) {
		s.State = StateAutoGuess
	}
	return s, nil
}

func encodeItem(it FeedItem) (moduledata.Record, error) {
	if strings.TrimSpace(it.ID) == "" || strings.TrimSpace(it.FriendID) == "" || strings.TrimSpace(it.URL) == "" {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	if it.PublishedAt.IsZero() {
		it.PublishedAt = time.Now().UTC()
	}
	data, err := json.Marshal(it)
	if err != nil {
		return moduledata.Record{}, err
	}
	if len(data) > moduledata.MaxDataBytes {
		return moduledata.Record{}, moduledata.ErrInvalid
	}
	return moduledata.Record{
		ID:   it.ID,
		Data: data,
		Indexes: map[string]string{
			"friend":    it.FriendID,
			"published": invertedTimeKey(it.PublishedAt, it.ID),
		},
	}, nil
}

func decodeItem(record moduledata.Record) (FeedItem, error) {
	var it FeedItem
	if err := json.Unmarshal(record.Data, &it); err != nil {
		return FeedItem{}, err
	}
	if it.ID == "" {
		it.ID = record.ID
	}
	return it, nil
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
	rec, err := tx.Get(CollectionConfig, ConfigRecordID)
	if errors.Is(err, moduledata.ErrNotFound) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	return decodeConfig(rec)
}

func saveConfigTx(tx moduledata.Tx, expected int64, in ConfigInput) (Config, error) {
	if err := ValidateConfig(&in); err != nil {
		return Config{}, err
	}
	var currentRev int64
	var lastSync time.Time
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
		lastSync = stored.LastSyncAt
	} else if !errors.Is(err, moduledata.ErrNotFound) {
		return Config{}, err
	} else if expected > 0 {
		return Config{}, moduledata.ErrConflict
	}

	next := Config{
		ConfigInput: in,
		LastSyncAt:  lastSync,
		Revision:    currentRev + 1,
		UpdatedAt:   time.Now().UTC(),
	}
	rec, err := encodeConfig(next)
	if err != nil {
		return Config{}, err
	}
	if _, err = tx.Put(CollectionConfig, rec, currentRev); err != nil {
		return Config{}, err
	}
	if err = emitEvent(tx, "circle.config.updated", map[string]any{
		"enabled":           next.Enabled,
		"scheduler_enabled": next.SchedulerEnabled,
		"revision":          next.Revision,
	}); err != nil {
		return Config{}, err
	}
	return next, nil
}

func (r *Repository) Config(ctx context.Context) (Config, error) {
	rec, err := r.data.Get(ctx, CollectionConfig, ConfigRecordID)
	if errors.Is(err, moduledata.ErrNotFound) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	return decodeConfig(rec)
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

func (r *Repository) TouchLastSync(ctx context.Context, actor string, ts time.Time, key string) error {
	if len(key) < 8 || len(key) > 160 {
		return moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(map[string]any{"ts": ts.UTC()})
	_, err := r.data.Update(ctx, actor, "sync.touch", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		var currentRev int64
		cfg := DefaultConfig()
		current, err := tx.Get(CollectionConfig, ConfigRecordID)
		if err == nil {
			if decoded, dErr := decodeConfig(current); dErr == nil {
				cfg = decoded
			}
			currentRev = current.Revision
		} else if !errors.Is(err, moduledata.ErrNotFound) {
			return nil, err
		}
		cfg.LastSyncAt = ts.UTC()
		cfg.Revision = currentRev + 1
		cfg.UpdatedAt = time.Now().UTC()
		rec, err := encodeConfig(cfg)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Put(CollectionConfig, rec, currentRev); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), nil
	})
	return err
}

func (r *Repository) GetSource(ctx context.Context, friendID string) (Source, bool, error) {
	if strings.TrimSpace(friendID) == "" {
		return Source{}, false, moduledata.ErrInvalid
	}
	rec, err := r.data.Get(ctx, CollectionSources, friendID)
	if errors.Is(err, moduledata.ErrNotFound) {
		return Source{}, false, nil
	}
	if err != nil {
		return Source{}, false, err
	}
	s, err := decodeSource(rec)
	return s, true, err
}

func (r *Repository) AllSources(ctx context.Context) (map[string]Source, error) {
	out := map[string]Source{}
	for offset := 0; offset < maxScanRecords; offset += 100 {
		rows, err := r.data.List(ctx, moduledata.Query{
			Collection: CollectionSources,
			OrderBy:    "name",
			Offset:     offset,
			Limit:      100,
		})
		if err != nil {
			return nil, err
		}
		for _, rec := range rows.Items {
			s, err := decodeSource(rec)
			if err != nil {
				return nil, err
			}
			out[s.FriendID] = s
		}
		if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
			break
		}
	}
	return out, nil
}

// MergeSourceWithFriend computes the display Source record for a friend even if
// it has not been crawled yet, assigning one of the 4 states deterministically.
func MergeSourceWithFriend(cfg Config, f FriendRef, stored *Source) Source {
	avatar := strings.TrimSpace(f.AvatarURL)
	if avatar == "" {
		avatar = strings.TrimSpace(f.IconURL)
	}
	s := Source{
		FriendID:        f.ID,
		FriendName:      f.Name,
		FriendURL:       f.URL,
		FriendAvatar:    avatar,
		FriendCategory:  f.Category,
		FriendRSSURL:    strings.TrimSpace(f.RSSURL),
		RobotsStatus:    RobotsUnknown,
		DiscoveryMethod: DiscoveryNone,
	}
	if stored != nil {
		s = *stored
		s.FriendID = f.ID
		s.FriendName = f.Name
		s.FriendURL = f.URL
		s.FriendAvatar = avatar
		s.FriendCategory = f.Category
		s.FriendRSSURL = strings.TrimSpace(f.RSSURL)
	}

	excluded := isCategoryExcluded(cfg.ExcludedCategories, f.Category)
	switch s.PolicyMode {
	case StateDisabled:
		s.State = StateDisabled
		if s.StateReason == "" {
			s.StateReason = "管理員手動禁用"
		}
	case StateExplicitRSS:
		if s.RobotsStatus == RobotsDisallowed && cfg.RespectRobots {
			s.State = StateDisabled
		} else {
			s.State = StateExplicitRSS
			if s.OverrideRSSURL != "" {
				s.EffectiveRSSURL = s.OverrideRSSURL
				s.DiscoveryMethod = DiscoveryExplicitAdmin
			} else if s.FriendRSSURL != "" {
				s.EffectiveRSSURL = s.FriendRSSURL
				s.DiscoveryMethod = DiscoveryExplicitFriend
			}
		}
	case StateAutoGuess:
		if s.RobotsStatus == RobotsDisallowed && cfg.RespectRobots {
			s.State = StateDisabled
		} else if s.LastSuccessAt.IsZero() || s.EffectiveRSSURL == "" {
			s.State = StateAutoGuess
			if s.StateReason == "" {
				s.StateReason = "等待按常見路徑自動猜測 RSS"
			}
		} else {
			s.State = StateFetchable
		}
	case StateFetchable:
		if s.RobotsStatus == RobotsDisallowed && cfg.RespectRobots {
			s.State = StateDisabled
		} else {
			s.State = StateFetchable
		}
	default:
		// PolicyAuto
		if excluded {
			s.State = StateDisabled
			s.StateReason = "所屬分類已於全域設定排除"
		} else if s.RobotsStatus == RobotsDisallowed && cfg.RespectRobots {
			s.State = StateDisabled
		} else if s.OverrideRSSURL != "" {
			s.State = StateExplicitRSS
			s.EffectiveRSSURL = s.OverrideRSSURL
			s.DiscoveryMethod = DiscoveryExplicitAdmin
		} else if s.FriendRSSURL != "" {
			s.State = StateExplicitRSS
			s.EffectiveRSSURL = s.FriendRSSURL
			s.DiscoveryMethod = DiscoveryExplicitFriend
		} else if s.DiscoveryMethod == DiscoveryHoshikiFeed && s.DiscoveredRSSURL != "" {
			s.State = StateExplicitRSS
			s.EffectiveRSSURL = s.DiscoveredRSSURL
		} else if !s.LastSuccessAt.IsZero() && s.EffectiveRSSURL != "" {
			s.State = StateFetchable
		} else {
			s.State = StateAutoGuess
			if s.StateReason == "" {
				if cfg.AllowAutoGuess {
					s.StateReason = "未填寫 RSS，將自動按常見路徑猜測"
				} else {
					s.StateReason = "未填寫 RSS（全域自動猜測已關閉）"
				}
			}
		}
	}
	return s
}

func isCategoryExcluded(excluded []string, cat string) bool {
	c := strings.TrimSpace(cat)
	if c == "" {
		return false
	}
	for _, ex := range excluded {
		if strings.EqualFold(strings.TrimSpace(ex), c) {
			return true
		}
	}
	return false
}

func (r *Repository) SaveSource(ctx context.Context, actor string, s Source, key string) (Source, error) {
	if len(key) < 8 || len(key) > 160 || strings.TrimSpace(s.FriendID) == "" {
		return Source{}, moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(s)
	raw, err := r.data.Update(ctx, actor, "source.save", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		var currentRev int64
		if current, err := tx.Get(CollectionSources, s.FriendID); err == nil {
			currentRev = current.Revision
		} else if !errors.Is(err, moduledata.ErrNotFound) {
			return nil, err
		}
		s.Revision = currentRev + 1
		s.UpdatedAt = time.Now().UTC()
		rec, err := encodeSource(s)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Put(CollectionSources, rec, currentRev); err != nil {
			return nil, err
		}
		return json.Marshal(s)
	})
	if err != nil {
		return Source{}, err
	}
	var out Source
	err = json.Unmarshal(raw, &out)
	return out, err
}

// ReplaceFriendItems atomically replaces the stored feed items for one friend
// (preserving Hidden flags on previously hidden items) and updates its Source.
func (r *Repository) ReplaceFriendItems(ctx context.Context, actor string, s Source, items []FeedItem, keepExistingItems bool, key string) (Source, int, error) {
	if len(key) < 8 || len(key) > 160 || strings.TrimSpace(s.FriendID) == "" {
		return Source{}, 0, moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(map[string]any{
		"friend_id": s.FriendID,
		"state":     s.State,
		"keep":      keepExistingItems,
		"count":     len(items),
	})
	raw, err := r.data.Update(ctx, actor, "source.sync", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		// Load existing items for this friend to preserve Hidden flags and clean up stale ones.
		existing := map[string]struct {
			item FeedItem
			rev  int64
		}{}
		for offset := 0; offset < maxScanRecords; offset += 100 {
			rows, err := tx.List(moduledata.Query{
				Collection: CollectionItems,
				Filters:    map[string]string{"friend": s.FriendID},
				Offset:     offset,
				Limit:      100,
			})
			if err != nil {
				return nil, err
			}
			for _, rec := range rows.Items {
				it, err := decodeItem(rec)
				if err != nil {
					continue
				}
				existing[it.ID] = struct {
					item FeedItem
					rev  int64
				}{item: it, rev: rec.Revision}
			}
			if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
				break
			}
		}

		finalCount := len(existing)
		if !keepExistingItems {
			kept := map[string]bool{}
			finalCount = 0
			for _, it := range items {
				it.FriendID = s.FriendID
				it.FriendName = s.FriendName
				it.FriendURL = s.FriendURL
				it.FriendAvatar = s.FriendAvatar
				var prevRev int64
				if prev, ok := existing[it.ID]; ok {
					it.Hidden = prev.item.Hidden
					prevRev = prev.rev
				}
				it.Revision = prevRev + 1
				rec, err := encodeItem(it)
				if err != nil {
					continue
				}
				if _, err = tx.Put(CollectionItems, rec, prevRev); err != nil {
					return nil, err
				}
				kept[it.ID] = true
				finalCount++
			}
			for id, prev := range existing {
				if !kept[id] {
					if err := tx.Delete(CollectionItems, id, prev.rev); err != nil && !errors.Is(err, moduledata.ErrNotFound) {
						return nil, err
					}
				}
			}
		}

		var currentRev int64
		if current, err := tx.Get(CollectionSources, s.FriendID); err == nil {
			currentRev = current.Revision
		} else if !errors.Is(err, moduledata.ErrNotFound) {
			return nil, err
		}
		s.ItemCount = finalCount
		s.Revision = currentRev + 1
		s.UpdatedAt = time.Now().UTC()
		srcRec, err := encodeSource(s)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Put(CollectionSources, srcRec, currentRev); err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Source Source `json:"source"`
			Count  int    `json:"count"`
		}{Source: s, Count: finalCount})
	})
	if err != nil {
		return Source{}, 0, err
	}
	var out struct {
		Source Source `json:"source"`
		Count  int    `json:"count"`
	}
	err = json.Unmarshal(raw, &out)
	return out.Source, out.Count, err
}

// ClearFriendItems deletes all cached articles for one friend (e.g. when disabled).
func (r *Repository) ClearFriendItems(ctx context.Context, actor, friendID, key string) error {
	if len(key) < 8 || len(key) > 160 || strings.TrimSpace(friendID) == "" {
		return moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(map[string]string{"friend_id": friendID})
	_, err := r.data.Update(ctx, actor, "items.clear", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		for {
			rows, err := tx.List(moduledata.Query{
				Collection: CollectionItems,
				Filters:    map[string]string{"friend": friendID},
				Offset:     0,
				Limit:      100,
			})
			if err != nil {
				return nil, err
			}
			if len(rows.Items) == 0 {
				break
			}
			for _, rec := range rows.Items {
				if err := tx.Delete(CollectionItems, rec.ID, rec.Revision); err != nil && !errors.Is(err, moduledata.ErrNotFound) {
					return nil, err
				}
			}
		}
		return json.RawMessage(`true`), nil
	})
	return err
}

// PruneExcessItems trims the oldest items beyond maxTotalItems globally.
func (r *Repository) PruneExcessItems(ctx context.Context, actor string, maxTotal int, validFriendIDs map[string]bool, key string) error {
	if maxTotal < 20 || len(key) < 8 || len(key) > 160 {
		return nil
	}
	payload, _ := json.Marshal(map[string]int{"max": maxTotal})
	_, err := r.data.Update(ctx, actor, "items.prune", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		type entry struct {
			id       string
			friendID string
			rev      int64
		}
		all := make([]entry, 0, maxTotal+32)
		for offset := 0; offset < maxScanRecords; offset += 100 {
			rows, err := tx.List(moduledata.Query{
				Collection: CollectionItems,
				OrderBy:    "published",
				Offset:     offset,
				Limit:      100,
			})
			if err != nil {
				return nil, err
			}
			for _, rec := range rows.Items {
				it, err := decodeItem(rec)
				if err != nil {
					continue
				}
				all = append(all, entry{id: rec.ID, friendID: it.FriendID, rev: rec.Revision})
			}
			if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
				break
			}
		}
		kept := 0
		for _, e := range all {
			if validFriendIDs != nil && !validFriendIDs[e.friendID] {
				_ = tx.Delete(CollectionItems, e.id, e.rev)
				continue
			}
			kept++
			if kept > maxTotal {
				_ = tx.Delete(CollectionItems, e.id, e.rev)
			}
		}
		return json.RawMessage(`true`), nil
	})
	return err
}

func (r *Repository) SetItemHidden(ctx context.Context, actor, id string, expected int64, hidden bool, key string) (FeedItem, error) {
	if strings.TrimSpace(id) == "" || len(key) < 8 || len(key) > 160 {
		return FeedItem{}, moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(map[string]any{"id": id, "revision": expected, "hidden": hidden})
	raw, err := r.data.Update(ctx, actor, "item.visibility", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		rec, err := tx.Get(CollectionItems, id)
		if err != nil {
			return nil, err
		}
		it, err := decodeItem(rec)
		if err != nil {
			return nil, err
		}
		if expected > 0 && it.Revision != expected {
			return nil, moduledata.ErrConflict
		}
		it.Hidden = hidden
		it.Revision++
		next, err := encodeItem(it)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Put(CollectionItems, next, rec.Revision); err != nil {
			return nil, err
		}
		return json.Marshal(it)
	})
	if err != nil {
		return FeedItem{}, err
	}
	var out FeedItem
	err = json.Unmarshal(raw, &out)
	return out, err
}

func (r *Repository) DeleteItem(ctx context.Context, actor, id string, expected int64, key string) error {
	if strings.TrimSpace(id) == "" || len(key) < 8 || len(key) > 160 {
		return moduledata.ErrInvalid
	}
	payload, _ := json.Marshal(map[string]any{"id": id, "revision": expected})
	_, err := r.data.Update(ctx, actor, "item.delete", key, payload, func(tx moduledata.Tx) (json.RawMessage, error) {
		rec, err := tx.Get(CollectionItems, id)
		if err != nil {
			return nil, err
		}
		it, err := decodeItem(rec)
		if err != nil {
			return nil, err
		}
		if expected > 0 && it.Revision != expected {
			return nil, moduledata.ErrConflict
		}
		if err = tx.Delete(CollectionItems, id, rec.Revision); err != nil {
			return nil, err
		}
		return json.RawMessage(`true`), nil
	})
	return err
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

func (r *Repository) ListItems(ctx context.Context, filter ItemListFilter, disabledFriends map[string]bool) (ItemListResult, error) {
	page, limit := boundedPage(filter.Page, filter.Limit)
	queryText := strings.ToLower(strings.TrimSpace(filter.Query))
	if len(queryText) > 200 {
		return ItemListResult{}, moduledata.ErrInvalid
	}

	all := make([]FeedItem, 0, 128)
	for offset := 0; offset < maxScanRecords; offset += 100 {
		rows, err := r.data.List(ctx, moduledata.Query{
			Collection: CollectionItems,
			OrderBy:    "published",
			Offset:     offset,
			Limit:      100,
		})
		if err != nil {
			return ItemListResult{}, err
		}
		for _, rec := range rows.Items {
			it, err := decodeItem(rec)
			if err != nil {
				continue
			}
			if !filter.IncludeHidden {
				if it.Hidden || (disabledFriends != nil && disabledFriends[it.FriendID]) {
					continue
				}
			}
			all = append(all, it)
		}
		if offset+len(rows.Items) >= rows.Total || len(rows.Items) == 0 {
			break
		}
	}

	friendMap := map[string]*FriendSummary{}
	matched := make([]FeedItem, 0, len(all))
	for _, it := range all {
		fs, ok := friendMap[it.FriendID]
		if !ok {
			fs = &FriendSummary{ID: it.FriendID, Name: it.FriendName, URL: it.FriendURL, AvatarURL: it.FriendAvatar}
			friendMap[it.FriendID] = fs
		}
		fs.ItemCount++

		if filter.FriendID != "" && it.FriendID != filter.FriendID {
			continue
		}
		if queryText != "" {
			hay := strings.ToLower(it.Title + " " + it.Summary + " " + it.FriendName + " " + it.Author + " " + it.URL)
			if !strings.Contains(hay, queryText) {
				continue
			}
		}
		matched = append(matched, it)
	}

	friends := make([]FriendSummary, 0, len(friendMap))
	for _, fs := range friendMap {
		friends = append(friends, *fs)
	}
	slices.SortFunc(friends, func(a, b FriendSummary) int {
		if a.ItemCount != b.ItemCount {
			if a.ItemCount > b.ItemCount {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	total := len(matched)
	start := (page - 1) * limit
	if start >= total {
		return ItemListResult{Items: []FeedItem{}, Total: total, Page: page, PageSize: limit, Friends: friends}, nil
	}
	end := start + limit
	if end > total {
		end = total
	}
	return ItemListResult{
		Items:    matched[start:end],
		Total:    total,
		Page:     page,
		PageSize: limit,
		Friends:  friends,
	}, nil
}
