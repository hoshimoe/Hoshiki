package web

import (
	"bytes"
	"html/template"
	"io"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

func responsiveImages(body template.HTML, publicURL string) template.HTML {
	origin, _ := url.Parse(publicURL)
	tokens := html.NewTokenizer(strings.NewReader(string(body)))
	var output bytes.Buffer
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			output.Write(tokens.Raw())
			continue
		}
		raw := string(tokens.Raw())
		token := tokens.Token()
		if token.Data != "img" {
			output.WriteString(raw)
			continue
		}
		for index, attribute := range token.Attr {
			if attribute.Key != "src" {
				continue
			}
			u, err := url.Parse(attribute.Val)
			if err != nil || u.Host != "" && u.Host != origin.Host || !strings.HasPrefix(u.Path, "/media/") {
				break
			}
			if lower := strings.ToLower(u.Path); strings.HasSuffix(lower, ".gif") || strings.HasSuffix(lower, ".svg") {
				break
			}
			base := u.EscapedPath()
			token.Attr[index].Val = base + "?width=960"
			token.Attr = append(token.Attr,
				html.Attribute{Key: "srcset", Val: base + "?width=320 320w, " + base + "?width=640 640w, " + base + "?width=960 960w, " + base + "?width=1600 1600w"},
				html.Attribute{Key: "sizes", Val: "(max-width: 800px) 100vw, 780px"},
				html.Attribute{Key: "data-original", Val: base},
				html.Attribute{Key: "loading", Val: "lazy"},
				html.Attribute{Key: "decoding", Val: "async"})
			break
		}
		output.WriteString(token.String())
	}
	return template.HTML(output.String())
}

func firstMediaImage(body, publicURL string) string {
	origin, _ := url.Parse(publicURL)
	tokens := html.NewTokenizer(strings.NewReader(body))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			if token.Data != "img" {
				continue
			}
			for _, attribute := range token.Attr {
				if attribute.Key != "src" {
					continue
				}
				u, err := url.Parse(attribute.Val)
				if err == nil && (u.Host == "" || u.Host == origin.Host) && strings.HasPrefix(u.Path, "/media/") {
					return u.EscapedPath()
				}
			}
		}
	}
}

func contentExcerpt(body string, limit int) string {
	tokens := html.NewTokenizer(strings.NewReader(body))
	var words []string
	skip := 0
	var hidden decorationSkipper
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			if tokens.Err() == io.EOF {
				break
			}
			return ""
		}
		token := tokens.Token()
		if hidden.skip(kind, token) {
			continue
		}
		if token.Data == "pre" || token.Data == "style" || token.Data == "script" {
			if kind == html.StartTagToken {
				skip++
			}
			if kind == html.EndTagToken && skip > 0 {
				skip--
			}
		}
		if kind == html.TextToken && skip == 0 {
			words = append(words, token.Data)
		}
		if len(strings.Join(words, " ")) > limit*4 {
			break
		}
	}
	text := []rune(strings.Join(strings.Fields(strings.Join(words, " ")), " "))
	if len(text) > limit {
		return string(text[:limit]) + "…"
	}
	return string(text)
}

// decorationSkipper leaves out decorations that are not part of the text:
// elements marked aria-hidden="true" and the renderer's "#" heading permalinks
// (internal/render/headings.go). It relies on the well-formed markup the
// renderer produces.
type decorationSkipper struct{ depth int }

func (d *decorationSkipper) skip(kind html.TokenType, token html.Token) bool {
	void := htmlVoidElements[token.Data]
	if d.depth > 0 {
		switch {
		case kind == html.StartTagToken && !void:
			d.depth++
		case kind == html.EndTagToken:
			d.depth--
		}
		return true
	}
	if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
		return false
	}
	for _, attr := range token.Attr {
		decoration := attr.Key == "aria-hidden" && attr.Val == "true"
		decoration = decoration || attr.Key == "class" && slices.Contains(strings.Fields(attr.Val), "heading-permalink")
		if decoration {
			if kind == html.StartTagToken && !void {
				d.depth = 1
			}
			return true
		}
	}
	return false
}

var htmlVoidElements = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}
