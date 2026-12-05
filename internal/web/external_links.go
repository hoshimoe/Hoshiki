package web

import (
	"bytes"
	"html/template"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// externalLinks adds browser attributes to links in already-sanitized content.
func externalLinks(body template.HTML, origin string) template.HTML {
	if !strings.Contains(string(body), "<a ") {
		return body
	}
	base, err := url.Parse(origin)
	if err != nil {
		return body
	}
	tokens := html.NewTokenizer(strings.NewReader(string(body)))
	var result bytes.Buffer
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken {
			result.Write(tokens.Raw())
			continue
		}
		token := tokens.Token()
		if token.Data != "a" {
			result.Write(tokens.Raw())
			continue
		}
		var destination *url.URL
		var relation []string
		for _, attribute := range token.Attr {
			if attribute.Key == "href" {
				destination, _ = base.Parse(attribute.Val)
			}
			if attribute.Key == "rel" {
				relation = strings.Fields(attribute.Val)
			}
		}
		if destination == nil || (destination.Scheme != "https" && destination.Scheme != "http") || (destination.Scheme == base.Scheme && strings.EqualFold(destination.Host, base.Host)) {
			result.Write(tokens.Raw())
			continue
		}
		for _, protection := range []string{"noopener", "noreferrer"} {
			if !slices.Contains(relation, protection) {
				relation = append(relation, protection)
			}
		}
		token.Attr = slices.DeleteFunc(token.Attr, func(attribute html.Attribute) bool {
			return attribute.Key == "target" || attribute.Key == "rel"
		})
		token.Attr = append(token.Attr, html.Attribute{Key: "target", Val: "_blank"}, html.Attribute{Key: "rel", Val: strings.Join(relation, " ")})
		result.WriteString(token.String())
	}
	return template.HTML(result.String())
}
