// Package config loads the site's non-secret and secret settings independently.
package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Admin struct {
	Issuer  string `yaml:"issuer" json:"issuer"`
	Subject string `yaml:"subject" json:"subject"`
}

type OIDC struct {
	Issuer   string   `yaml:"issuer"`
	ClientID string   `yaml:"client_id"`
	Scopes   []string `yaml:"scopes"`
	// DisplayName names the identity provider on the sign-in page, for example
	// "Hoshi ID". Without it the page falls back to the issuer hostname, or
	// generic wording when no issuer is configured.
	DisplayName string `yaml:"display_name"`
}

// PublicCSP lists extra origins that public HTML pages may load scripts from
// and send requests to, such as an analytics beacon the ingress injects. Sign-in,
// account, management, notification and API responses never include them.
type PublicCSP struct {
	ScriptSrc  []string `yaml:"script_src"`
	ConnectSrc []string `yaml:"connect_src"`
}

// SharedPreferences configures optional cross-subdomain preference cookies and
// consent banner behavior using caller-chosen cookie names and consent tokens.
type SharedPreferences struct {
	CookieDomain         string   `yaml:"cookie_domain" json:"cookie_domain,omitempty"`
	LanguageCookie       string   `yaml:"language_cookie" json:"language_cookie,omitempty"`
	SharedLanguages      []string `yaml:"shared_languages,omitempty" json:"shared_languages,omitempty"`
	ThemeCookie          string   `yaml:"theme_cookie" json:"theme_cookie,omitempty"`
	ConsentCookie        string   `yaml:"consent_cookie" json:"consent_cookie,omitempty"`
	ConsentAllowed       string   `yaml:"consent_allowed" json:"consent_allowed,omitempty"`
	ConsentEssential     string   `yaml:"consent_essential" json:"consent_essential,omitempty"`
	DisableConsentBanner bool     `yaml:"disable_consent_banner" json:"disable_consent_banner,omitempty"`
}

func (p SharedPreferences) Enabled() bool {
	return p.CookieDomain != "" ||
		p.LanguageCookie != "" ||
		len(p.SharedLanguages) > 0 ||
		p.ThemeCookie != "" ||
		p.ConsentCookie != "" ||
		p.ConsentAllowed != "" ||
		p.ConsentEssential != "" ||
		p.DisableConsentBanner
}

var (
	sharedCookieTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	sharedCookieDomainRegex  = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
)

func normalizeSharedLanguage(tag string) string {
	raw := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
	switch raw {
	case "zh-hant", "zh-tw", "zh-hk", "zh-mo":
		return "zh-Hant"
	case "zh", "zh-hans", "zh-cn", "zh-sg", "zh-my":
		return "zh"
	case "en", "ja", "ko":
		return raw
	default:
		return ""
	}
}

func (p SharedPreferences) AllowsSharedLanguage(lang string) bool {
	if len(p.SharedLanguages) == 0 {
		return true
	}
	norm := normalizeSharedLanguage(lang)
	if norm == "" {
		return false
	}
	for _, item := range p.SharedLanguages {
		if normalizeSharedLanguage(item) == norm {
			return true
		}
	}
	return false
}

func (p *SharedPreferences) normalize() {
	p.CookieDomain = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(p.CookieDomain)), ".")
	p.LanguageCookie = strings.TrimSpace(p.LanguageCookie)
	if len(p.SharedLanguages) > 0 {
		seen := make(map[string]bool, len(p.SharedLanguages))
		out := make([]string, 0, len(p.SharedLanguages))
		for _, item := range p.SharedLanguages {
			trimmed := strings.TrimSpace(item)
			norm := normalizeSharedLanguage(trimmed)
			if norm == "" {
				out = append(out, trimmed)
				continue
			}
			if !seen[norm] {
				seen[norm] = true
				out = append(out, norm)
			}
		}
		p.SharedLanguages = out
	}
	p.ThemeCookie = strings.TrimSpace(p.ThemeCookie)
	p.ConsentCookie = strings.TrimSpace(p.ConsentCookie)
	p.ConsentAllowed = strings.TrimSpace(p.ConsentAllowed)
	p.ConsentEssential = strings.TrimSpace(p.ConsentEssential)
}

func (p SharedPreferences) Validate() error {
	if !p.Enabled() {
		return nil
	}
	for _, item := range p.SharedLanguages {
		if normalizeSharedLanguage(item) == "" {
			return fmt.Errorf("shared_preferences.shared_languages contains unsupported language %q", item)
		}
	}
	for _, item := range []struct {
		field, val string
	}{
		{"shared_preferences.language_cookie", p.LanguageCookie},
		{"shared_preferences.theme_cookie", p.ThemeCookie},
		{"shared_preferences.consent_cookie", p.ConsentCookie},
	} {
		if item.val != "" && !sharedCookieTokenPattern.MatchString(item.val) {
			return fmt.Errorf("%s must contain 1 to 64 ASCII letters, digits, dots, underscores or hyphens", item.field)
		}
	}
	if p.ConsentCookie != "" {
		if p.ConsentAllowed == "" || p.ConsentEssential == "" {
			return errors.New("shared_preferences.consent_allowed and consent_essential are required when consent_cookie is set")
		}
		if !sharedCookieTokenPattern.MatchString(p.ConsentAllowed) || !sharedCookieTokenPattern.MatchString(p.ConsentEssential) {
			return errors.New("shared_preferences consent values must contain 1 to 64 ASCII letters, digits, dots, underscores or hyphens")
		}
		if p.ConsentAllowed == p.ConsentEssential {
			return errors.New("shared_preferences.consent_allowed and consent_essential must be distinct")
		}
	}
	if p.CookieDomain != "" {
		if len(p.CookieDomain) > 253 || !sharedCookieDomainRegex.MatchString(p.CookieDomain) {
			return errors.New("shared_preferences.cookie_domain must be a multi-label DNS domain")
		}
		for _, label := range strings.Split(p.CookieDomain, ".") {
			if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return errors.New("shared_preferences.cookie_domain contains an invalid DNS label")
			}
		}
	}
	return nil
}

type Secrets struct {
	DatabaseDSN       string            `yaml:"database_dsn" json:"-"`
	SMTPPassword      string            `yaml:"smtp_password" json:"-"`
	OIDCClientSecret  string            `yaml:"oidc_client_secret" json:"-"`
	TokenKey          string            `yaml:"token_key" json:"-"`
	TokenKeyVersion   string            `yaml:"token_key_version" json:"-"`
	PreviousTokenKeys map[string]string `yaml:"previous_token_keys" json:"-"`
	IPHashKey         string            `yaml:"ip_hash_key" json:"-"`
}

type Config struct {
	Notify               Notify            `yaml:"notify"`
	Listen               string            `yaml:"listen"`
	PublicURL            string            `yaml:"public_url"`
	Title                string            `yaml:"title"`
	Tagline              string            `yaml:"tagline"`
	Author               string            `yaml:"author"`
	Description          string            `yaml:"description"`
	Timezone             string            `yaml:"timezone"`
	DatabasePath         string            `yaml:"database_path"`
	DatabaseDriver       string            `yaml:"database_driver"`
	MediaDir             string            `yaml:"media_dir"`
	Theme                string            `yaml:"theme"`
	ThemesDir            string            `yaml:"themes_dir"`
	PluginsDir           string            `yaml:"plugins_dir"`
	DisabledModules      []string          `yaml:"disabled_modules"`
	HomePageSize         int               `yaml:"home_page_size"`
	SearchMode           string            `yaml:"search_mode"`
	TrustedProxies       []string          `yaml:"trusted_proxies"`
	PublicCSP            PublicCSP         `yaml:"public_csp"`
	SharedPreferences    SharedPreferences `yaml:"shared_preferences"`
	Admins               []Admin           `yaml:"admins"`
	OIDC                 OIDC              `yaml:"oidc"`
	Setup                Setup             `yaml:"setup"`
	SingleNode           bool              `yaml:"single_node"`
	Development          bool              `yaml:"development"`
	SessionIdleMinutes   int               `yaml:"session_idle_minutes"`
	SessionAbsoluteHours int               `yaml:"session_absolute_hours"`
	Secrets              Secrets           `yaml:"-" json:"-"`
}

// Sign-in lifetime. A session ends after the idle period without requests or
// at the absolute limit, whichever comes first. Management requests still
// refresh and introspect the provider token, so revocation at the identity
// provider takes effect regardless of the site session length.
const (
	DefaultSessionIdleMinutes   = 7 * 24 * 60
	DefaultSessionAbsoluteHours = 30 * 24
	MaxSessionIdleMinutes       = 30 * 24 * 60
	MaxSessionAbsoluteHours     = 90 * 24
)

func Defaults() Config {
	return Config{Listen: "127.0.0.1:26820", PublicURL: "http://localhost:26820", Title: "Hoshiki", Author: "Hoshi", Timezone: "Asia/Taipei", DatabasePath: "data/hoshiki.db", MediaDir: "data/media", Theme: "celestia", HomePageSize: 7, SearchMode: "client", SingleNode: true, Development: true, SessionIdleMinutes: DefaultSessionIdleMinutes, SessionAbsoluteHours: DefaultSessionAbsoluteHours, OIDC: OIDC{Scopes: []string{"openid", "profile", "email", "offline_access"}}, Secrets: Secrets{TokenKeyVersion: "v1"}}
}

func decodeFile(path string, out any) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open configuration: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return errors.New("configuration exceeds the size limit or cannot be read")
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err = d.Decode(out); err != nil {
		return errors.New("configuration contains invalid syntax, types or unknown fields")
	}
	var extra any
	if err = d.Decode(&extra); err != io.EOF {
		return errors.New("configuration must contain exactly one document")
	}
	return nil
}

func Load(path, secretsPath string) (Config, error) {
	c := Defaults()
	if path != "" {
		if err := decodeFile(path, &c); err != nil {
			return c, err
		}
	}
	if secretsPath != "" {
		stat, err := os.Stat(secretsPath)
		if err != nil {
			return c, errors.New("cannot read secrets file")
		}
		if runtime.GOOS != "windows" && stat.Mode().Perm()&0077 != 0 {
			return c, errors.New("secrets file must be accessible only by its owner")
		}
		if err = decodeFile(secretsPath, &c.Secrets); err != nil {
			return c, err
		}
	}
	c.PublicURL = strings.TrimSuffix(c.PublicURL, "/")
	c.Setup.AdminEmail = strings.ToLower(strings.TrimSpace(c.Setup.AdminEmail))
	c.SharedPreferences.normalize()
	for i := range c.DisabledModules {
		c.DisabledModules[i] = strings.TrimSpace(c.DisabledModules[i])
	}
	return c, c.Validate()
}

func (c Config) AuthEnabled() bool { return c.OIDC.Issuer != "" && c.OIDC.ClientID != "" }
func Key(value string) ([]byte, error) {
	encoding := base64.StdEncoding.Strict()
	if !strings.HasSuffix(value, "=") {
		encoding = base64.RawStdEncoding.Strict()
	}
	b, err := encoding.DecodeString(value)
	if err != nil || len(b) != 32 {
		return nil, errors.New("secret key must be base64 encoded 32 bytes")
	}
	return b, nil
}
func (c Config) Validate() error {
	if c.SearchMode != "" && c.SearchMode != "client" && c.SearchMode != "server" {
		return errors.New("search_mode must be client or server")
	}
	if c.HomePageSize < 1 || c.HomePageSize > 30 {
		return errors.New("home_page_size must be between 1 and 30")
	}
	if err := c.Notify.Validate(c.Secrets); err != nil {
		return err
	}
	sp := c.SharedPreferences
	sp.normalize()
	if err := sp.Validate(); err != nil {
		return err
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("public_url must be an absolute origin")
	}
	if u.Scheme != "https" && !(c.Development && u.Scheme == "http" && loopback(u.Hostname())) {
		return errors.New("public_url requires HTTPS outside loopback development")
	}
	h, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return errors.New("listen must include host and port")
	}
	if c.Development && !loopback(h) {
		return errors.New("development must listen on loopback")
	}
	if c.DatabaseDriver != "" && c.DatabaseDriver != "sqlite" && c.DatabaseDriver != "postgres" && c.DatabaseDriver != "mysql" && c.DatabaseDriver != "external" {
		return errors.New("unsupported database_driver")
	}
	local := c.DatabaseDriver == "" || c.DatabaseDriver == "sqlite"
	if local && !c.SingleNode {
		return errors.New("SQLite deployment requires single_node: true")
	}
	if local && c.DatabasePath == "" || c.MediaDir == "" {
		return errors.New("database_path and media_dir are required")
	}
	if (c.DatabaseDriver == "postgres" || c.DatabaseDriver == "mysql") && c.Secrets.DatabaseDSN == "" {
		return errors.New("database_dsn is required in the secrets file")
	}
	if (local || c.DatabaseDriver == "external") && c.Secrets.DatabaseDSN != "" {
		return errors.New("database_dsn is only used by SQL server backends")
	}
	if _, err = time.LoadLocation(c.Timezone); err != nil {
		return errors.New("unknown timezone")
	}
	if c.SessionIdleMinutes < 1 || c.SessionIdleMinutes > MaxSessionIdleMinutes || c.SessionAbsoluteHours < 1 || c.SessionAbsoluteHours > MaxSessionAbsoluteHours {
		return errors.New("session duration is out of range")
	}
	for _, p := range c.TrustedProxies {
		if _, _, err = net.ParseCIDR(p); err != nil {
			return errors.New("trusted_proxies must contain CIDR networks")
		}
	}
	for _, sources := range [][]string{c.PublicCSP.ScriptSrc, c.PublicCSP.ConnectSrc} {
		if len(sources) > 16 {
			return errors.New("public_csp allows at most 16 origins per directive")
		}
		for _, source := range sources {
			if !cspOrigin(source) {
				return errors.New("public_csp entries must be exact https origins such as https://analytics.example.com")
			}
		}
	}
	if len(c.OIDC.DisplayName) > 80 || strings.ContainsAny(c.OIDC.DisplayName, "\r\n") {
		return errors.New("oidc.display_name must be one line of at most 80 bytes")
	}
	seenDisabled := map[string]bool{}
	for _, id := range c.DisabledModules {
		if id == "" || seenDisabled[id] {
			return errors.New("disabled_modules must contain unique non-empty module IDs")
		}
		seenDisabled[id] = true
	}
	if err := c.validateSetup(); err != nil {
		return err
	}
	if (c.OIDC.Issuer == "") != (c.OIDC.ClientID == "") {
		return errors.New("OIDC issuer and client_id must be configured together")
	}
	if c.AuthEnabled() {
		issuer, err := url.Parse(c.OIDC.Issuer)
		if err != nil || issuer.Host == "" || issuer.User != nil || issuer.RawQuery != "" || issuer.Fragment != "" || strings.HasSuffix(c.OIDC.Issuer, "/") {
			return errors.New("invalid OIDC issuer")
		}
		if issuer.Scheme != "https" && !(c.Development && issuer.Scheme == "http" && loopback(issuer.Hostname())) {
			return errors.New("OIDC issuer requires HTTPS")
		}
		if c.Secrets.OIDCClientSecret == "" {
			return errors.New("OIDC client secret is required")
		}
		found := false
		for _, s := range c.OIDC.Scopes {
			if s == "openid" {
				found = true
			}
			if strings.ContainsAny(s, " \t\r\n") {
				return errors.New("invalid OIDC scope")
			}
		}
		if !found {
			return errors.New("OIDC scopes must include openid")
		}
	}
	if c.AuthEnabled() {
		if err := c.validateSessionKeys(); err != nil {
			return err
		}
	}
	for _, a := range c.Admins {
		if strings.TrimSpace(a.Issuer) == "" || strings.TrimSpace(a.Subject) == "" || strings.ContainsAny(a.Issuer+a.Subject, "\r\n\x00") {
			return errors.New("admins must name an exact provider namespace and subject")
		}
	}
	return nil
}

func (c Config) validateSessionKeys() error {
	tokenKey, err := Key(c.Secrets.TokenKey)
	if err != nil {
		return err
	}
	ipHashKey, err := Key(c.Secrets.IPHashKey)
	if err != nil {
		return err
	}
	if bytes.Equal(tokenKey, ipHashKey) {
		return errors.New("token and IP hash keys must be different")
	}
	if !validKeyVersion(c.Secrets.TokenKeyVersion) {
		return errors.New("token_key_version must contain 1 to 32 letters, digits, underscores or hyphens")
	}
	for version, value := range c.Secrets.PreviousTokenKeys {
		if !validKeyVersion(version) || version == c.Secrets.TokenKeyVersion {
			return errors.New("invalid previous token key version")
		}
		if _, err := Key(value); err != nil {
			return err
		}
	}
	return nil
}

func validKeyVersion(version string) bool {
	if len(version) < 1 || len(version) > 32 {
		return false
	}
	for _, char := range version {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
			return false
		}
	}
	return true
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// cspOrigin accepts only an exact https origin. A keyword, wildcard, path or
// separator could otherwise widen or break the policy the value is joined into.
func cspOrigin(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	return value == "https://"+u.Host && !strings.ContainsAny(u.Host, "*;,'\" \t")
}
