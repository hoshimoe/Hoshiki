package circle

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// RobotsPolicy represents parsed RFC 9309 robots.txt rules combined with
// Hoshiki Bot protocol directives (Hoshiki-Bot / Hoshiki-Feed).
type RobotsPolicy struct {
	MatchedAgent       string
	ExplicitDisallowed bool
	ExplicitReason     string
	ExplicitFeedURL    string
	CrawlDelay         time.Duration
	Rules              []robotsRule
}

type robotsRule struct {
	allow   bool
	pattern string
}

type robotsGroup struct {
	agents         []string
	rules          []robotsRule
	crawlDelay     time.Duration
	hoshikiDisable bool
	hoshikiFeed    string
}

// ParseRobots parses robots.txt text for botName (e.g. "HoshikiBot").
// Specific User-agent groups matching botName take precedence over "*".
// Also honors Hoshiki Bot extensions:
//   - Hoshiki-Bot: disallow | none | off
//   - X-Hoshiki-Bot: disallow | none | off
//   - Hoshiki-Feed: <url or path>
//   - X-Hoshiki-Feed / Hoshiki-RSS / X-Hoshiki-RSS: <url or path>
func ParseRobots(raw string, botName string, baseURL *url.URL) RobotsPolicy {
	botLower := strings.ToLower(strings.TrimSpace(botName))
	if botLower == "" {
		botLower = strings.ToLower(DefaultBotName)
	}

	var groups []*robotsGroup
	var current *robotsGroup
	seenRuleInGroup := false

	var globalDisable bool
	var globalFeed string

	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for _, line := range lines {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])

		switch key {
		case "user-agent":
			if val == "" {
				continue
			}
			if current == nil || seenRuleInGroup {
				current = &robotsGroup{}
				groups = append(groups, current)
				seenRuleInGroup = false
			}
			current.agents = append(current.agents, strings.ToLower(val))
		case "disallow":
			if current == nil {
				continue
			}
			seenRuleInGroup = true
			if val == "" {
				// Empty Disallow means allow all per RFC 9309.
				continue
			}
			current.rules = append(current.rules, robotsRule{allow: false, pattern: val})
		case "allow":
			if current == nil {
				continue
			}
			seenRuleInGroup = true
			if val == "" {
				continue
			}
			current.rules = append(current.rules, robotsRule{allow: true, pattern: val})
		case "crawl-delay":
			if current == nil {
				continue
			}
			seenRuleInGroup = true
			if secs, err := strconv.ParseFloat(val, 64); err == nil && secs > 0 {
				if secs > 10 {
					secs = 10
				}
				current.crawlDelay = time.Duration(secs * float64(time.Second))
			}
		case "hoshiki-bot", "x-hoshiki-bot":
			v := strings.ToLower(val)
			disabled := v == "disallow" || v == "deny" || v == "none" || v == "off" || v == "false" || v == "noindex" || v == "0"
			if current != nil {
				seenRuleInGroup = true
				if disabled {
					current.hoshikiDisable = true
				}
			} else if disabled {
				globalDisable = true
			}
		case "hoshiki-feed", "x-hoshiki-feed", "hoshiki-rss", "x-hoshiki-rss":
			if resolved := resolveDirectiveURL(val, baseURL); resolved != "" {
				if current != nil {
					seenRuleInGroup = true
					if current.hoshikiFeed == "" {
						current.hoshikiFeed = resolved
					}
				} else if globalFeed == "" {
					globalFeed = resolved
				}
			}
		}
	}

	// Pick highest-specificity matching groups: exact/prefix bot match beats "*".
	var exactRules []robotsRule
	var starRules []robotsRule
	var exactDelay, starDelay time.Duration
	var exactDisable, starDisable bool
	var exactFeed, starFeed string
	exactMatched := false
	starMatched := false

	for _, g := range groups {
		for _, agent := range g.agents {
			if agent == "*" {
				starMatched = true
				starRules = append(starRules, g.rules...)
				if g.crawlDelay > starDelay {
					starDelay = g.crawlDelay
				}
				if g.hoshikiDisable {
					starDisable = true
				}
				if g.hoshikiFeed != "" && starFeed == "" {
					starFeed = g.hoshikiFeed
				}
			} else if botAgentMatches(botLower, agent) {
				exactMatched = true
				exactRules = append(exactRules, g.rules...)
				if g.crawlDelay > exactDelay {
					exactDelay = g.crawlDelay
				}
				if g.hoshikiDisable {
					exactDisable = true
				}
				if g.hoshikiFeed != "" && exactFeed == "" {
					exactFeed = g.hoshikiFeed
				}
			}
		}
	}

	policy := RobotsPolicy{
		ExplicitFeedURL: globalFeed,
	}
	if exactMatched {
		policy.MatchedAgent = botName
		policy.Rules = exactRules
		policy.CrawlDelay = exactDelay
		if exactDisable {
			policy.ExplicitDisallowed = true
			policy.ExplicitReason = "robots.txt 透過 Hoshiki-Bot 指令明確禁用"
		}
		if exactFeed != "" {
			policy.ExplicitFeedURL = exactFeed
		}
	} else if starMatched {
		policy.MatchedAgent = "*"
		policy.Rules = starRules
		policy.CrawlDelay = starDelay
		if starDisable {
			policy.ExplicitDisallowed = true
			policy.ExplicitReason = "robots.txt 透過 Hoshiki-Bot 指令明確禁用"
		}
		if starFeed != "" && policy.ExplicitFeedURL == "" {
			policy.ExplicitFeedURL = starFeed
		}
	}
	if globalDisable {
		policy.ExplicitDisallowed = true
		policy.ExplicitReason = "robots.txt 全域 Hoshiki-Bot 指令明確禁用"
	}
	return policy
}

func botAgentMatches(botLower, ruleAgent string) bool {
	if ruleAgent == "" || ruleAgent == "*" {
		return false
	}
	// Strip version suffix if present in rule (e.g. "hoshikibot/1.0").
	if slash := strings.IndexByte(ruleAgent, '/'); slash > 0 {
		ruleAgent = ruleAgent[:slash]
	}
	return botLower == ruleAgent || strings.HasPrefix(botLower, ruleAgent)
}

func resolveDirectiveURL(raw string, base *url.URL) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var parsed *url.URL
	var err error
	if base != nil {
		parsed, err = base.Parse(trimmed)
	} else {
		parsed, err = url.Parse(trimmed)
	}
	if err != nil || parsed == nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}

// Allowed reports whether crawling pathWithQuery is allowed under this policy,
// returning (allowed, matchedRuleDescription).
func (p RobotsPolicy) Allowed(pathWithQuery string) (bool, string) {
	if p.ExplicitDisallowed {
		return false, p.ExplicitReason
	}
	if pathWithQuery == "" {
		pathWithQuery = "/"
	}
	if !strings.HasPrefix(pathWithQuery, "/") {
		pathWithQuery = "/" + pathWithQuery
	}

	bestLen := -1
	bestAllow := true
	bestPattern := ""
	for _, r := range p.Rules {
		if robotsPatternMatch(r.pattern, pathWithQuery) {
			score := len(r.pattern)
			if score > bestLen || (score == bestLen && r.allow && !bestAllow) {
				bestLen = score
				bestAllow = r.allow
				bestPattern = r.pattern
			}
		}
	}
	if bestLen < 0 {
		return true, ""
	}
	agent := p.MatchedAgent
	if agent == "" {
		agent = "*"
	}
	if bestAllow {
		return true, "User-agent: " + agent + " Allow: " + bestPattern
	}
	return false, "User-agent: " + agent + " Disallow: " + bestPattern
}

// robotsPatternMatch implements RFC 9309 wildcard (*) and end-anchor ($) matching.
func robotsPatternMatch(pattern, target string) bool {
	if pattern == "" {
		return false
	}
	mustEnd := false
	if strings.HasSuffix(pattern, "$") {
		mustEnd = true
		pattern = strings.TrimSuffix(pattern, "$")
	}
	parts := strings.Split(pattern, "*")
	pos := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		if i == 0 {
			if !strings.HasPrefix(target, part) {
				return false
			}
			pos = len(part)
			continue
		}
		idx := strings.Index(target[pos:], part)
		if idx < 0 {
			return false
		}
		pos += idx + len(part)
	}
	if mustEnd {
		if len(parts) == 1 {
			return target == parts[0]
		}
		last := parts[len(parts)-1]
		if last == "" {
			return true
		}
		return strings.HasSuffix(target, last) && pos <= len(target)
	}
	return true
}

// HTMLDiscovery holds Hoshiki Bot directives and RSS/Atom/JSON feed links found
// in an HTML page's <head>.
type HTMLDiscovery struct {
	Disallowed      bool
	DisallowReason  string
	ExplicitFeedURL string
	AlternateFeeds  []string
	PageTitle       string
}

// InspectHTML scans HTML bytes for Hoshiki Bot meta directives and <link rel="alternate"> feeds.
func InspectHTML(raw []byte, baseURL *url.URL, botName string) HTMLDiscovery {
	var out HTMLDiscovery
	botLower := strings.ToLower(strings.TrimSpace(botName))
	if botLower == "" {
		botLower = strings.ToLower(DefaultBotName)
	}

	z := html.NewTokenizer(strings.NewReader(string(raw)))
	inTitle := false
	var titleBuf strings.Builder
	seenFeeds := map[string]bool{}

	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			nameBytes, hasAttr := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "body" {
				// Stop scanning once we leave <head> to stay fast on large pages.
				return out
			}
			if tag == "title" && tt == html.StartTagToken && out.PageTitle == "" {
				inTitle = true
				continue
			}
			if tag == "meta" {
				var name, content string
				for hasAttr {
					k, v, more := z.TagAttr()
					key := strings.ToLower(string(k))
					if key == "name" {
						name = strings.ToLower(strings.TrimSpace(string(v)))
					} else if key == "content" {
						content = strings.TrimSpace(string(v))
					}
					hasAttr = more
				}
				switch name {
				case "hoshiki-bot", botLower:
					if isBotMetaDisallowed(content) {
						out.Disallowed = true
						out.DisallowReason = `<meta name="` + name + `" content="` + content + `"> 禁止抓取`
					}
				case "hoshiki-feed", "hoshiki-rss":
					if resolved := resolveDirectiveURL(content, baseURL); resolved != "" && out.ExplicitFeedURL == "" {
						out.ExplicitFeedURL = resolved
					}
				}
			} else if tag == "link" {
				var rel, typ, href string
				for hasAttr {
					k, v, more := z.TagAttr()
					key := strings.ToLower(string(k))
					switch key {
					case "rel":
						rel = strings.ToLower(strings.TrimSpace(string(v)))
					case "type":
						typ = strings.ToLower(strings.TrimSpace(string(v)))
					case "href":
						href = strings.TrimSpace(string(v))
					}
					hasAttr = more
				}
				if hasRelWord(rel, "alternate") && isFeedMIMEType(typ) {
					if resolved := resolveDirectiveURL(href, baseURL); resolved != "" && !seenFeeds[resolved] && len(out.AlternateFeeds) < 5 {
						seenFeeds[resolved] = true
						out.AlternateFeeds = append(out.AlternateFeeds, resolved)
					}
				}
			}
		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if tag == "title" && inTitle {
				inTitle = false
				out.PageTitle = strings.Join(strings.Fields(titleBuf.String()), " ")
			}
			if tag == "head" {
				return out
			}
		case html.TextToken:
			if inTitle && titleBuf.Len() < 256 {
				titleBuf.Write(z.Text())
			}
		}
	}
	return out
}

func isBotMetaDisallowed(content string) bool {
	for _, token := range strings.FieldsFunc(strings.ToLower(content), func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t'
	}) {
		switch token {
		case "disallow", "deny", "none", "off", "false", "noindex", "nofeed", "noarchive":
			return true
		}
	}
	return false
}

func hasRelWord(rel, want string) bool {
	for _, w := range strings.Fields(rel) {
		if w == want {
			return true
		}
	}
	return false
}

func isFeedMIMEType(typ string) bool {
	if semi := strings.IndexByte(typ, ';'); semi >= 0 {
		typ = strings.TrimSpace(typ[:semi])
	}
	switch typ {
	case "application/rss+xml", "application/atom+xml", "application/feed+json", "application/rdf+xml", "text/xml", "application/xml":
		return true
	default:
		return false
	}
}

// CheckResponseBotHeaders inspects HTTP response headers for Hoshiki Bot
// opt-out or explicit feed declarations.
func CheckResponseBotHeaders(h map[string][]string, baseURL *url.URL, botName string) (disallowed bool, reason string, explicitFeed string) {
	botLower := strings.ToLower(strings.TrimSpace(botName))
	if botLower == "" {
		botLower = strings.ToLower(DefaultBotName)
	}
	for k, vals := range h {
		lk := strings.ToLower(k)
		switch lk {
		case "x-hoshiki-bot", "hoshiki-bot":
			for _, v := range vals {
				if isBotMetaDisallowed(v) {
					return true, "HTTP 標頭 " + k + ": " + v + " 禁止抓取", ""
				}
			}
		case "x-hoshiki-feed", "hoshiki-feed", "x-hoshiki-rss":
			for _, v := range vals {
				if resolved := resolveDirectiveURL(v, baseURL); resolved != "" && explicitFeed == "" {
					explicitFeed = resolved
				}
			}
		case "x-robots-tag":
			for _, v := range vals {
				lower := strings.ToLower(v)
				// Match bot-specific directive like "HoshikiBot: none" or "HoshikiBot: noindex".
				if idx := strings.Index(lower, botLower+":"); idx >= 0 {
					after := strings.TrimSpace(lower[idx+len(botLower)+1:])
					if isBotMetaDisallowed(after) {
						return true, "HTTP 標頭 X-Robots-Tag 禁止 " + botName + " 抓取", ""
					}
				}
			}
		}
	}
	return false, "", explicitFeed
}
