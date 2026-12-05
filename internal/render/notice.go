package render

import (
	"html/template"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// NoticeHTML renders announcement Markdown and sanitizes the output with the
// site's HTML policy. Unlike GFM's ASCII-only linkify boundaries, bare http(s)
// URLs adjacent to CJK text or full-width punctuation are also linked safely.
func NoticeHTML(source string) template.HTML {
	return (Renderer{}).NoticeHTML(source)
}

func (r Renderer) NoticeHTML(source string) template.HTML {
	if strings.TrimSpace(source) == "" {
		return ""
	}
	return r.HTML(linkifyNoticeSource(source), "markdown")
}

func linkifyNoticeSource(source string) string {
	lower := strings.ToLower(source)
	if !strings.Contains(lower, "http://") && !strings.Contains(lower, "https://") {
		return source
	}
	data := []byte(source)
	protected := noticeProtectedBytes(data)
	var out strings.Builder
	pos := 0
	for i := 0; i < len(source); {
		if protected[i] {
			i++
			continue
		}
		if !hasHTTPPrefix(source[i:]) {
			i++
			continue
		}
		if !validBareURLBefore(source, i) {
			i += 4
			continue
		}
		end := scanBareURL(source, i)
		candidate := trimBareURL(source[i:end])
		if len(candidate) == 0 || !validNoticeBareURL(candidate) {
			i += 4
			continue
		}
		out.WriteString(source[pos:i])
		out.WriteByte('<')
		out.WriteString(candidate)
		out.WriteByte('>')
		pos = i + len(candidate)
		i = pos
	}
	if pos == 0 {
		return source
	}
	out.WriteString(source[pos:])
	return out.String()
}

func noticeProtectedBytes(data []byte) []bool {
	protected := codeProtection(data)
	mark := func(start, end int) {
		for index := max(0, start); index < min(end, len(protected)); index++ {
			protected[index] = true
		}
	}
	// Protect HTML tags (e.g. <a href="https://...">) and existing angle-bracket autolinks.
	for i := 0; i < len(data); i++ {
		if protected[i] || data[i] != '<' {
			continue
		}
		if closeIdx := findTagEnd(data, i); closeIdx > i {
			mark(i, closeIdx+1)
			i = closeIdx
		}
	}
	document := markdown.Parser().Parse(text.NewReader(data))
	ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Link, *ast.Image:
			// Protect the whole link/image label text; destination parens are handled below.
			ast.Walk(node, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
				if value, ok := child.(*ast.Text); entering && ok {
					mark(value.Segment.Start, value.Segment.Stop)
				}
				return ast.WalkContinue, nil
			})
			return ast.WalkSkipChildren, nil
		case *ast.HTMLBlock:
			for idx := range n.Lines().Len() {
				line := n.Lines().At(idx)
				mark(line.Start, line.Stop)
			}
		case *ast.RawHTML:
			for idx := range n.Segments.Len() {
				seg := n.Segments.At(idx)
				mark(seg.Start, seg.Stop)
			}
		}
		return ast.WalkContinue, nil
	})
	// Protect Markdown inline link destinations: ](...)
	for i := 0; i+2 < len(data); i++ {
		if protected[i] {
			continue
		}
		if data[i] == ']' && data[i+1] == '(' {
			depth := 1
			j := i + 2
			for j < len(data) && depth > 0 {
				switch data[j] {
				case '\\':
					j++
				case '(':
					depth++
				case ')':
					depth--
				case '\n', '\r':
					depth = 0
				}
				j++
			}
			mark(i, j)
			i = j - 1
		}
	}
	return protected
}

func findTagEnd(data []byte, start int) int {
	if start+1 >= len(data) {
		return -1
	}
	next := data[start+1]
	// Only treat angle brackets starting with a tag name, '/', '!', or scheme as tags/autolinks.
	if !(next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z' || next == '/' || next == '!') {
		return -1
	}
	quote := byte(0)
	for i := start + 1; i < len(data); i++ {
		b := data[i]
		if quote != 0 {
			if b == quote {
				quote = 0
			}
			continue
		}
		if b == '"' || b == '\'' {
			quote = b
		} else if b == '>' {
			return i
		} else if b == '\n' || b == '\r' {
			return -1
		}
	}
	return -1
}

func hasHTTPPrefix(s string) bool {
	if len(s) >= 8 && strings.EqualFold(s[:8], "https://") {
		return true
	}
	return len(s) >= 7 && strings.EqualFold(s[:7], "http://")
}

func validBareURLBefore(s string, i int) bool {
	if i == 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(s[:i])
	if prev == '<' || prev == '"' || prev == '\'' || prev == '=' || prev == '\\' {
		return false
	}
	if prev < 0x80 && (unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_') {
		return false
	}
	return true
}

func scanBareURL(s string, start int) int {
	i := start
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r <= 0x20 || r >= 0x7f || r == '<' || r == '>' || r == '"' || r == '\'' || r == '`' || r == '\\' {
			break
		}
		i += size
	}
	return i
}

func trimBareURL(candidate string) string {
	for len(candidate) > 0 {
		last := candidate[len(candidate)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?':
			candidate = candidate[:len(candidate)-1]
		case ')':
			if strings.Count(candidate, ")") > strings.Count(candidate, "(") {
				candidate = candidate[:len(candidate)-1]
			} else {
				return candidate
			}
		case ']':
			if strings.Count(candidate, "]") > strings.Count(candidate, "[") {
				candidate = candidate[:len(candidate)-1]
			} else {
				return candidate
			}
		case '}':
			if strings.Count(candidate, "}") > strings.Count(candidate, "{") {
				candidate = candidate[:len(candidate)-1]
			} else {
				return candidate
			}
		default:
			return candidate
		}
	}
	return candidate
}

func validNoticeBareURL(candidate string) bool {
	if len(candidate) > 4096 {
		return false
	}
	parsed, err := url.Parse(candidate)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != "" && parsed.User == nil && parsed.Opaque == ""
}
