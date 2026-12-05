package render

import (
	"bytes"
	"html"
	"net/url"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	htmltoken "golang.org/x/net/html"
)

var shortcodePattern = regexp.MustCompile(`\[(/?)(notice|warn|photos|collapse|art|code-tabs)([ \t][^\]\r\n]*)?\]`)
var extendedShortcodePattern = regexp.MustCompile(`\[(/?)(notice|warn|photos|collapse|art|code-tabs|x-[a-z][a-z0-9-]{0,39})([ \t][^\]\r\n]*)?\]`)
var collapseTitle = regexp.MustCompile(`(?:^|\s)title\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s]+))`)
var articleID = regexp.MustCompile(`^[0-9]{1,10}$`)
var htmlCode = regexp.MustCompile(`(?is)<(?:pre|code)\b[^>]*>.*?</(?:pre|code)>`)
var plainTextPolicy = bluemonday.StrictPolicy()

type shortcode struct {
	start, end int
	name       string
	attributes string
	closing    bool
}

func codeProtection(source []byte) []bool {
	protected := make([]bool, len(source))
	mark := func(start, end int) {
		for i := max(0, start); i < min(len(protected), end); i++ {
			protected[i] = true
		}
	}
	document := markdown.Parser().Parse(text.NewReader(source))
	ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node.Kind() {
		case ast.KindFencedCodeBlock, ast.KindCodeBlock:
			for index := range node.Lines().Len() {
				segment := node.Lines().At(index)
				mark(segment.Start, segment.Stop)
			}
			return ast.WalkSkipChildren, nil
		case ast.KindCodeSpan:
			for child := node.FirstChild(); child != nil; child = child.NextSibling() {
				if value, ok := child.(*ast.Text); ok {
					mark(value.Segment.Start, value.Segment.Stop)
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	for _, span := range htmlCode.FindAllIndex(source, -1) {
		mark(span[0], span[1])
	}
	// A shortcode-looking string inside an HTML attribute remains attribute text.
	tokens := htmltoken.NewTokenizer(bytes.NewReader(source))
	offset := 0
	for {
		kind := tokens.Next()
		length := len(tokens.Raw())
		if kind == htmltoken.ErrorToken {
			break
		}
		if kind != htmltoken.TextToken {
			mark(offset, offset+length)
		}
		offset += length
	}
	return protected
}

func (r Renderer) expandShortcodes(source, format string, depth int) string {
	data := []byte(source)
	pattern := shortcodePattern
	if len(r.shortcodes) != 0 {
		pattern = extendedShortcodePattern
	}
	matches := pattern.FindAllSubmatchIndex(data, 1001)
	if len(matches) == 0 || len(matches) > 1000 {
		return source
	}
	protected := codeProtection(data)
	tokens := make([]shortcode, 0, len(matches))
	for _, match := range matches {
		start, end := match[0], match[1]
		name := string(data[match[4]:match[5]])
		if _, known := r.shortcodes[name]; strings.HasPrefix(name, "x-") && !known {
			continue
		}
		if protected[start] || start > 0 && data[start-1] == '[' || end < len(data) && data[end] == ']' {
			continue
		}
		backslashes := 0
		for index := start - 1; index >= 0 && data[index] == '\\'; index-- {
			backslashes++
		}
		if backslashes%2 == 1 {
			continue
		}
		attributes := ""
		if match[6] >= 0 {
			attributes = string(data[match[6]:match[7]])
		}
		tokens = append(tokens, shortcode{start: start, end: end, name: name, attributes: attributes, closing: match[3] > match[2]})
	}
	var result strings.Builder
	position := 0
	for index := 0; index < len(tokens); index++ {
		opening := tokens[index]
		if opening.closing {
			continue
		}
		level := 1
		for closingIndex := index + 1; closingIndex < len(tokens); closingIndex++ {
			closing := tokens[closingIndex]
			if closing.name != opening.name {
				continue
			}
			if closing.closing {
				level--
			} else {
				level++
			}
			if level != 0 {
				continue
			}
			result.WriteString(source[position:opening.start])
			inner := source[opening.end:closing.start]
			result.WriteString("\n\n" + r.shortcodeHTML(opening, inner, format, depth) + "\n\n")
			position = closing.end
			index = closingIndex
			break
		}
	}
	result.WriteString(source[position:])
	return result.String()
}

func (r Renderer) shortcodeHTML(token shortcode, inner, format string, depth int) string {
	switch token.name {
	case "notice", "warn":
		class := "legacy-notice"
		if token.name == "warn" {
			class += " legacy-warning"
		}
		return `<div class="` + class + `">` + r.renderContent(inner, format, depth+1) + `</div>`
	case "collapse":
		title := "摺疊內容"
		if match := collapseTitle.FindStringSubmatch(token.attributes); match != nil {
			for _, value := range match[1:] {
				if value != "" {
					title = html.UnescapeString(value)
					break
				}
			}
		}
		return `<details class="legacy-collapse"><summary>` + html.EscapeString(title) + `</summary>` + r.renderContent(inner, format, depth+1) + `</details>`
	case "photos":
		return photoGallery(inner)
	case "code-tabs":
		return `<div class="code-tabs">` + r.renderContent(inner, format, depth+1) + `</div>`
	case "art":
		id := strings.TrimSpace(inner)
		if articleID.MatchString(id) {
			return `<p class="legacy-article"><a href="/archives/` + id + `/">相關文章 ` + id + `</a></p>`
		}
		return html.EscapeString(inner)
	}
	if spec, ok := r.shortcodes[token.name]; ok {
		label := html.EscapeString(spec.Label)
		body := r.renderContent(inner, format, depth+1)
		if spec.Style == "fold" {
			return `<details class="legacy-collapse"><summary>` + label + `</summary>` + body + `</details>`
		}
		class := "legacy-notice"
		if spec.Style == "warning" {
			class += " legacy-warning"
		}
		return `<div class="` + class + `"><p><strong>` + label + `</strong></p>` + body + `</div>`
	}
	return inner
}

func photoGallery(content string) string {
	content = html.UnescapeString(plainTextPolicy.Sanitize(content))
	content = strings.Join(strings.Fields(content), "")
	var result strings.Builder
	result.WriteString(`<div class="image-gallery">`)
	for index, item := range strings.Split(content, "|") {
		if index >= 100 {
			break
		}
		parts := strings.SplitN(item, ",", 2)
		if len(parts) != 2 || parts[0] == "" || !safeImageURL(parts[1]) {
			continue
		}
		caption := html.EscapeString(parts[0])
		result.WriteString(`<figure><img src="` + html.EscapeString(parts[1]) + `" alt="` + caption + `" loading="lazy"><figcaption>` + caption + `</figcaption></figure>`)
	}
	result.WriteString(`</div>`)
	return result.String()
}

func safeImageURL(value string) bool {
	if strings.Contains(value, "\\") {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return u.Host != ""
	}
	return u.Scheme == "" && u.Host == "" && strings.HasPrefix(u.Path, "/") && !strings.HasPrefix(value, "//")
}
