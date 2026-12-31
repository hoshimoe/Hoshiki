package render

import (
	"bytes"
	"html/template"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

var markdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM, codeFenceMetaExtension{}, blankLineExtension{}),
	goldmark.WithRendererOptions(html.WithUnsafe(), html.WithHardWraps()),
)
var policy = func() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^[\s\p{L}\p{N}_.+#-]+$`)).OnElements("code", "pre")
	p.AllowAttrs("data-code-tab").Matching(regexp.MustCompile(`^[^<>\p{Cc}]{1,80}$`)).OnElements("pre")
	p.AllowAttrs("data-code-standalone").Matching(regexp.MustCompile(`^true$`)).OnElements("pre")
	p.AllowAttrs("alt").Matching(regexp.MustCompile(`^[^<>\p{Cc}]{0,1000}$`)).OnElements("img")
	p.AllowAttrs("id").Matching(bluemonday.Paragraph).OnElements("h1", "h2", "h3", "h4", "h5", "h6")
	p.AllowElements("details", "summary", "figure", "figcaption")
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^(legacy-notice(?: legacy-warning)?|image-gallery|legacy-collapse|legacy-article|code-tabs|prose-blank)$`)).OnElements("div", "details", "p")
	p.AllowAttrs("aria-hidden").Matching(regexp.MustCompile(`^true$`)).OnElements("p")
	p.AllowAttrs("loading").Matching(regexp.MustCompile(`^lazy$`)).OnElements("img")
	p.RequireNoFollowOnLinks(true)
	return p
}()

// HTML always applies the same sanitization to published and preview content.
func HTML(source, format string) template.HTML {
	return (Renderer{}).HTML(source, format)
}

func (r Renderer) HTML(source, format string) template.HTML {
	return template.HTML(headingLinks(policy.Sanitize(r.renderContent(source, format, 0))))
}

func (r Renderer) renderContent(source, format string, depth int) string {
	source = strings.TrimPrefix(source, "<!--markdown-->")
	if depth < 8 {
		source = r.expandShortcodes(source, format, depth)
	}
	content := source
	if format != "html" {
		source = repairEncodedLinkParentheses(source)
		var out bytes.Buffer
		if err := markdown.Convert([]byte(source), &out); err != nil {
			return ""
		}
		content = out.String()
	}
	return content
}
