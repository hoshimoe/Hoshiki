package circle

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type ParsedFeed struct {
	Title string
	Items []ParsedItem
}

type ParsedItem struct {
	GUID        string
	Title       string
	URL         string
	Summary     string
	Author      string
	PublishedAt time.Time
}

var errNotAFeed = errors.New("response is not a valid RSS, Atom, or JSON feed")

// ParseFeed parses RSS 2.0, Atom 1.0, RSS 1.0/RDF, or JSON Feed 1.0/1.1 bytes
// into normalized, plain-text sanitized feed items.
func ParseFeed(raw []byte, feedURL *url.URL, maxItems int, maxAgeDays int, now time.Time) (ParsedFeed, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return ParsedFeed{}, errNotAFeed
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var parsed ParsedFeed
	var err error
	if trimmed[0] == '{' {
		parsed, err = parseJSONFeed(trimmed)
	} else if trimmed[0] == '<' {
		parsed, err = parseXMLFeed(trimmed)
	} else {
		return ParsedFeed{}, errNotAFeed
	}
	if err != nil {
		return ParsedFeed{}, err
	}

	// Detect whether this feed provides real publication timestamps. Static-site
	// generators like Hugo emit utility pages (/search/, /friends/) with year 0001
	// or empty dates alongside dated posts; dropping undated entries when the feed
	// has dated items prevents utility pages from masquerading as "just published".
	hasDatedItems := false
	for _, item := range parsed.Items {
		if isValidFeedTime(item.PublishedAt) {
			hasDatedItems = true
			break
		}
	}

	// Normalize, sanitize, deduplicate, filter age, and sort newest-first.
	seen := map[string]bool{}
	cutoff := time.Time{}
	if maxAgeDays > 0 {
		cutoff = now.Add(-time.Duration(maxAgeDays) * 24 * time.Hour)
	}
	futureLimit := now.Add(24 * time.Hour)

	clean := make([]ParsedItem, 0, len(parsed.Items))
	for _, item := range parsed.Items {
		title := collapseWhitespace(stripHTML(item.Title))
		if title == "" {
			continue
		}
		if utf8.RuneCountInString(title) > 180 {
			title = truncateRunes(title, 180)
		}

		resolvedURL := resolveFeedItemURL(item.URL, feedURL)
		if resolvedURL == "" {
			continue
		}

		dedupKey := strings.ToLower(strings.TrimRight(resolvedURL, "/"))
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		pub := item.PublishedAt.UTC()
		if !isValidFeedTime(pub) {
			if hasDatedItems {
				continue
			}
			pub = now
		} else if pub.After(futureLimit) {
			pub = now
		}
		if !cutoff.IsZero() && pub.Before(cutoff) {
			continue
		}

		summary := truncateRunes(collapseWhitespace(stripHTML(item.Summary)), 180)
		author := truncateRunes(collapseWhitespace(stripHTML(item.Author)), 80)
		guid := strings.TrimSpace(item.GUID)
		if guid == "" {
			guid = resolvedURL
		}

		clean = append(clean, ParsedItem{
			GUID:        guid,
			Title:       title,
			URL:         resolvedURL,
			Summary:     summary,
			Author:      author,
			PublishedAt: pub,
		})
	}

	slices.SortStableFunc(clean, func(a, b ParsedItem) int {
		if a.PublishedAt.After(b.PublishedAt) {
			return -1
		}
		if a.PublishedAt.Before(b.PublishedAt) {
			return 1
		}
		return strings.Compare(a.URL, b.URL)
	})

	if maxItems > 0 && len(clean) > maxItems {
		clean = clean[:maxItems]
	}

	parsed.Title = truncateRunes(collapseWhitespace(stripHTML(parsed.Title)), 120)
	parsed.Items = clean
	return parsed, nil
}

func isValidFeedTime(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	return t.UTC().Year() >= 1990
}

func resolveFeedItemURL(raw string, base *url.URL) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var u *url.URL
	var err error
	if base != nil {
		u, err = base.Parse(trimmed)
	} else {
		u, err = url.Parse(trimmed)
	}
	if err != nil || u == nil || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return ""
	}
	return u.String()
}

func parseJSONFeed(raw []byte) (ParsedFeed, error) {
	var jf struct {
		Version string `json:"version"`
		Title   string `json:"title"`
		Items   []struct {
			ID            string `json:"id"`
			URL           string `json:"url"`
			ExternalURL   string `json:"external_url"`
			Title         string `json:"title"`
			Summary       string `json:"summary"`
			ContentText   string `json:"content_text"`
			ContentHTML   string `json:"content_html"`
			DatePublished string `json:"date_published"`
			DateModified  string `json:"date_modified"`
			Author        *struct {
				Name string `json:"name"`
			} `json:"author"`
			Authors []struct {
				Name string `json:"name"`
			} `json:"authors"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &jf); err != nil {
		return ParsedFeed{}, errNotAFeed
	}
	if !strings.Contains(strings.ToLower(jf.Version), "jsonfeed.org") && len(jf.Items) == 0 {
		return ParsedFeed{}, errNotAFeed
	}
	out := ParsedFeed{Title: jf.Title, Items: make([]ParsedItem, 0, len(jf.Items))}
	for _, it := range jf.Items {
		link := it.URL
		if link == "" {
			link = it.ExternalURL
		}
		summary := it.Summary
		if summary == "" {
			summary = it.ContentText
		}
		if summary == "" {
			summary = it.ContentHTML
		}
		author := ""
		if len(it.Authors) > 0 {
			author = it.Authors[0].Name
		} else if it.Author != nil {
			author = it.Author.Name
		}
		ts := parseFeedTime(it.DatePublished)
		if ts.IsZero() {
			ts = parseFeedTime(it.DateModified)
		}
		out.Items = append(out.Items, ParsedItem{
			GUID:        it.ID,
			Title:       it.Title,
			URL:         link,
			Summary:     summary,
			Author:      author,
			PublishedAt: ts,
		})
	}
	return out, nil
}

func parseXMLFeed(raw []byte) (ParsedFeed, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		// Accept UTF-8 / ISO-8859-1 / declared encodings gracefully without external tables.
		return input, nil
	}

	var root xml.StartElement
	for {
		tok, err := dec.Token()
		if err != nil {
			return ParsedFeed{}, errNotAFeed
		}
		if se, ok := tok.(xml.StartElement); ok {
			root = se
			break
		}
	}

	switch strings.ToLower(root.Name.Local) {
	case "rss":
		return decodeRSS2(dec, root)
	case "feed":
		return decodeAtom(dec, root)
	case "rdf":
		return decodeRDF(dec, root)
	default:
		return ParsedFeed{}, errNotAFeed
	}
}

func decodeRSS2(dec *xml.Decoder, root xml.StartElement) (ParsedFeed, error) {
	var doc struct {
		Channel struct {
			Title string `xml:"title"`
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				GUID        string `xml:"guid"`
				Description string `xml:"description"`
				Encoded     string `xml:"encoded"`
				PubDate     string `xml:"pubDate"`
				DCDate      string `xml:"date"`
				Author      string `xml:"author"`
				Creator     string `xml:"creator"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := dec.DecodeElement(&doc, &root); err != nil {
		return ParsedFeed{}, errNotAFeed
	}
	out := ParsedFeed{Title: doc.Channel.Title, Items: make([]ParsedItem, 0, len(doc.Channel.Items))}
	for _, it := range doc.Channel.Items {
		summary := it.Description
		if summary == "" {
			summary = it.Encoded
		}
		author := it.Creator
		if author == "" {
			author = it.Author
		}
		ts := parseFeedTime(it.PubDate)
		if ts.IsZero() {
			ts = parseFeedTime(it.DCDate)
		}
		link := strings.TrimSpace(it.Link)
		if link == "" && strings.HasPrefix(strings.TrimSpace(it.GUID), "http") {
			link = strings.TrimSpace(it.GUID)
		}
		out.Items = append(out.Items, ParsedItem{
			GUID:        it.GUID,
			Title:       it.Title,
			URL:         link,
			Summary:     summary,
			Author:      author,
			PublishedAt: ts,
		})
	}
	return out, nil
}

func decodeAtom(dec *xml.Decoder, root xml.StartElement) (ParsedFeed, error) {
	var doc struct {
		Title   string `xml:"title"`
		Entries []struct {
			ID        string `xml:"id"`
			Title     string `xml:"title"`
			Published string `xml:"published"`
			Updated   string `xml:"updated"`
			Summary   string `xml:"summary"`
			Content   string `xml:"content"`
			Author    struct {
				Name string `xml:"name"`
			} `xml:"author"`
			Links []struct {
				Href string `xml:"href,attr"`
				Rel  string `xml:"rel,attr"`
				Type string `xml:"type,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := dec.DecodeElement(&doc, &root); err != nil {
		return ParsedFeed{}, errNotAFeed
	}
	out := ParsedFeed{Title: doc.Title, Items: make([]ParsedItem, 0, len(doc.Entries))}
	for _, e := range doc.Entries {
		link := ""
		for _, l := range e.Links {
			if l.Href == "" {
				continue
			}
			if l.Rel == "" || strings.EqualFold(l.Rel, "alternate") {
				link = l.Href
				break
			}
			if link == "" {
				link = l.Href
			}
		}
		summary := e.Summary
		if summary == "" {
			summary = e.Content
		}
		ts := parseFeedTime(e.Published)
		if ts.IsZero() {
			ts = parseFeedTime(e.Updated)
		}
		out.Items = append(out.Items, ParsedItem{
			GUID:        e.ID,
			Title:       e.Title,
			URL:         link,
			Summary:     summary,
			Author:      e.Author.Name,
			PublishedAt: ts,
		})
	}
	return out, nil
}

func decodeRDF(dec *xml.Decoder, root xml.StartElement) (ParsedFeed, error) {
	var doc struct {
		Channel struct {
			Title string `xml:"title"`
		} `xml:"channel"`
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			Date        string `xml:"date"`
			Creator     string `xml:"creator"`
		} `xml:"item"`
	}
	if err := dec.DecodeElement(&doc, &root); err != nil {
		return ParsedFeed{}, errNotAFeed
	}
	out := ParsedFeed{Title: doc.Channel.Title, Items: make([]ParsedItem, 0, len(doc.Items))}
	for _, it := range doc.Items {
		out.Items = append(out.Items, ParsedItem{
			GUID:        it.Link,
			Title:       it.Title,
			URL:         it.Link,
			Summary:     it.Description,
			Author:      it.Creator,
			PublishedAt: parseFeedTime(it.Date),
		})
	}
	return out, nil
}

var feedTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	time.RFC1123Z,
	time.RFC1123,
	time.RFC822Z,
	time.RFC822,
	"Mon, 2 Jan 2006 15:04:05 -0700",
	"Mon, 2 Jan 2006 15:04:05 MST",
	"Mon, 02 Jan 2006 15:04:05 -07:00",
	"2 Jan 2006 15:04:05 -0700",
	"2006-01-02T15:04:05-0700",
	"2006-01-02 15:04:05 -0700",
	"2006-01-02 15:04:05",
	"2006-01-02",
	"2006/01/02 15:04:05",
	"2006/01/02",
}

func parseFeedTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	// Replace trailing "GMT" with "+0000" for consistent parsing.
	for _, layout := range feedTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func stripHTML(raw string) string {
	if raw == "" {
		return ""
	}
	if !strings.ContainsAny(raw, "<&") {
		return raw
	}
	z := html.NewTokenizer(strings.NewReader(raw))
	var b strings.Builder
	skipDepth := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if tag == "script" || tag == "style" || tag == "noscript" {
				skipDepth++
			} else if tag == "p" || tag == "br" || tag == "div" || tag == "li" || tag == "h1" || tag == "h2" || tag == "h3" {
				b.WriteByte(' ')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if (tag == "script" || tag == "style" || tag == "noscript") && skipDepth > 0 {
				skipDepth--
			}
		case html.TextToken:
			if skipDepth == 0 {
				b.Write(z.Text())
				if b.Len() > 2048 {
					return b.String()
				}
			}
		}
	}
	return b.String()
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}
