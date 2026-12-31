package render

import (
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const maxExtraBlankLines = 6

var kindBlankLine = ast.NewNodeKind("BlankLine")

type blankLineNode struct {
	ast.BaseBlock
}

func (n *blankLineNode) Kind() ast.NodeKind {
	return kindBlankLine
}

func (n *blankLineNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type blankLineExtension struct{}

func (blankLineExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithASTTransformers(
			util.Prioritized(blankLineTransformer{}, 500),
		),
	)
	m.Renderer().AddOptions(
		renderer.WithNodeRenderers(
			util.Prioritized(blankLineRenderer{}, 100),
		),
	)
}

type blankLineTransformer struct{}

func (blankLineTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	source := reader.Source()
	for node := doc.FirstChild(); node != nil; {
		next := node.NextSibling()
		if next != nil && node.Kind() == ast.KindParagraph && next.Kind() == ast.KindParagraph {
			if extra := extraBlankLinesBetween(source, node, next); extra > 0 {
				for range extra {
					doc.InsertBefore(doc, next, &blankLineNode{})
				}
			}
		}
		node = next
	}
}

func extraBlankLinesBetween(source []byte, prev, next ast.Node) int {
	prevLines, nextLines := prev.Lines(), next.Lines()
	if prevLines.Len() == 0 || nextLines.Len() == 0 {
		return 0
	}
	prevStop := prevLines.At(prevLines.Len() - 1).Stop
	nextStart := nextLines.At(0).Start
	if prevStop < 0 || nextStart <= prevStop || nextStart > len(source) {
		return 0
	}
	gap := source[prevStop:nextStart]
	lineBreaks := 0
	for i := 0; i < len(gap); i++ {
		switch gap[i] {
		case ' ', '\t':
		case '\r':
			if i+1 < len(gap) && gap[i+1] == '\n' {
				i++
			}
			lineBreaks++
		case '\n':
			lineBreaks++
		default:
			return 0
		}
	}
	extra := lineBreaks - 2
	if extra <= 0 {
		return 0
	}
	return min(extra, maxExtraBlankLines)
}

type blankLineRenderer struct{}

func (blankLineRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(kindBlankLine, renderBlankLine)
}

func renderBlankLine(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.WriteString(`<p class="prose-blank" aria-hidden="true"><br></p>` + "\n")
	}
	return ast.WalkSkipChildren, nil
}
