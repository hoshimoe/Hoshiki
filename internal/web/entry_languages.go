package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type entryLanguageOption struct {
	Lang    string
	Label   string
	URL     string
	Current bool
	Primary bool
}

// preferredLanguage determines the reader's desired display language from:
// 1. Explicit ?lang= query parameter ("original" forces the entry's primary version)
// 2. Site-wide hoshiki.translation cookie
// 3. Accept-Language request header (used only when an entry actually provides an authored version)
func preferredLanguage(r *http.Request) (lang string, explicit bool) {
	return preferredLanguageWith(r, config.SharedPreferences{})
}

func (s *Server) preferredLanguage(r *http.Request) (lang string, explicit bool) {
	return preferredLanguageWith(r, s.cfg.SharedPreferences)
}

func preferredLanguageWith(r *http.Request, sp config.SharedPreferences) (lang string, explicit bool) {
	if r == nil {
		return "", false
	}
	if q := strings.TrimSpace(r.URL.Query().Get("lang")); q != "" {
		if strings.EqualFold(q, "original") {
			return "original", true
		}
		if norm := store.NormalizeLanguageTag(q); norm != "" {
			return norm, true
		}
	}
	if sp.LanguageCookie != "" {
		consentOK := true
		if sp.ConsentCookie != "" {
			consentOK = false
			if c, err := r.Cookie(sp.ConsentCookie); err == nil {
				val, err := url.QueryUnescape(c.Value)
				if err != nil {
					val = c.Value
				}
				if val == sp.ConsentAllowed {
					consentOK = true
				}
			}
		}
		if consentOK {
			readHostLang := func() string {
				if cookie, err := r.Cookie("hoshiki.translation"); err == nil && cookie.Value != "" {
					if unescaped, uerr := url.QueryUnescape(cookie.Value); uerr == nil {
						if norm := store.NormalizeLanguageTag(unescaped); norm != "" {
							return norm
						}
					}
				}
				return ""
			}
			hostLang := ""
			if len(sp.SharedLanguages) > 0 {
				hostLang = readHostLang()
				if hostLang != "" && !sp.AllowsSharedLanguage(hostLang) {
					return hostLang, true
				}
			}
			if cookie, err := r.Cookie(sp.LanguageCookie); err == nil && cookie.Value != "" {
				if unescaped, uerr := url.QueryUnescape(cookie.Value); uerr == nil {
					if norm := store.NormalizeLanguageTag(unescaped); norm != "" {
						return norm, true
					}
				}
			}
			if hostLang == "" {
				hostLang = readHostLang()
			}
			if hostLang != "" {
				return hostLang, true
			}
		}
	} else if cookie, err := r.Cookie("hoshiki.translation"); err == nil && cookie.Value != "" {
		if unescaped, uerr := url.QueryUnescape(cookie.Value); uerr == nil {
			if norm := store.NormalizeLanguageTag(unescaped); norm != "" {
				return norm, true
			}
		}
	}
	parts := strings.Split(r.Header.Get("Accept-Language"), ",")
	normalized := make([]string, 0, len(parts))
	for _, part := range parts {
		tag, params, hasParams := strings.Cut(part, ";")
		if hasParams {
			qVal := strings.ToLower(strings.TrimSpace(params))
			if strings.HasPrefix(qVal, "q=") {
				qNum := strings.TrimSpace(strings.TrimPrefix(qVal, "q="))
				if qNum == "0" || qNum == "0.0" || qNum == "0.00" || qNum == "0.000" {
					continue
				}
			}
		}
		raw := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
		if raw == "" || raw == "*" {
			continue
		}
		normalized = append(normalized, raw)
	}
	for i, raw := range normalized {
		if raw == "zh" || strings.HasPrefix(raw, "zh-") {
			norm := store.NormalizeLanguageTag(raw)
			if raw == "zh" || (norm == "zh" && !strings.Contains(raw, "hans") && !strings.Contains(raw, "cn") && !strings.Contains(raw, "sg") && !strings.Contains(raw, "my")) {
				// Bare "zh" carries no script hint; look ahead for a specific zh-* tag
				// before defaulting to Simplified Chinese ("zh").
				for j := i + 1; j < len(normalized); j++ {
					cand := normalized[j]
					if !strings.HasPrefix(cand, "zh-") {
						continue
					}
					if cand == "zh-tw" || cand == "zh-hk" || cand == "zh-mo" || cand == "zh-hant" || strings.HasPrefix(cand, "zh-hant-") {
						return "zh-Hant", false
					}
					if cand == "zh-cn" || cand == "zh-sg" || cand == "zh-my" || cand == "zh-hans" || strings.HasPrefix(cand, "zh-hans-") {
						return "zh", false
					}
				}
			}
			if norm != "" {
				return norm, false
			}
			continue
		}
		if norm := store.NormalizeLanguageTag(raw); norm != "" {
			return norm, false
		}
	}
	return "", false
}

// localizeEntry swaps Title, Excerpt, Body, and Format to the matching authored
// translation when available, and builds the ordered list of language switcher options.
func localizeEntry(e store.Entry, baseURL, desired string) (localized store.Entry, activeLang string, authoredMatch bool, options []entryLanguageOption) {
	localized = e
	primaryLang := store.NormalizeLanguageTag(e.Language)
	activeLang = primaryLang
	if len(e.Translations) == 0 {
		return localized, activeLang, false, nil
	}

	buildURL := func(code string, isPrimary bool) string {
		if baseURL == "" {
			return ""
		}
		u, err := url.Parse(baseURL)
		if err != nil {
			return baseURL
		}
		q := u.Query()
		if isPrimary && code == "" {
			q.Set("lang", "original")
		} else if isPrimary {
			q.Set("lang", code)
		} else {
			q.Set("lang", code)
		}
		u.RawQuery = q.Encode()
		return u.String()
	}

	matchedIndex := -1
	if desired != "" && desired != "original" {
		if primaryLang != "" && primaryLang == desired {
			authoredMatch = true
		} else {
			for i, tr := range e.Translations {
				if store.NormalizeLanguageTag(tr.Lang) == desired {
					matchedIndex = i
					authoredMatch = true
					break
				}
			}
		}
	}

	if matchedIndex >= 0 {
		tr := e.Translations[matchedIndex]
		localized.Title = tr.Title
		localized.Body = tr.Body
		localized.Excerpt = tr.Excerpt
		if tr.Format != "" {
			localized.Format = tr.Format
		} else {
			localized.Format = "markdown"
		}
		activeLang = store.NormalizeLanguageTag(tr.Lang)
	}

	primaryCode := primaryLang
	if primaryCode == "" {
		primaryCode = "original"
	}
	primaryLabel := store.LanguageLabel(primaryLang)
	if primaryLang == "" {
		primaryLabel = "原文"
	}
	options = make([]entryLanguageOption, 0, 1+len(e.Translations))
	options = append(options, entryLanguageOption{
		Lang:    primaryCode,
		Label:   primaryLabel,
		URL:     buildURL(primaryLang, true),
		Current: matchedIndex < 0,
		Primary: true,
	})
	for i, tr := range e.Translations {
		code := store.NormalizeLanguageTag(tr.Lang)
		if code == "" {
			continue
		}
		options = append(options, entryLanguageOption{
			Lang:    code,
			Label:   store.LanguageLabel(code),
			URL:     buildURL(code, false),
			Current: i == matchedIndex,
			Primary: false,
		})
	}
	return localized, activeLang, authoredMatch, options
}

func availableLanguageCodes(options []entryLanguageOption) string {
	if len(options) == 0 {
		return ""
	}
	codes := make([]string, 0, len(options))
	for _, opt := range options {
		if opt.Lang != "" {
			codes = append(codes, opt.Lang)
		}
	}
	return strings.Join(codes, ",")
}
