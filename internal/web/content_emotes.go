package web

import (
	"bytes"
	"context"
	"html/template"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func (s *Server) contentEmotes(ctx context.Context, body template.HTML) (template.HTML, error) {
	if !strings.Contains(string(body), ":emote_") || strings.Count(string(body), ":emote_") > 1000 {
		return body, nil
	}
	nodes, err := html.ParseFragment(strings.NewReader(string(body)), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return body, err
	}
	var visit func(*html.Node) error
	visit = func(node *html.Node) error {
		if node.Type == html.ElementNode && (node.Data == "code" || node.Data == "pre") {
			return nil
		}
		for child := node.FirstChild; child != nil; {
			next := child.NextSibling
			if child.Type == html.TextNode && strings.Contains(child.Data, ":emote_") {
				parts, err := s.db.RenderEmoteParts(ctx, child.Data)
				if err != nil {
					return err
				}
				for _, part := range parts {
					replacement := &html.Node{Type: html.TextNode, Data: part.Text}
					if part.Emote != nil {
						replacement = &html.Node{Type: html.ElementNode, Data: "img", DataAtom: atom.Img, Attr: []html.Attribute{{Key: "src", Val: part.Emote.URL}, {Key: "alt", Val: part.Emote.Label}, {Key: "class", Val: "inline-emote"}, {Key: "loading", Val: "lazy"}}}
					}
					node.InsertBefore(replacement, child)
				}
				node.RemoveChild(child)
			} else if err := visit(child); err != nil {
				return err
			}
			child = next
		}
		return nil
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	for _, node := range nodes {
		root.AppendChild(node)
	}
	if err = visit(root); err != nil {
		return body, err
	}
	var result bytes.Buffer
	for node := root.FirstChild; node != nil; node = node.NextSibling {
		if err = html.Render(&result, node); err != nil {
			return body, err
		}
	}
	return template.HTML(result.String()), nil
}
