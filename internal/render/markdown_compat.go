package render

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

var encodedLinkClose = regexp.MustCompile(`(?i)\[[^\]\r\n]+\]\((https?://[^\s<>]*%29)\)`)

// repairEncodedLinkParentheses handles legacy bare link destinations such as
// [label](https://example.test/Name_(topic%29). The URL itself is balanced once
// decoded, but CommonMark sees an unmatched literal opening parenthesis. Encode
// only those unmatched openings, preserving the URL's decoded meaning.
func repairEncodedLinkParentheses(source string) string {
	if !strings.Contains(source, "(") || !strings.Contains(strings.ToLower(source), "%29") {
		return source
	}
	data := []byte(source)
	matches := encodedLinkClose.FindAllSubmatchIndex(data, 1001)
	if len(matches) == 0 || len(matches) > 1000 {
		return source
	}
	protected := codeProtection(data)
	mark := func(start, end int) {
		for index := max(0, start); index < min(end, len(protected)); index++ {
			protected[index] = true
		}
	}
	document := markdown.Parser().Parse(text.NewReader(data))
	ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node.Kind() {
		case ast.KindLink, ast.KindImage:
			// An already-valid link must retain exactly its existing syntax.
			ast.Walk(node, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
				if value, ok := child.(*ast.Text); entering && ok {
					mark(value.Segment.Start, value.Segment.Stop)
				}
				return ast.WalkContinue, nil
			})
			return ast.WalkSkipChildren, nil
		case ast.KindHTMLBlock:
			for index := range node.Lines().Len() {
				line := node.Lines().At(index)
				mark(line.Start, line.Stop)
			}
		}
		return ast.WalkContinue, nil
	})
	var result strings.Builder
	position := 0
	for _, match := range matches {
		start, end := match[0], match[1]
		if start > 0 && source[start-1] == '!' {
			continue
		}
		escapes := 0
		for index := start - 1; index >= 0 && source[index] == '\\'; index-- {
			escapes++
		}
		if escapes%2 != 0 {
			continue
		}
		isProtected := false
		for index := start; index < end; index++ {
			if protected[index] {
				isProtected = true
				break
			}
		}
		if isProtected {
			continue
		}
		value := source[match[2]:match[3]]
		repaired, ok := repairLinkDestination(value)
		if !ok {
			continue
		}
		if repairedStrongLink(source, start, end) {
			// CJK text directly after the closing emphasis marker prevents that
			// marker from closing under CommonMark punctuation-flanking rules.
			// Scope this compatibility spelling to a link repaired above.
			result.WriteString(source[position : start-2])
			result.WriteString("<strong>")
			result.WriteString(source[start:match[2]])
			result.WriteString(repaired)
			result.WriteString(source[match[3]:end])
			result.WriteString("</strong>")
			position = end + 2
			continue
		}
		result.WriteString(source[position:match[2]])
		result.WriteString(repaired)
		position = match[3]
	}
	if position == 0 {
		return source
	}
	result.WriteString(source[position:])
	return result.String()
}

func repairedStrongLink(source string, start, end int) bool {
	if start < 2 || source[start-2:start] != "**" || !strings.HasPrefix(source[end:], "**") || end+2 == len(source) {
		return false
	}
	if start > 2 && (source[start-3] == '*' || source[start-3] == '\\') {
		return false
	}
	following, _ := utf8.DecodeRuneInString(source[end+2:])
	return unicode.In(following, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func repairLinkDestination(value string) (string, bool) {
	if len(value) > 4096 || strings.Contains(value, "\\") {
		return "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", false
	}
	decoded, err := url.PathUnescape(value)
	if err != nil || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return "", false
	}
	balance := 0
	for _, character := range decoded {
		switch character {
		case '(':
			balance++
		case ')':
			balance--
			if balance < 0 {
				return "", false
			}
		}
	}
	if balance != 0 {
		return "", false
	}
	openings := []int{}
	for index, character := range value {
		switch character {
		case '(':
			openings = append(openings, index)
		case ')':
			if len(openings) == 0 {
				return "", false
			}
			openings = openings[:len(openings)-1]
		}
	}
	if len(openings) == 0 {
		return "", false
	}
	var result strings.Builder
	position := 0
	for _, index := range openings {
		result.WriteString(value[position:index])
		result.WriteString("%28")
		position = index + 1
	}
	result.WriteString(value[position:])
	return result.String(), true
}
