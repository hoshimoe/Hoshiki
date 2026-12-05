package render

import (
	"bytes"
	"html"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

var fenceTabAttr = regexp.MustCompile(`(?:^|\s)(?:title|tab|label)\s*=\s*(?:"([^"\r\n]*)"|'([^'\r\n]*)'|([^\s"'\r\n]+))`)
var fenceStandaloneAttr = regexp.MustCompile(`(?:^|\s)(?:standalone|single)(?:\s|$)`)

type codeFenceMetaExtension struct{}

func (codeFenceMetaExtension) Extend(m goldmark.Markdown) {
	m.Renderer().AddOptions(
		renderer.WithNodeRenderers(
			util.Prioritized(codeFenceRenderer{}, 100),
		),
	)
}

type codeFenceRenderer struct{}

func (codeFenceRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, renderFencedCodeBlock)
}

func parseCodeFenceMeta(info string) (tabLabel string, standalone bool) {
	info = strings.TrimSpace(info)
	if info == "" {
		return "", false
	}
	rest := ""
	if idx := strings.IndexAny(info, " \t"); idx >= 0 {
		rest = strings.TrimSpace(info[idx+1:])
	}
	if rest == "" {
		return "", false
	}
	if match := fenceTabAttr.FindStringSubmatch(rest); match != nil {
		for _, candidate := range match[1:] {
			if candidate != "" {
				tabLabel = strings.TrimSpace(html.UnescapeString(candidate))
				break
			}
		}
		rest = fenceTabAttr.ReplaceAllString(rest, " ")
	}
	standalone = fenceStandaloneAttr.MatchString(rest)
	return tabLabel, standalone
}

func renderFencedCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.FencedCodeBlock)
	if entering {
		var tabLabel string
		var standalone bool
		if n.Info != nil {
			tabLabel, standalone = parseCodeFenceMeta(string(n.Info.Segment.Value(source)))
		}
		_, _ = w.WriteString("<pre")
		if tabLabel != "" {
			_, _ = w.WriteString(` data-code-tab="`)
			_, _ = w.WriteString(html.EscapeString(tabLabel))
			_, _ = w.WriteString(`"`)
		}
		if standalone {
			_, _ = w.WriteString(` data-code-standalone="true"`)
		}
		_, _ = w.WriteString("><code")
		if lang := n.Language(source); len(lang) > 0 {
			_, _ = w.WriteString(` class="language-`)
			_, _ = w.Write(util.EscapeHTML(lang))
			_, _ = w.WriteString(`"`)
		}
		_ = w.WriteByte('>')
		var buf bytes.Buffer
		lines := n.Lines()
		for i := range lines.Len() {
			segment := lines.At(i)
			buf.Write(segment.Value(source))
		}
		_, _ = w.WriteString(html.EscapeString(buf.String()))
	} else {
		_, _ = w.WriteString("</code></pre>\n")
	}
	return ast.WalkContinue, nil
}
