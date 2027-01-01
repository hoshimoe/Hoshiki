package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hoshimoe/hoshiki/internal/store"
)

// commentURLPattern matches plain-text http(s) URLs and standalone www. URLs,
// stopping before whitespace, HTML delimiters, quotes, and CJK punctuation.
var commentURLPattern = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>"'` + "`" + `\x00-\x1f\x7f\x{3000}-\x{303f}\x{ff01}-\x{ff60}]+`)

func uiMessage(ui map[string]string, key string) string {
	if ui != nil {
		if v, ok := ui[key]; ok {
			return v
		}
	}
	if v, ok := defaultUIStrings[defaultUILanguage][key]; ok {
		return v
	}
	return key
}

// formatCommentTime formats a comment's timestamp for public presentation.
// When exact is true, it renders the full date and hour/minute in loc plus an
// RFC3339 datetime attribute. When exact is false, it renders day-granularity
// relative wording ("Today" / "1 day ago" / "N days ago") using calendar days
// in loc and emits a date-only datetime attribute (YYYY-MM-DD) so clock time is
// never exposed.
func formatCommentTime(createdAt, now time.Time, loc *time.Location, exact bool, ui map[string]string) (string, string) {
	if loc == nil {
		loc = time.UTC
	}
	created := createdAt.In(loc)
	if exact {
		return created.Format("2006.01.02 15:04"), created.Format(time.RFC3339)
	}
	if now.IsZero() {
		now = time.Now()
	}
	current := now.In(loc)
	cy, cm, cd := created.Date()
	ny, nm, nd := current.Date()
	createdDay := time.Date(cy, cm, cd, 0, 0, 0, 0, time.UTC)
	nowDay := time.Date(ny, nm, nd, 0, 0, 0, 0, time.UTC)
	days := int(nowDay.Sub(createdDay) / (24 * time.Hour))
	if days < 0 {
		days = 0
	}
	dateAttr := created.Format("2006-01-02")
	switch days {
	case 0:
		return uiMessage(ui, "comment_time_today"), dateAttr
	case 1:
		return uiMessage(ui, "comment_time_day_ago"), dateAttr
	default:
		return fmt.Sprintf(uiMessage(ui, "comment_time_days_ago"), days), dateAttr
	}
}

func (p page) CommentTimeLabel(t time.Time) string {
	label, _ := formatCommentTime(t, p.Now, t.Location(), p.Reading.ShowExactCommentTime, p.UI)
	return label
}

func (p page) CommentTimeAttr(t time.Time) string {
	_, attr := formatCommentTime(t, p.Now, t.Location(), p.Reading.ShowExactCommentTime, p.UI)
	return attr
}

func (s *Server) publicUIMessages(r *http.Request) map[string]string {
	layout, err := s.loadSiteLayout(r.Context())
	if err != nil {
		return buildUIMessages(defaultUILanguage, nil)
	}
	lang := s.resolveUILanguage(r, layout, "", false)
	return buildUIMessages(lang, layout.UILabels)
}

func preparePublicComments(comments []store.Comment, publicURL string, policy store.ReadingPolicy, ui map[string]string) {
	for index := range comments {
		if comments[index].Status != "published" && comments[index].Status != "pending" {
			continue
		}
		comments[index].BodyParts = linkifyCommentParts(comments[index].BodyParts, comments[index].Body, publicURL, policy.CommentExternalLinkHint, ui)
	}
}

// linkifyCommentParts splits plain-text URLs inside comment BodyParts into
// structured CommentLink parts without ever interpreting raw HTML or Markdown.
func linkifyCommentParts(parts []store.CommentBodyPart, rawBody, publicURL string, showExternalHint bool, ui map[string]string) []store.CommentBodyPart {
	if len(parts) == 0 && rawBody != "" {
		parts = []store.CommentBodyPart{{Text: rawBody}}
	}
	if len(parts) == 0 {
		return parts
	}
	var base *url.URL
	if strings.TrimSpace(publicURL) != "" {
		if parsed, err := url.Parse(publicURL); err == nil {
			base = parsed
		}
	}
	hintFormat := uiMessage(ui, "comment_external_link_hint")
	out := make([]store.CommentBodyPart, 0, len(parts))
	for _, part := range parts {
		if part.Emote != nil || part.Link != nil || part.Text == "" {
			out = append(out, part)
			continue
		}
		out = append(out, splitTextLinks(part.Text, base, showExternalHint, hintFormat)...)
	}
	return out
}

func splitTextLinks(text string, base *url.URL, showExternalHint bool, hintFormat string) []store.CommentBodyPart {
	indices := commentURLPattern.FindAllStringIndex(text, -1)
	if len(indices) == 0 {
		return []store.CommentBodyPart{{Text: text}}
	}
	out := make([]store.CommentBodyPart, 0, len(indices)*2+1)
	offset := 0
	for _, loc := range indices {
		start, end := loc[0], loc[1]
		candidate := text[start:end]
		// Reject bare www. matches embedded inside an identifier, email, or path.
		if strings.HasPrefix(strings.ToLower(candidate), "www.") && start > 0 {
			prev, _ := utf8.DecodeLastRuneInString(text[:start])
			if isURLPrefixBoundaryBlocked(prev) {
				continue
			}
		}
		trimmed := trimTrailingURLPunctuation(candidate)
		if trimmed == "" {
			continue
		}
		link, ok := parseCommentLink(trimmed, base, showExternalHint, hintFormat)
		if !ok {
			continue
		}
		if start > offset {
			out = append(out, store.CommentBodyPart{Text: text[offset:start]})
		}
		out = append(out, store.CommentBodyPart{Link: link})
		offset = start + len(trimmed)
	}
	if offset < len(text) {
		out = append(out, store.CommentBodyPart{Text: text[offset:]})
	}
	if len(out) == 0 {
		return []store.CommentBodyPart{{Text: text}}
	}
	return out
}

func isURLPrefixBoundaryBlocked(r rune) bool {
	if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
		return true
	}
	switch r {
	case '_', '-', '.', '@', '/', ':', '\\':
		return true
	}
	return false
}

func trimTrailingURLPunctuation(raw string) string {
	s := raw
	for len(s) > 0 {
		last := s[len(s)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?', '\'', '"':
			s = s[:len(s)-1]
			continue
		case ')':
			if strings.Count(s, ")") > strings.Count(s, "(") {
				s = s[:len(s)-1]
				continue
			}
		case ']':
			if strings.Count(s, "]") > strings.Count(s, "[") {
				s = s[:len(s)-1]
				continue
			}
		case '}':
			if strings.Count(s, "}") > strings.Count(s, "{") {
				s = s[:len(s)-1]
				continue
			}
		}
		break
	}
	return s
}

func parseCommentLink(raw string, base *url.URL, showExternalHint bool, hintFormat string) (*store.CommentLink, bool) {
	href := raw
	if strings.HasPrefix(strings.ToLower(raw), "www.") {
		href = "https://" + raw
	}
	parsed, err := url.Parse(href)
	if err != nil {
		return nil, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, false
	}
	if parsed.User != nil {
		// Reject userinfo authority URLs (e.g. https://trusted.com@evil.com).
		return nil, false
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, false
	}
	if !strings.Contains(host, ".") && !strings.EqualFold(host, "localhost") {
		return nil, false
	}
	external := true
	if base != nil && strings.EqualFold(parsed.Scheme, base.Scheme) && strings.EqualFold(parsed.Host, base.Host) {
		external = false
	}
	hint := ""
	if external && showExternalHint {
		hint = fmt.Sprintf(hintFormat, host)
	}
	return &store.CommentLink{
		URL:      parsed.String(),
		Text:     raw,
		External: external,
		Host:     host,
		Hint:     hint,
	}, true
}
